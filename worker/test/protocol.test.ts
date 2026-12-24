import assert from "node:assert/strict";
import test from "node:test";
import { APIError, chatRequest, usage } from "../src/protocol.ts";
import { relayStream, SSEUsage } from "../src/sse.ts";

const model = "qwen2.5-coder:7b";
const messages = [{ role: "user", content: "Hello" }];
const encoder = new TextEncoder();

test("normalizes max_completion_tokens and forces streaming usage", () => {
  assert.deepEqual(chatRequest({ model, messages, stream: true, max_completion_tokens: 42 }, model, 2048), {
    model, messages, stream: true, max_tokens: 42, stream_options: { include_usage: true },
  });
  for (const value of [0, -1, 2049, 1.5, "10", null]) {
    assert.throws(() => chatRequest({ messages, max_tokens: value }, model, 2048), APIError);
  }
  assert.throws(() => chatRequest({ messages, n: 2 }, model, 2048), APIError);
  assert.throws(() => chatRequest({ messages, n_predict: -1 }, model, 2048), APIError);
});

test("parses usage across UTF-8, CRLF and multiline event boundaries", () => {
  const original = 'data: {"choices":[{"delta":{"content":"π"}}]}\r\n\r\n' +
    'data: {"usage":\r\ndata: {"total_tokens":37}}\r\n\r\ndata: [DONE]\n\n';
  const parser = new SSEUsage();
  for (const byte of encoder.encode(original)) parser.push(Uint8Array.of(byte));
  assert.equal(parser.total, 37);
  assert.equal(usage({ usage: { total_tokens: 0 } }), undefined);
});

test("forwards a streaming chunk before settlement and settles on cancellation", async () => {
  let writer!: ReadableStreamDefaultController<Uint8Array>;
  const source = new ReadableStream<Uint8Array>({ start(controller) { writer = controller; } });
  const billed: Array<number | undefined> = [];
  const relay = relayStream(source, new AbortController().signal, async total => { billed.push(total); });
  const reader = relay.body.getReader();
  const first = encoder.encode('data: {"choices":[]}\n\n');
  writer.enqueue(first);
  assert.deepEqual((await reader.read()).value, first);
  assert.deepEqual(billed, []);
  await reader.cancel();
  await relay.settled;
  assert.deepEqual(billed, [undefined]);
});

test("ignores a giant malformed event and meters the next valid one", () => {
  const parser = new SSEUsage();
  parser.push(encoder.encode("data: " + "x".repeat(66_000) + "\n\n"));
  parser.push(encoder.encode('data: {"usage":{"total_tokens":9}}\n\n'));
  assert.equal(parser.total, 9);
});
