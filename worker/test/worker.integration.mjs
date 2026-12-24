import assert from "node:assert/strict";
import { execFile, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { once } from "node:events";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import test from "node:test";
import { setTimeout as delay } from "node:timers/promises";
import { promisify } from "node:util";

const exec = promisify(execFile);
const cli = resolve("node_modules/wrangler/bin/wrangler.js");
const secret = "integration-only-shared-origin-secret-00001";
const agentSecret = "a".repeat(64);
const keys = { a: "a".repeat(40), b: "b".repeat(40), c: "c".repeat(40), rotatedA: "d".repeat(40) };
const model = "qwen2.5-coder:7b";
const sha = value => createHash("sha256").update(value).digest("hex");
const burstKeys = Array.from({ length: 50 }, (_, index) => sha("isolated-burst-user-" + index));

async function listen(server) {
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  return server.address().port;
}

test("real Worker runtime queues requests, enforces limits and meters both response modes", { timeout: 90_000 }, async t => {
  const dir = await mkdtemp(join(tmpdir(), "compile-worker-test-"));
  let beginStream;
  const streamStarted = new Promise(resolve => { beginStream = resolve; });
  let endStream;
  const continueStream = new Promise(resolve => { endStream = resolve; });
  let releaseBurst;
  const burstGate = new Promise(resolve => { releaseBurst = resolve; });
  let startBurst;
  const burstStarted = new Promise(resolve => { startBurst = resolve; });
  let activeBurst = 0;
  let peakBurst = 0;
  const observed = [];
  const upstream = createServer(async (request, response) => {
    if (request.headers["x-internal-secret"] !== secret || request.headers.authorization) {
      response.writeHead(403).end();
      return;
    }
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    const payload = JSON.parse(Buffer.concat(chunks));
    const json = data => response.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify(data));
    if (request.url === "/apply-template") return json({ prompt: "test prompt" });
    if (request.url === "/tokenize") return json({ tokens: Array(20).fill(1) });
    if (request.url === "/v1/responses/input_tokens") {
      assert.equal(payload.model, model);
      assert.equal(payload.truncation, "disabled");
      return json({ input_tokens: 25 });
    }
    if (request.url === "/v1/responses") {
      assert.equal(payload.max_output_tokens, 32);
      assert.equal(payload.text.format.type, "json_object");
      return json({ usage: { total_tokens: 30 } });
    }
    if (request.url !== "/v1/chat/completions") { response.writeHead(404).end(); return; }
    observed.push(payload);
    if (!payload.stream) return json({ choices: [], usage: { total_tokens: 40 } });
    response.writeHead(200, { "Content-Type": "text/event-stream" });
    response.write('data: {"choices":[{"delta":{"content":"π"}}]}\r\n\r\n');
    if (payload.messages[0].content === "interrupt") {
      await delay(250);
      response.destroy();
      return;
    }
    if (payload.messages[0].content === "burst") {
      peakBurst = Math.max(peakBurst, ++activeBurst);
      if (activeBurst === 2) startBurst();
      await burstGate;
      await delay(20);
      activeBurst--;
    } else {
      beginStream();
      await continueStream;
    }
    response.write('data: {"usage":{"total_');
    response.end('tokens":37}}\r\n\r\ndata: [DONE]\r\n\r\n');
  });
  const upstreamPort = await listen(upstream);
  const free = createServer();
  const workerPort = await listen(free);
  await new Promise(resolve => free.close(resolve));
  const persist = join(dir, "state");
  const config = join(dir, "wrangler.toml");
  const source = (await readFile("wrangler.toml", "utf8"))
    .replace('main = "src/index.ts"', "main = " + JSON.stringify(resolve("src/index.ts").replaceAll("\\", "/")))
    .replace("https://inference.example.com", "http://127.0.0.1:" + upstreamPort)
    .replace('[vars]', '[vars]\nINTERNAL_SECRET = "' + secret + '"\nCOMPILE_AGENT_QUEUE_KEY = "' + agentSecret + '"');
  await writeFile(config, source);
  const args = ["--config", config, "--persist-to", persist];
  const env = { ...process.env, WRANGLER_SEND_METRICS: "false" };
  let worker;
  t.after(async () => {
    endStream();
    releaseBurst();
    upstream.closeAllConnections();
    await new Promise(resolve => upstream.close(resolve));
    if (worker && worker.exitCode === null) {
      const exit = once(worker, "exit");
      worker.kill();
      await exit;
    }
    await rm(dir, { recursive: true, force: true, maxRetries: 5 });
  });
  const accounts = Object.entries(keys).map(([name, key]) => {
    const userId = name === "rotatedA" ? "a" : name;
    return { key: "key:" + sha(key), value: JSON.stringify({ enabled: true, userId, dailyTokenQuota: userId === "b" ? 1000 : 100 }) };
  });
  for (const [index, key] of burstKeys.entries()) {
    accounts.push({ key: "key:" + sha(key), value: JSON.stringify({ enabled: true, userId: "burst-" + index }) });
  }
  const seed = join(dir, "accounts.json");
  await writeFile(seed, JSON.stringify(accounts));
  await exec(process.execPath, [cli, "kv", "bulk", "put", seed, "--local", "--binding", "USERS_KV", ...args], { env });
  worker = spawn(process.execPath, [cli, "dev", "--local", "--show-interactive-dev-session=false",
    "--ip", "127.0.0.1", "--port", String(workerPort), ...args], { env });
  let logs = "";
  worker.stdout.on("data", chunk => { logs += String(chunk); });
  worker.stderr.on("data", chunk => { logs += String(chunk); });
  const base = "http://127.0.0.1:" + workerPort;
  for (let attempt = 0; ; attempt++) {
    try {
      if ((await fetch(base, { signal: AbortSignal.timeout(500) })).status === 404) break;
    } catch { /* Wrangler is starting. */ }
    if (worker.exitCode !== null || attempt >= 80) assert.fail("Worker failed to start: " + logs);
    await delay(250);
  }
  const post = (key, extra = {}) => fetch(base + "/v1/chat/completions", {
    method: "POST", headers: { "Content-Type": "application/json", Authorization: "Bearer " + key },
    body: JSON.stringify({ model, messages: [{ role: "user", content: "test" }], max_tokens: 32, ...extra }),
    signal: AbortSignal.timeout(12_000),
  });
  const agentBody = {
    userId: "10000000-0000-4000-8000-000000000001",
    requestId: "20000000-0000-4000-8000-000000000002",
    input: { input: "test", workspaceStep: true, max_output_tokens: 32 },
  };
  const agent = (action, body = agentBody, key = agentSecret) => fetch(base + "/internal/compile-agent/" + action, {
    method: "POST", headers: { "Content-Type": "application/json", Authorization: "Bearer " + key },
    body: JSON.stringify(body), signal: AbortSignal.timeout(12_000),
  });
  assert.equal((await post("x".repeat(40))).status, 401);
  assert.equal((await post(keys.a, { max_tokens: 2049 })).status, 400);
  const first = await post(keys.a);
  assert.equal(first.status, 200, await first.clone().text());
  assert.equal((await first.json()).usage.total_tokens, 40);
  const streaming = await post(keys.a, { stream: true, stream_options: { include_usage: false } });
  assert.equal(streaming.status, 200);
  await streamStarted;
  const reader = streaming.body.getReader();
  const firstEvent = await reader.read();
  assert.match(new TextDecoder().decode(firstEvent.value), /content/);
  const duplicate = await post(keys.rotatedA);
  assert.equal(duplicate.status, 429);
  assert.equal((await duplicate.json()).error.code, "inference_already_pending");
  const concurrent = await post(keys.b, { stream: true });
  assert.equal(concurrent.status, 200);
  assert.equal((await agent("claim", agentBody, keys.b)).status, 401);
  assert.equal((await agent("claim")).status, 202);
  assert.equal((await agent("count")).status, 409);
  endStream();
  const decoder = new TextDecoder();
  let remaining = "";
  for (;;) {
    const next = await reader.read();
    if (next.done) break;
    remaining += decoder.decode(next.value, { stream: true });
  }
  await concurrent.text();
  assert.match(remaining, /total_tokens":37/);
  assert.equal(observed[1].stream_options.include_usage, true);
  let admitted;
  for (let attempt = 0; attempt < 12; attempt++) {
    admitted = await agent("claim");
    if (admitted.status !== 202) break;
    await admitted.text();
    await delay(100);
  }
  assert.equal(admitted.status, 200);
  assert.equal((await agent("claim")).status, 429);
  assert.equal((await agent("count", { ...agentBody, userId: agentBody.requestId })).status, 409);
  const results = await Promise.all([agent("count"), agent("count")]);
  assert.deepEqual(results.map(response => response.status).sort(), [200, 409]);
  const generated = await agent("generate");
  assert.equal(generated.status, 200);
  assert.equal((await generated.json()).usage.total_tokens, 30);
  assert.equal((await agent("generate")).status, 409);
  assert.equal((await agent("release")).status, 200);

  // A relay can close before its waitUntil settlement completes.
  let exhausted;
  for (let attempt = 0; attempt < 12; attempt++) {
    exhausted = await post(keys.rotatedA);
    if ((await exhausted.clone().json()).error?.code !== "inference_already_pending") break;
    await delay(100);
  }
  assert.equal(exhausted.status, 429);
  assert.equal((await exhausted.json()).error.code, "daily_token_quota_exceeded");

  const interrupted = await post(keys.c, { stream: true, messages: [{ role: "user", content: "interrupt" }] });
  assert.equal(interrupted.status, 200);
  const interruptedReader = interrupted.body.getReader();
  assert.equal((await interruptedReader.read()).done, false);
  await assert.rejects(interruptedReader.read());
  let afterInterrupt;
  for (let attempt = 0; attempt < 20; attempt++) {
    afterInterrupt = await post(keys.c);
    if ((await afterInterrupt.clone().json()).error?.code !== "inference_already_pending") break;
    await delay(100);
  }
  assert.equal(afterInterrupt.status, 429);

  const day = new Date().toISOString().slice(0, 10);
  let synced;
  for (let attempt = 0; attempt < 8; attempt++) {
    const result = await exec(process.execPath, [cli, "kv", "key", "get", "--local", "--binding", "USERS_KV",
      ...args, "usage:a:" + day], { env });
    synced = result.stdout.trim();
    if (synced === "77") break;
    await delay(350);
  }
  assert.equal(synced, "77");

  const burst = Promise.allSettled(burstKeys.map(async key => {
    const reply = await post(key, { stream: true, messages: [{ role: "user", content: "burst" }] });
    const body = await reply.text();
    assert.equal(reply.status, 200, body);
    assert.match(body, /total_tokens":37/);
  }));
  try {
    const started = await Promise.race([burstStarted.then(() => true), burst.then(() => false)]);
    assert.equal(started, true);
    assert.equal(observed.filter(payload => payload.messages[0].content === "burst").length, 2);
  } finally {
    releaseBurst();
  }
  for (const result of await burst) {
    if (result.status === "rejected") throw result.reason;
  }
  assert.equal(peakBurst, 2);
  assert.equal(observed.filter(payload => payload.messages[0].content === "burst").length, 50);
  t.diagnostic("50 distinct users: 50 streamed completions and at most two active upstream requests");
});
