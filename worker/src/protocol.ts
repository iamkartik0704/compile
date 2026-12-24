export interface Env {
  USERS_KV: KVNamespace;
  METER: DurableObjectNamespace;
  ORIGIN_SERVICE?: Pick<Fetcher, "fetch">;
  COMPILE_AGENT_QUEUE_KEY?: string;
  UPSTREAM_BASE_URL: string;
  UPSTREAM_MODE?: string;
  MODEL: string;
  INTERNAL_SECRET?: string;
  UPSTREAM_API_KEY?: string;
  MAX_COMPLETION_TOKENS?: string;
  UPSTREAM_CONTEXT_TOKENS?: string;
  DEFAULT_DAILY_TOKEN_QUOTA?: string;
  MAX_IN_FLIGHT?: string;
  MAX_QUEUED?: string;
  QUEUE_TIMEOUT_SECONDS?: string;
  INFERENCE_TIMEOUT_SECONDS?: string;
}

export class APIError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryAfter?: number;

  constructor(
    status: number,
    code: string,
    message: string,
    retryAfter?: number,
  ) {
    super(message);
    this.status = status;
    this.code = code;
    this.retryAfter = retryAfter;
  }
}

export function errorResponse(error: unknown): Response {
  let known: APIError;
  if (!(error instanceof APIError)) {
    console.error("Inference request failed before a response could be sent.");
    known = new APIError(503, "service_unavailable", "Inference is temporarily unavailable.");
  } else {
    known = error;
  }
  const headers = new Headers({ "Cache-Control": "no-store" });
  if (known.retryAfter !== undefined) headers.set("Retry-After", String(known.retryAfter));
  if (known.status === 401) headers.set("WWW-Authenticate", 'Bearer realm="Compile AI"');
  if (known.status === 405) headers.set("Allow", "POST");
  return Response.json({
    error: {
      message: known.message,
      type: known.status === 429 ? "rate_limit_error"
        : known.status >= 500 ? "server_error" : "invalid_request_error",
      param: null,
      code: known.code,
    },
  }, { status: known.status, headers });
}

export function object(value: unknown): Record<string, unknown> | undefined {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown> : undefined;
}

export function integer(value: unknown, min: number, max = Number.MAX_SAFE_INTEGER): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= min && value <= max;
}

function setting(value: string | undefined, fallback: number, min: number, max: number): number {
  const result = value === undefined ? fallback : Number(value);
  if (!integer(result, min, max)) throw new Error("An inference limit is misconfigured.");
  return result;
}

export function configuration(env: Env) {
  const origin = new URL(env.UPSTREAM_BASE_URL);
  const local = origin.protocol === "http:" && ["127.0.0.1", "localhost", "[::1]"].includes(origin.hostname);
  if ((!local && origin.protocol !== "https:") || origin.username || origin.password ||
      origin.search || origin.hash || origin.hostname.endsWith(".example.com")) {
    throw new Error("Set a trusted inference upstream URL.");
  }
  const mode = env.UPSTREAM_MODE ?? "llama";
  if (mode !== "llama" && mode !== "bounded") throw new Error("Invalid upstream mode.");
  if (mode === "llama" && (!env.INTERNAL_SECRET || !/^[A-Za-z0-9_-]{32,128}$/.test(env.INTERNAL_SECRET))) {
    throw new Error("A strong INTERNAL_SECRET is required for the VM.");
  }
  if (!env.MODEL || env.MODEL.length > 150) throw new Error("Set the upstream model ID.");
  const contextTokens = setting(env.UPSTREAM_CONTEXT_TOKENS, 8192, 256, 1_000_000);
  return {
    base: origin.href.replace(/\/+$/, ""),
    mode,
    model: env.MODEL,
    contextTokens,
    maxOutput: setting(env.MAX_COMPLETION_TOKENS, 2048, 1, Math.min(contextTokens - 1, 2048)),
    dailyQuota: setting(env.DEFAULT_DAILY_TOKEN_QUOTA, 100_000, 1, 100_000_000),
    slots: setting(env.MAX_IN_FLIGHT, 2, 1, 32),
    queueSize: setting(env.MAX_QUEUED, 64, 1, 128),
    queueTimeout: setting(env.QUEUE_TIMEOUT_SECONDS, 300, 1, 360) * 1000,
    timeout: setting(env.INFERENCE_TIMEOUT_SECONDS, 150, 5, 165) * 1000,
  } as const;
}

export async function readJson(
  input: Request | Response,
  limit: number,
  status: number,
): Promise<unknown> {
  const fail = () => new APIError(status, status === 413 ? "body_too_large" : "invalid_upstream_response",
    status === 413 ? "Request body is too large." : "The model returned an oversized response.");
  const length = Number(input.headers.get("Content-Length"));
  if (length > limit) {
    await input.body?.cancel().catch(() => {});
    throw fail();
  }
  if (!input.body) throw fail();
  const reader = input.body.getReader();
  const decoder = new TextDecoder("utf-8", { fatal: true });
  const pieces: string[] = [];
  let size = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.byteLength;
      if (size > limit) throw fail();
      pieces.push(decoder.decode(value, { stream: true }));
    }
    pieces.push(decoder.decode());
    return JSON.parse(pieces.join(""));
  } catch (error) {
    void reader.cancel().catch(() => {});
    if (error instanceof APIError) throw error;
    if (status === 413) throw new APIError(400, "invalid_json", "Send a valid JSON request body.");
    throw new APIError(502, "invalid_upstream_response", "The model returned an invalid response.");
  } finally {
    reader.releaseLock();
  }
}

type Message = { role: "system" | "user" | "assistant"; content: string };
export type Chat = {
  model: string;
  messages: Message[];
  max_tokens: number;
  stream: boolean;
  stream_options?: { include_usage: true };
} & Record<string, unknown>;

const chatFields = new Set([
  "model", "messages", "max_tokens", "max_completion_tokens", "stream", "stream_options", "n",
  "temperature", "top_p", "frequency_penalty", "presence_penalty", "seed", "stop", "response_format",
]);

export function chatRequest(value: unknown, model: string, maxOutput: number): Chat {
  const fail = (message: string) => new APIError(400, "invalid_request", message);
  const data = object(value);
  if (!data) throw fail("Send an object with a messages array.");
  if (Object.keys(data).some(key => !chatFields.has(key))) throw fail("Unsupported chat parameter.");
  if (data.model !== undefined && data.model !== model) {
    throw new APIError(404, "model_not_found", "This endpoint serves only the configured model.");
  }
  if (!Array.isArray(data.messages) || data.messages.length < 1 || data.messages.length > 128) {
    throw fail("Supply between 1 and 128 messages.");
  }
  const messages: Message[] = data.messages.map((entry: unknown) => {
    const message = object(entry);
    const role = message?.role;
    if (!message || (role !== "system" && role !== "user" && role !== "assistant") ||
        typeof message.content !== "string" || Object.keys(message).length !== 2) {
      throw fail("Each message needs a supported role and string content.");
    }
    return { role, content: message.content };
  });
  const legacy = data.max_tokens;
  const modern = data.max_completion_tokens;
  const tokens = legacy ?? modern ?? Math.min(512, maxOutput);
  if (!integer(tokens, 1, maxOutput) || (legacy !== undefined && !integer(legacy, 1, maxOutput)) ||
      (modern !== undefined && !integer(modern, 1, maxOutput)) ||
      (legacy !== undefined && modern !== undefined && legacy !== modern)) {
    throw fail("Set one consistent, positive completion limit of at most " + maxOutput + " tokens.");
  }
  if (data.stream !== undefined && typeof data.stream !== "boolean") throw fail("stream must be a boolean.");
  const stream = data.stream === true;
  if (data.n !== undefined && data.n !== 1) throw fail("Only n=1 is supported.");
  if (data.stream_options !== undefined) {
    const options = object(data.stream_options);
    if (!stream || !options || Object.keys(options).some(key => key !== "include_usage") ||
        (options.include_usage !== undefined && typeof options.include_usage !== "boolean")) {
      throw fail("stream_options may only specify include_usage for streaming requests.");
    }
  }
  const payload: Chat = { model, messages, max_tokens: tokens, stream };
  for (const [key, min, max] of [
    ["temperature", 0, 2], ["top_p", 0, 1], ["frequency_penalty", -2, 2], ["presence_penalty", -2, 2],
  ] as const) {
    const option = data[key];
    if (option === undefined) continue;
    if (typeof option !== "number" || !Number.isFinite(option) || option < min || option > max) {
      throw fail(key + " is out of range.");
    }
    payload[key] = option;
  }
  if (data.seed !== undefined) {
    if (!integer(data.seed, 0, 2 ** 31 - 1)) throw fail("seed must be a non-negative 32-bit integer.");
    payload.seed = data.seed;
  }
  if (data.stop !== undefined) {
    const stops: unknown[] = Array.isArray(data.stop) ? data.stop : [data.stop];
    if (!stops.length || stops.length > 4 || stops.some(s => typeof s !== "string" || !s.length || s.length > 256)) {
      throw fail("stop must contain up to four short strings.");
    }
    payload.stop = data.stop;
  }
  if (data.response_format !== undefined) {
    const format = object(data.response_format);
    if (!format || Object.keys(format).length !== 1 || (format.type !== "text" && format.type !== "json_object")) {
      throw fail("response_format supports text or json_object.");
    }
    payload.response_format = format;
  }
  if (stream) payload.stream_options = { include_usage: true };
  return payload;
}

export function usage(value: unknown): number | undefined {
  // A successful generated response cannot consume zero total tokens.
  const total = object(object(value)?.usage)?.total_tokens;
  return integer(total, 1, 1_000_000) ? total : undefined;
}
