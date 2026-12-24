import { InferenceMeter, meter } from "./meter.ts";
import { APIError, chatRequest, configuration, errorResponse, integer, object, readJson, usage } from "./protocol.ts";
import type { Chat, Env } from "./protocol.ts";
import { relayStream } from "./sse.ts";

export { InferenceMeter };

const MAX_JSON_BYTES = 128 * 1024;
const MAX_UPSTREAM_JSON_BYTES = 2 * 1024 * 1024;
type Config = ReturnType<typeof configuration>;

async function authenticate(request: Request, env: Env, defaultQuota: number) {
  const match = request.headers.get("Authorization")?.match(/^Bearer ([A-Za-z0-9_-]{32,160})$/i);
  if (!match?.[1]) throw new APIError(401, "invalid_api_key", "Supply a valid Bearer API key.");
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(match[1]));
  const hash = Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, "0")).join("");
  const record = object(await env.USERS_KV.get("key:" + hash, { type: "json" }));
  if (!record || record.enabled !== true || typeof record.userId !== "string" ||
      !/^[A-Za-z0-9_-]{1,80}$/.test(record.userId)) {
    throw new APIError(401, "invalid_api_key", "Supply a valid Bearer API key.");
  }
  const quota = record.dailyTokenQuota ?? defaultQuota;
  if (!integer(quota, 1, 100_000_000)) throw new APIError(401, "invalid_api_key", "This API key has an invalid quota.");
  return { userId: record.userId, quota };
}

function quotaExceeded(): APIError {
  const now = Date.now();
  const next = (Math.floor(now / 86_400_000) + 1) * 86_400_000;
  return new APIError(429, "daily_token_quota_exceeded",
    "This request exceeds your remaining daily AI token quota. The quota resets at 00:00 UTC.",
    Math.max(1, Math.ceil((next - now) / 1000)));
}

async function upstreamRequest(
  env: Env,
  config: Config,
  path: string,
  body: unknown,
  signal: AbortSignal,
) {
  const headers = new Headers({ "Content-Type": "application/json" });
  if (config.mode === "llama" && env.INTERNAL_SECRET) headers.set("X-Internal-Secret", env.INTERNAL_SECRET);
  if (config.mode === "bounded" && env.UPSTREAM_API_KEY) {
    headers.set("Authorization", "Bearer " + env.UPSTREAM_API_KEY);
  }
  const url = config.base + path;
  const options: RequestInit = {
    method: "POST", headers, body: JSON.stringify(body), redirect: "error", signal,
  };
  if (config.mode === "llama" && env.ORIGIN_SERVICE) {
    return env.ORIGIN_SERVICE.fetch(url, options);
  }
  return fetch(url, options);
}

async function reservation(env: Env, config: Config, payload: Chat, signal: AbortSignal): Promise<number> {
  if (config.mode === "bounded") return config.contextTokens;
  const template = await upstreamRequest(env, config, "/apply-template", payload, signal);
  if (!template.ok) {
    void template.body?.cancel().catch(() => {});
    if (template.status === 400 || template.status === 422) {
      throw new APIError(400, "invalid_conversation", "The model could not format these messages.");
    }
    throw new APIError(503, "tokenizer_unavailable", "The token counter is unavailable.");
  }
  const prompt = object(await readJson(template, MAX_UPSTREAM_JSON_BYTES, 502))?.prompt;
  if (typeof prompt !== "string") throw new APIError(502, "invalid_tokenizer_response", "Token counting failed.");
  const response = await upstreamRequest(env, config, "/tokenize", {
    content: prompt, add_special: true, parse_special: true,
  }, signal);
  if (!response.ok) {
    void response.body?.cancel().catch(() => {});
    throw new APIError(503, "tokenizer_unavailable", "The token counter is unavailable.");
  }
  const tokens = object(await readJson(response, MAX_UPSTREAM_JSON_BYTES, 502))?.tokens;
  if (!Array.isArray(tokens) || !tokens.length || tokens.some(id => !integer(id, 0))) {
    throw new APIError(502, "invalid_tokenizer_response", "Token counting failed.");
  }
  const requested = tokens.length + payload.max_tokens;
  if (requested > config.contextTokens) {
    throw new APIError(400, "context_length_exceeded", "The prompt and requested output exceed the model context.");
  }
  // Leave a small reserve for special-token differences between builds.
  return Math.min(config.contextTokens, requested + 8);
}

const agentRoute = "/internal/compile-agent/";
const uuid = /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i;

async function hostedAgent(request: Request, env: Env, config: Config, action: string): Promise<Response> {
  const secret = env.COMPILE_AGENT_QUEUE_KEY;
  const provided = request.headers.get("Authorization")?.match(/^Bearer ([a-f0-9]{64})$/)?.[1];
  if (!secret || !/^[a-f0-9]{64}$/.test(secret)) {
    throw new APIError(503, "service_unavailable", "Compile's agent queue is unavailable.");
  }
  const encoder = new TextEncoder();
  if (!provided || !crypto.subtle.timingSafeEqual(encoder.encode(secret), encoder.encode(provided))) {
    throw new APIError(401, "invalid_api_key", "Supply the Compile agent service credential.");
  }
  if (config.mode !== "llama") throw new APIError(503, "service_unavailable", "Compile's agent origin is unavailable.");
  const body = object(await readJson(request, 512 * 1024 + 1024, 413));
  if (typeof body?.userId !== "string" || !uuid.test(body.userId) ||
      typeof body.requestId !== "string" || !uuid.test(body.requestId)) {
    throw new APIError(400, "invalid_request", "A user and request identifier are required.");
  }

  const userId = "wallet:" + body.userId.toLowerCase();
  const id = userId + ":" + body.requestId.toLowerCase();
  const stub = env.METER.get(env.METER.idFromName("inference"));
  const status = (state: string, code = 200) => Response.json({ state }, {
    status: code, headers: { "Cache-Control": "no-store" },
  });
  if (action === "claim") {
    const now = Date.now();
    const outcome = await meter(stub, "wallet-claim", {
      id, userId, slots: config.slots, queueSize: config.queueSize, wallet: true,
      quota: Number.MAX_SAFE_INTEGER, day: Math.floor(now / 86_400_000),
      queueUntil: now + config.queueTimeout, timeout: 20_000,
    });
    if (outcome === "waiting") return status("queued", 202);
    if (outcome === "ok") return status("admitted");
    return status(outcome, 429);
  }
  if (action === "cancel" || action === "release") {
    if (action === "cancel") await meter(stub, "wallet-cancel", { id });
    else await meter(stub, "finish", { id, total: 0 });
    return status("released");
  }
  if (action !== "count" && action !== "generate") {
    throw new APIError(404, "not_found", "Unknown Compile agent action.");
  }
  const input = object(body.input);
  if (typeof input?.input !== "string" || !input.input.trim() ||
      (action === "generate" && !integer(input.max_output_tokens, 16, Math.min(config.maxOutput, 512)))) {
    throw new APIError(400, "invalid_request", "Supply a text prompt with a supported output limit.");
  }
  const lease = await meter(stub, action === "count" ? "wallet-count" : "wallet-generate", { id });
  if (lease !== "ok") throw new APIError(409, "agent_lease_unavailable", "The model slot is no longer available.");
  const payload = {
    model: config.model, input: input.input, truncation: "disabled",
    ...(input.workspaceStep === true ? { text: { format: { type: "json_object" } }, temperature: 0 } : {}),
    ...(action === "generate" ? { store: false, max_output_tokens: input.max_output_tokens } : {}),
  };
  const signal = AbortSignal.any([
    request.signal, AbortSignal.timeout(action === "count" ? 12_000 : 75_000),
  ]);
  try {
    const reply = await upstreamRequest(env, config, action === "count" ? "/v1/responses/input_tokens" : "/v1/responses",
      payload, signal);
    if (!reply.ok) {
      void reply.body?.cancel().catch(() => {});
      throw new APIError(reply.status >= 400 && reply.status < 500 ? 400 : 502,
        "upstream_error", "The hosted model could not complete this request.");
    }
    const result = await readJson(reply, MAX_UPSTREAM_JSON_BYTES, 502);
    const headers = { "Cache-Control": "no-store" };
    if (action === "count") {
      const tokens = object(result)?.input_tokens;
      if (!integer(tokens, 1, 1_000_000)) {
        throw new APIError(502, "invalid_tokenizer_response", "The hosted model did not report a usable token count.");
      }
      const maxOutput = Math.min(512, config.maxOutput, config.contextTokens - tokens);
      if (maxOutput < 16) throw new APIError(400, "context_length_exceeded", "The prompt exceeds the model context.");
      return Response.json({ input_tokens: tokens, max_output_tokens: maxOutput }, { headers });
    }
    return Response.json(result, { headers });
  } catch (error) {
    if (action === "count") await meter(stub, "finish", { id, total: 0 }).catch(() => {});
    throw error;
  }
}

async function handle(request: Request, env: Env, ctx: ExecutionContext): Promise<Response> {
  const path = new URL(request.url).pathname;
  if (path !== "/v1/chat/completions" && !path.startsWith(agentRoute)) {
    throw new APIError(404, "not_found", "Use POST /v1/chat/completions.");
  }
  if (request.method !== "POST") throw new APIError(405, "method_not_allowed", "Use POST for chat completions.");
  if (!/^application\/json(?:\s*;|$)/i.test(request.headers.get("Content-Type") ?? "")) {
    throw new APIError(415, "unsupported_media_type", "Use Content-Type: application/json.");
  }
  const config = configuration(env);
  if (path.startsWith(agentRoute)) return hostedAgent(request, env, config, path.slice(agentRoute.length));
  const account = await authenticate(request, env, config.dailyQuota);
  const payload = chatRequest(await readJson(request, MAX_JSON_BYTES, 413), config.model, config.maxOutput);
  const id = crypto.randomUUID();
  const stub = env.METER.get(env.METER.idFromName("inference"));
  async function finish(total: number | null) {
    try {
      await meter(stub, "finish", { id, total });
    } catch {
      // Retrying is safe even if the original settlement committed before the connection failed.
      await meter(stub, "finish", { id, total });
    }
  }
  const start = Date.now();
  const queueLimit = AbortSignal.timeout(config.queueTimeout);
  const queueSignal = AbortSignal.any([queueLimit, request.signal]);
  const claimRequest = {
    id, ...account, slots: config.slots, timeout: config.timeout, queueSize: config.queueSize,
    queueUntil: start + config.queueTimeout, day: Math.floor(start / 86_400_000),
  };
  try {
    for (;;) {
      queueSignal.throwIfAborted();
      const claim = await meter(stub, "claim", claimRequest, queueSignal);
      if (claim === "ok") break;
      if (claim === "waiting") continue;
      if (claim === "quota") throw quotaExceeded();
      if (claim === "duplicate") {
        throw new APIError(429, "inference_already_pending", "This account already has a queued or running request.", 5);
      }
      if (claim === "full") {
        throw new APIError(429, "inference_queue_full", "The AI queue is full. Retry shortly.", 10);
      }
      throw new APIError(429, "inference_queue_timeout", "Timed out waiting for AI. Retry shortly.", 10);
    }
  } catch (error) {
    ctx.waitUntil(finish(0).catch(() => console.error("The inference queue will expire this request.")));
    if (queueLimit.aborted) {
      throw new APIError(429, "inference_queue_timeout", "Timed out waiting for AI. Retry shortly.", 10);
    }
    throw error;
  }

  const deadline = AbortSignal.timeout(config.timeout);
  const signal = AbortSignal.any([deadline, request.signal]);
  let charge: number | null = 0;
  let streaming = false;
  try {
    const reserved = await reservation(env, config, payload, signal);
    const hold = await meter(stub, "hold", { id, reserved });
    if (hold === "quota") throw quotaExceeded();
    if (hold !== "ok") throw new APIError(503, "meter_unavailable", "Token reservation expired. Retry shortly.", 5);

    // Unknown usage after dispatch is billed at the reservation to prevent unmetered requests.
    signal.throwIfAborted();
    charge = null;
    const reply = await upstreamRequest(env, config, "/v1/chat/completions", payload, signal);
    if (!reply.ok) {
      void reply.body?.cancel().catch(() => {});
      if (reply.status >= 400 && reply.status < 500) charge = 0;
      if (reply.status === 429 || reply.status === 503) {
        throw new APIError(503, "inference_busy", "AI is busy. Retry shortly.", 5);
      }
      throw new APIError(502, "upstream_error", "The upstream model declined the request.");
    }

    if (payload.stream) {
      if (!reply.body || !reply.headers.get("Content-Type")?.toLowerCase().startsWith("text/event-stream")) {
        void reply.body?.cancel().catch(() => {});
        throw new APIError(502, "invalid_upstream_response", "The model did not return an event stream.");
      }
      const relay = relayStream(reply.body, signal, async total => {
        if (total !== undefined && total > reserved) console.error("Streaming usage exceeded its reserved bound.");
        await finish(total ?? null);
      });
      streaming = true;
      ctx.waitUntil(relay.settled);
      return new Response(relay.body, {
        headers: { "Content-Type": "text/event-stream; charset=utf-8", "Cache-Control": "no-store, no-transform" },
      });
    }

    const completion = await readJson(reply, MAX_UPSTREAM_JSON_BYTES, 502);
    const total = usage(completion);
    if (total === undefined) throw new APIError(502, "usage_unavailable", "The model did not report token usage.");
    charge = total;
    if (total > reserved) {
      console.error("Model usage exceeded its reserved bound.");
      throw new APIError(502, "usage_out_of_bounds", "The model reported usage outside its configured bound.");
    }
    return Response.json(completion, { headers: { "Cache-Control": "no-store" } });
  } catch (error) {
    if (deadline.aborted) throw new APIError(504, "inference_timeout", "The inference request timed out.");
    if (error instanceof APIError) throw error;
    throw new APIError(502, "upstream_error", "The model request could not be completed.");
  } finally {
    if (!streaming) {
      await finish(charge).catch(() => {
        console.error("Usage settlement failed; the meter will reconcile the hold.");
      });
    }
  }
}

export default {
  async fetch(request: Request, env: Env, ctx: ExecutionContext): Promise<Response> {
    try {
      return await handle(request, env, ctx);
    } catch (error) {
      return errorResponse(error);
    }
  },
} satisfies ExportedHandler<Env>;
