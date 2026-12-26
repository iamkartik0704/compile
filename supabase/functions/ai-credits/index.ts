import { createCheckout } from "./razorpay.ts";
import { readBytes, RequestError } from "./request.ts";

const maxPromptBytes = 512 * 1024;
const maxOutputTokens = 4096;
const defaultInferenceLimit = 2;
const capacityRetrySeconds = 5;
const queueRetrySeconds = 3;
const requestIdPattern = /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/;
const backgroundKeyPattern = /^[a-f0-9]{64}$/;
const cors = {
  "Access-Control-Allow-Origin": "*",
  "Access-Control-Allow-Headers":
    "authorization, apikey, content-type, x-client-info",
  "Access-Control-Allow-Methods": "POST, OPTIONS",
  "Access-Control-Expose-Headers": "Retry-After",
};

function json(
  body: unknown,
  status = 200,
  headers: Record<string, string> = {},
) {
  return Response.json(body, {
    status,
    headers: { ...cors, "Cache-Control": "no-store", ...headers },
  });
}

function matchesBackgroundKey(actual: string, expected: string) {
  if (
    !backgroundKeyPattern.test(actual) || !backgroundKeyPattern.test(expected)
  ) {
    return false;
  }
  let difference = 0;
  for (let i = 0; i < 64; i++) {
    difference |= actual.charCodeAt(i) ^ expected.charCodeAt(i);
  }
  return difference === 0;
}

async function readBody(req: Request) {
  const bytes = await readBytes(req, maxPromptBytes);
  try {
    const body = JSON.parse(
      new TextDecoder("utf-8", { fatal: true }).decode(bytes),
    );
    if (!body || typeof body !== "object" || Array.isArray(body)) {
      throw new Error("Expected object");
    }
    return body;
  } catch {
    throw new RequestError(400, "Send a valid JSON object.");
  }
}

type ModelResponse = {
  usage?: { total_tokens?: number };
  output?: {
    type: string;
    content?: { type: string; text?: string; refusal?: string }[];
  }[];
};

function inferenceEndpoint(env: (name: string) => string | undefined) {
  const configured = env("COMPILE_INFERENCE_ORIGIN")?.trim();
  if (!configured) {
    return {
      origin: "https://api.openai.com",
      key: env("OPENAI_API_KEY")?.trim(),
      maxOutput: maxOutputTokens,
    };
  }
  try {
    const url = new URL(configured);
    // Keep routing server-owned. The model gateway must present a valid TLS
    // certificate, and its credential is separate from the OpenAI credential.
    if (
      url.protocol !== "https:" || url.username || url.password ||
      url.pathname !== "/" || url.search || url.hash
    ) return null;
    return {
      origin: url.origin,
      key: env("COMPILE_INFERENCE_API_KEY")?.trim(),
      maxOutput: 512,
    };
  } catch {
    return null;
  }
}

export function createHandler(
  env: (name: string) => string | undefined,
  request: typeof fetch = fetch,
) {
  const supabase = env("SUPABASE_URL")?.replace(/\/$/, "");
  const serviceRole = env("SUPABASE_SERVICE_ROLE_KEY");
  const inference = inferenceEndpoint(env);
  const model = env("COMPILE_CREDIT_MODEL")?.trim();
  const queueOrigin = env("COMPILE_INFERENCE_QUEUE_ORIGIN")?.trim();
  const queueKey = env("COMPILE_INFERENCE_QUEUE_KEY")?.trim();
  const backgroundKey = env("COMPILE_BACKGROUND_TASK_KEY")?.trim() ?? "";
  const backgroundUsers = new Set(
    (env("COMPILE_CLOUD_ALLOWED_USERS") ?? "").split(",").map((id) =>
      id.trim()
    ),
  );
  const cloudBYOKEnabled = env("COMPILE_CLOUD_BYOK_ENABLED") === "true";
  const queueConfigured = Boolean(queueOrigin || queueKey);
  const queue = (() => {
    try {
      const url = new URL(queueOrigin ?? "");
      if (
        url.protocol !== "https:" || url.username || url.password ||
        url.pathname !== "/" || url.search || url.hash ||
        !queueKey || !/^[a-f0-9]{64}$/.test(queueKey)
      ) return null;
      return { origin: url.origin, key: queueKey };
    } catch {
      return null;
    }
  })();
  const configuredLimit = env("COMPILE_AI_MAX_CONCURRENT")?.trim();
  const inferenceLimit = configuredLimit
    ? (/^(?:[1-9]|1[0-6])$/.test(configuredLimit)
      ? Number(configuredLimit)
      : null)
    : defaultInferenceLimit;
  const hostedAIConfigured = !!inference?.key && !!model &&
    inferenceLimit !== null;
  const couponCode = env("COMPILE_STARTER_COUPON_CODE")?.trim().toUpperCase();
  const couponEnabled = hostedAIConfigured && !!couponCode &&
    /^[A-Z0-9-]{6,32}$/.test(couponCode);

  async function rpc(name: string, data: object) {
    const result = await request(
      `${supabase}/rest/v1/rpc/compile_credit_${name}`,
      {
        method: "POST",
        headers: {
          apikey: serviceRole!,
          Authorization: `Bearer ${serviceRole}`,
          "Content-Type": "application/json",
        },
        redirect: "error",
        body: JSON.stringify(data),
        signal: AbortSignal.timeout(10_000),
      },
    );
    if (!result.ok) {
      throw new RequestError(
        503,
        "The AI credit ledger is temporarily unavailable.",
      );
    }
    return result.json();
  }

  function provider(path: string, data: object, timeout: number) {
    return request(`${inference!.origin}/v1/responses${path}`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${inference!.key}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify(data),
      redirect: "error",
      signal: AbortSignal.timeout(timeout),
    });
  }

  function queuedProvider(
    action: "claim" | "count" | "generate" | "cancel" | "release",
    reservation: { p_user: string; p_request: string },
    timeout: number,
    input?: object,
  ) {
    return request(`${queue!.origin}/internal/compile-agent/${action}`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${queue!.key}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({
        userId: reservation.p_user,
        requestId: reservation.p_request,
        input,
      }),
      redirect: "error",
      signal: AbortSignal.timeout(timeout),
    });
  }

  const checkout = createCheckout(
    env,
    request,
    rpc,
    hostedAIConfigured,
    async () => {
      const ready = await provider("/input_tokens", {
        model,
        input: "Ready",
        truncation: "disabled",
      }, 5_000);
      if (!ready.ok) return false;
      const count = (await ready.json())?.input_tokens;
      return Number.isSafeInteger(count) && count > 0;
    },
  );
  return async (req: Request) => {
    if (req.method === "OPTIONS") {
      return new Response(null, { status: 204, headers: cors });
    }
    if (req.method !== "POST") return json({ error: "Use POST." }, 405);
    let releaseInference: (() => Promise<unknown>) | undefined;
    try {
      if (!supabase || !serviceRole) {
        throw new RequestError(503, "AI credits are unavailable.");
      }
      if (new URL(req.url).pathname.endsWith("/razorpay-webhook")) {
        return json(await checkout.webhook(req));
      }
      const backgroundOwner = req.headers.get("X-Compile-Background-Owner");
      const background = backgroundOwner !== null ||
        req.headers.has("X-Compile-Background-Key");
      let user;
      if (background) {
        if (
          !requestIdPattern.test(backgroundOwner ?? "") ||
          !matchesBackgroundKey(
            req.headers.get("X-Compile-Background-Key") ?? "",
            backgroundKey,
          )
        ) throw new RequestError(401, "Invalid background task credential.");
        if (!backgroundUsers.has(backgroundOwner!)) {
          throw new RequestError(
            403,
            "Cloud tasks are unavailable for this account.",
          );
        }
        user = { id: backgroundOwner };
      } else {
        const authorization = req.headers.get("Authorization") ?? "";
        if (!/^Bearer [^\s,]+$/i.test(authorization)) {
          throw new RequestError(401, "Sign in to use Compile AI credits.");
        }
        const auth = await request(`${supabase}/auth/v1/user`, {
          headers: { apikey: serviceRole, Authorization: authorization },
          redirect: "error",
          signal: AbortSignal.timeout(10_000),
        });
        if (auth.status === 401 || auth.status === 403) {
          throw new RequestError(
            401,
            "Your session expired. Sign in to use Compile AI credits.",
          );
        }
        if (!auth.ok) {
          throw new RequestError(
            503,
            "Account verification is temporarily unavailable.",
          );
        }
        user = await auth.json();
        if (!user.id || user.is_anonymous) {
          throw new RequestError(401, "Sign in to use Compile AI credits.");
        }
      }
      const data = await readBody(req);
      const passAction = data.action;
      if (
        passAction === "cloud_pass_status" || passAction === "cloud_pass_buy" ||
        passAction === "cloud_pass_start"
      ) {
        const fromWorker = passAction === "cloud_pass_start";
        if (
          !cloudBYOKEnabled || !backgroundUsers.has(user.id) ||
          fromWorker !== background || (!background && !user.email_confirmed_at)
        ) {
          throw new RequestError(
            403,
            "Personal-key cloud tasks are unavailable for this account.",
          );
        }
        if (
          passAction !== "cloud_pass_status" &&
          (typeof data.requestId !== "string" ||
            !requestIdPattern.test(data.requestId))
        ) {
          throw new RequestError(
            400,
            "A valid cloud pass request ID is required.",
          );
        }
        if (
          passAction === "cloud_pass_buy" && !Number.isSafeInteger(data.price)
        ) {
          throw new RequestError(
            400,
            "Confirm the displayed cloud pass price.",
          );
        }
        return json(
          await rpc("cloud_pass", {
            p_user: user.id,
            p_action: passAction.slice("cloud_pass_".length),
            p_id: passAction === "cloud_pass_status" ? null : data.requestId,
            p_price: passAction === "cloud_pass_buy" ? data.price : null,
          }),
        );
      }
      if (background) {
        if (!queue) throw new RequestError(503, "The AI queue is unavailable.");
        if (
          (data.action !== "generate" && data.action !== "cancel_queue") ||
          typeof data.requestId !== "string" ||
          !requestIdPattern.test(data.requestId)
        ) throw new RequestError(403, "Invalid background task action.");
        data.workspaceStep = true;
      }
      const account = { p_user: user.id };
      if (data.action === "balance") {
        return json({
          available: await rpc("balance", account),
          checkoutMode: checkout.mode,
          starterCouponEnabled: couponEnabled,
        });
      }
      if (data.action === "redeem_starter") {
        if (!couponEnabled) {
          throw new RequestError(
            503,
            "Starter coupon redemption is unavailable.",
          );
        }
        if (!user.email || !user.email_confirmed_at) {
          throw new RequestError(
            403,
            "Verify your email to redeem the Starter coupon.",
          );
        }
        if (
          typeof data.code !== "string" || data.code.length > 64 ||
          data.code.trim().toUpperCase() !== couponCode
        ) {
          throw new RequestError(400, "This Starter coupon is invalid.");
        }
        const outcome = await rpc("redeem_starter", account) as {
          status: string;
          tokens?: number;
        };
        if (outcome?.status === "payment_review") {
          throw new RequestError(
            403,
            "Coupon redemption is paused while a payment is under review.",
          );
        }
        if (outcome?.status === "already_redeemed") {
          return json({ status: outcome.status });
        }
        if (
          outcome?.status !== "redeemed" ||
          typeof outcome.tokens !== "number" ||
          !Number.isSafeInteger(outcome.tokens) || outcome.tokens <= 0
        ) {
          throw new RequestError(
            503,
            "Starter coupon redemption is unavailable.",
          );
        }
        return json({ status: outcome.status, tokens: outcome.tokens });
      }
      if (data.action === "shop") return json(await checkout.shop(user.id));
      if (data.action === "checkout") {
        return json(await checkout.start(user.id, data.pack));
      }
      if (data.action === "cancel_queue") {
        if (
          typeof data.requestId !== "string" ||
          !requestIdPattern.test(data.requestId)
        ) {
          throw new RequestError(400, "A valid AI request ID is required.");
        }
        if (queue) {
          const canceled = await queuedProvider("cancel", {
            ...account,
            p_request: data.requestId,
          }, 5_000);
          if (!canceled.ok) {
            throw new RequestError(503, "The queue could not be reached.");
          }
        }
        return json({ canceled: true });
      }
      if (data.action !== "generate") {
        throw new RequestError(400, "A text prompt is required.");
      }
      if (!inference?.key || !model || inferenceLimit === null) {
        throw new RequestError(503, "Compile-hosted AI is unavailable.");
      }
      const requestId = data.requestId;
      if (
        requestId !== undefined &&
        (typeof requestId !== "string" || !requestIdPattern.test(requestId))
      ) {
        throw new RequestError(400, "A valid AI request ID is required.");
      }
      const useQueue = queueConfigured && typeof requestId === "string";
      if (useQueue && !queue) {
        throw new RequestError(503, "The AI queue is unavailable.");
      }
      if (
        !(useQueue && data.queueOnly === true) &&
        (typeof data.prompt !== "string" || !data.prompt.trim())
      ) {
        throw new RequestError(400, "A text prompt is required.");
      }
      const admission = await rpc("admit", account);
      if (admission === -2) {
        throw new RequestError(
          403,
          "Compile-hosted AI is paused while a payment is under review.",
        );
      }
      if (admission === 0) {
        throw new RequestError(
          402,
          "Not enough AI credits. Add tokens or choose a shorter prompt.",
        );
      }
      if (admission !== 1) {
        throw new RequestError(
          429,
          "Another request is in progress or the rate limit was reached. Try again shortly.",
        );
      }

      const reservation = {
        ...account,
        p_request: useQueue ? requestId : crypto.randomUUID(),
      };
      if (useQueue && data.queueOnly === true) {
        const lease = await queuedProvider("claim", reservation, 5_000);
        const state = (await lease.json())?.state;
        if (lease.status === 202 && state === "queued") {
          return json({ status: "queued" }, 202, {
            "Retry-After": String(queueRetrySeconds),
          });
        }
        if (lease.status === 429) {
          if (state === "duplicate") {
            throw new RequestError(
              429,
              "Another request is already in progress.",
            );
          }
          throw new RequestError(
            429,
            "The AI queue cannot accept this request. Try again shortly.",
          );
        }
        if (lease.status !== 200 || state !== "admitted") {
          throw new RequestError(503, "The AI queue is unavailable.");
        }
        return json({ status: "admitted" });
      }
      if (!useQueue) {
        const capacity = await rpc("acquire_inference", {
          ...reservation,
          p_limit: inferenceLimit,
        });
        if (capacity === 0) {
          return json(
            {
              error: "Compile AI is busy. Try again in a few seconds.",
              code: "inference_busy",
            },
            503,
            { "Retry-After": String(capacityRetrySeconds) },
          );
        }
        if (capacity === -1) {
          throw new RequestError(
            429,
            "Another request is already in progress.",
          );
        }
        if (capacity !== 1) {
          throw new RequestError(503, "Compile-hosted AI is unavailable.");
        }
        releaseInference = () => rpc("release_inference", reservation);
      }

      // Count the same request that will run, including format overhead.
      const input = {
        model,
        input: data.prompt,
        truncation: "disabled",
        ...(inference.origin !== "https://api.openai.com" &&
            data.workspaceStep === true
          ? {
            text: { format: { type: "json_object" } },
            temperature: 0,
          }
          : {}),
      };
      const queuedInput = {
        input: data.prompt,
        workspaceStep: data.workspaceStep === true,
      };
      const count = useQueue
        ? await queuedProvider("count", reservation, 14_000, queuedInput)
        : await provider("/input_tokens", input, 12_000);
      if (useQueue && count.ok) {
        releaseInference = async () => {
          if (!(await queuedProvider("release", reservation, 5_000)).ok) {
            throw new Error("Queue release failed");
          }
        };
      }
      if (!count.ok) {
        if (useQueue && count.status === 409) {
          throw new RequestError(
            409,
            "The AI request has already started or its slot expired. Try again.",
          );
        }
        if (count.status === 400 || count.status === 413) {
          throw new RequestError(
            400,
            "The hosted model could not count this prompt. Try a shorter prompt.",
          );
        }
        throw new RequestError(
          502,
          "The hosted model could not count this prompt.",
        );
      }
      const { input_tokens: tokens, max_output_tokens: queueOutput } =
        await count.json();
      if (!Number.isSafeInteger(tokens) || tokens <= 0 || tokens > 1_000_000) {
        throw new RequestError(
          502,
          "The hosted model did not provide a usable token count.",
        );
      }
      if (
        useQueue &&
        (!Number.isSafeInteger(queueOutput) || queueOutput < 16 ||
          queueOutput > 512)
      ) {
        throw new RequestError(
          502,
          "The hosted model did not provide a usable output limit.",
        );
      }
      const outputLimit = await rpc("reserve", {
        ...reservation,
        p_input: tokens,
        p_output: useQueue ? queueOutput : inference.maxOutput,
      });
      if (outputLimit === -2) {
        throw new RequestError(
          403,
          "Compile-hosted AI is paused while a payment is under review.",
        );
      }
      if (outputLimit === -1) {
        throw new RequestError(
          429,
          "Another request is in progress or the rate limit was reached. Try again shortly.",
        );
      }
      if (outputLimit === 0) {
        throw new RequestError(
          402,
          "Not enough AI credits. Add tokens or choose a shorter prompt.",
        );
      }

      const settle = async (used: number) => {
        // A second call is safe after a connection error because settlement is idempotent.
        const values = { ...reservation, p_used: used };
        const settled = await rpc("settle", values).catch(() =>
          rpc("settle", values)
        );
        if (!settled) {
          throw new RequestError(
            503,
            "Could not settle the AI credit reservation.",
          );
        }
      };
      const generated = useQueue
        ? await queuedProvider("generate", reservation, 77_000, {
          ...queuedInput,
          max_output_tokens: outputLimit,
        })
        : await provider("", {
          ...input,
          store: false,
          max_output_tokens: outputLimit,
        }, 75_000);
      if (!generated.ok) {
        if (generated.status >= 400 && generated.status < 500) await settle(0);
        throw new RequestError(
          502,
          "The hosted model could not complete the request.",
        );
      }

      const reply: ModelResponse = await generated.json();
      const used = reply.usage?.total_tokens;
      if (
        typeof used !== "number" || !Number.isSafeInteger(used) ||
        used <= 0 || used > tokens + outputLimit
      ) {
        await settle(0);
        throw new RequestError(
          502,
          "The hosted model did not report usable token usage.",
        );
      }
      await settle(used);
      const text = reply.output?.filter((item) => item.type === "message")
        .flatMap((item) => item.content ?? [])
        .map((part) =>
          part.type === "output_text"
            ? part.text
            : part.type === "refusal"
            ? part.refusal
            : ""
        )
        .filter(Boolean).join("\n") ?? "";
      if (!text) {
        throw new RequestError(
          502,
          "The hosted model returned no text. Any reported token usage was recorded.",
        );
      }
      return json({ text, charged: used });
    } catch (error) {
      if (error instanceof RequestError) {
        return json({ error: error.message }, error.status);
      }
      return json({
        error: "Compile-hosted AI is temporarily unavailable. Try again later.",
      }, 503);
    } finally {
      if (releaseInference) {
        try {
          await releaseInference();
        } catch {
          // The lease will expire if the database is temporarily unavailable.
          console.warn("Could not release a hosted inference lease.");
        }
      }
    }
  };
}

if (import.meta.main) Deno.serve(createHandler((name) => Deno.env.get(name)));
