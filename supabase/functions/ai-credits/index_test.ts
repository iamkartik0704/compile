import { createHandler } from "./index.ts";

function equal(actual: unknown, expected: unknown) {
  if (JSON.stringify(actual) !== JSON.stringify(expected)) {
    throw new Error(
      `Expected ${JSON.stringify(expected)}, got ${JSON.stringify(actual)}`,
    );
  }
}

const user = "10000000-0000-0000-0000-000000000000";

function fixture(
  options: {
    balance?: number;
    admission?: number;
    capacity?: number;
    configuredLimit?: string;
    liveCheckout?: boolean;
    countStatus?: number;
    output?: number;
    reply?: Response;
    inferenceOrigin?: string;
    inferenceKey?: string;
    couponCode?: string;
    couponStatus?: string;
    unverifiedEmail?: boolean;
    queueEnabled?: boolean;
    backgroundEnabled?: boolean;
    cloudBYOKEnabled?: boolean;
    loseSettlementReply?: boolean;
  } = {},
) {
  const calls: {
    path: string;
    data: Record<string, unknown>;
    origin: string;
    authorization: string | null;
    redirect?: RequestRedirect;
  }[] = [];
  const env: Record<string, string | undefined> = {
    SUPABASE_URL: "https://project.supabase.co",
    SUPABASE_SERVICE_ROLE_KEY: "service-role-test",
    OPENAI_API_KEY: "provider-test",
    COMPILE_CREDIT_MODEL: "configured-model",
    COMPILE_AI_MAX_CONCURRENT: options.configuredLimit,
    COMPILE_INFERENCE_ORIGIN: options.inferenceOrigin,
    COMPILE_INFERENCE_API_KEY: options.inferenceKey,
    COMPILE_INFERENCE_QUEUE_ORIGIN: options.queueEnabled
      ? "https://worker.example.net"
      : undefined,
    COMPILE_INFERENCE_QUEUE_KEY: options.queueEnabled
      ? "a".repeat(64)
      : undefined,
    COMPILE_STARTER_COUPON_CODE: options.couponCode,
    COMPILE_BACKGROUND_TASK_KEY: options.backgroundEnabled
      ? "b".repeat(64)
      : undefined,
    COMPILE_CLOUD_ALLOWED_USERS: options.backgroundEnabled ? user : undefined,
    COMPILE_CLOUD_BYOK_ENABLED: options.cloudBYOKEnabled ? "true" : undefined,
    ...(options.liveCheckout
      ? {
        COMPILE_RAZORPAY_MODE: "live",
        COMPILE_RAZORPAY_ALLOW_LIVE: "true",
        RAZORPAY_KEY_ID: "rzp_live_fixture",
        RAZORPAY_KEY_SECRET: "fixture-key",
        RAZORPAY_WEBHOOK_SECRET: "fixture-webhook-".repeat(3),
        RAZORPAY_ACCOUNT_ID: "acc_fixture",
      }
      : {}),
  };
  let queueClaims = 0;
  let queueCounting = false;
  let wallet = 5000;
  const settled = new Map<string, number>();
  const fetchMock: typeof fetch = async (input, init) => {
    const { pathname: path, origin } = new URL(String(input));
    const headers = new Headers(init?.headers);
    const data = typeof init?.body === "string" ? JSON.parse(init.body) : {};
    calls.push({
      path,
      data,
      origin,
      authorization: headers.get("Authorization"),
      redirect: init?.redirect,
    });

    switch (path) {
      case "/auth/v1/user":
        return headers.get("Authorization") === "Bearer valid-session"
          ? Response.json({
            id: user,
            email: "user@example.com",
            email_confirmed_at: options.unverifiedEmail ? null : "2026-12-23",
          })
          : new Response(null, { status: 401 });
      case "/rest/v1/rpc/compile_credit_balance":
        return Response.json(options.balance ?? 5000);
      case "/rest/v1/rpc/compile_credit_cloud_pass":
        return Response.json({
          status: data.p_action === "start" ? "started" : "ok",
        });
      case "/rest/v1/rpc/compile_credit_shop":
        return Response.json({ packs: [], orders: [] });
      case "/rest/v1/rpc/compile_credit_redeem_starter":
        return Response.json(
          options.couponStatus
            ? { status: options.couponStatus }
            : { status: "redeemed", tokens: 100_000 },
        );
      case "/rest/v1/rpc/compile_credit_admit":
        return Response.json(options.admission ?? 1);
      case "/rest/v1/rpc/compile_credit_acquire_inference":
        return Response.json(options.capacity ?? 1);
      case "/rest/v1/rpc/compile_credit_release_inference":
        return Response.json(true);
      case "/rest/v1/rpc/compile_credit_reserve":
        return Response.json(options.output ?? 100);
      case "/rest/v1/rpc/compile_credit_settle":
        if (options.queueEnabled) {
          const id = String(data.p_request);
          const used = Number(data.p_used);
          if (settled.has(id)) return Response.json(settled.get(id) === used);
          settled.set(id, used);
          wallet -= used;
          if (options.loseSettlementReply) {
            throw new Error("Settlement committed before connection failed");
          }
        }
        return Response.json(true);
      case "/internal/compile-agent/claim":
        return ++queueClaims === 1
          ? Response.json({ state: "queued" }, { status: 202 })
          : Response.json({ state: "admitted" });
      case "/internal/compile-agent/count":
        if (queueCounting) return Response.json({}, { status: 409 });
        queueCounting = true;
        return Response.json({ input_tokens: 38, max_output_tokens: 512 });
      case "/internal/compile-agent/generate":
        return Response.json({
          usage: { total_tokens: 47 },
          output: [{
            type: "message",
            content: [{ type: "output_text", text: "Hello" }],
          }],
        });
      case "/internal/compile-agent/release":
      case "/internal/compile-agent/cancel":
        return Response.json({ state: "released" });
      case "/v1/responses/input_tokens":
        return options.countStatus
          ? new Response(null, { status: options.countStatus })
          : Response.json({ input_tokens: 38 });
      case "/v1/responses":
        return options.reply ?? Response.json({
          usage: { total_tokens: 47 },
          output: [{
            type: "message",
            content: [{ type: "output_text", text: "Hello" }],
          }],
        });
      default:
        throw new Error("Unexpected endpoint: " + path);
    }
  };

  const handler = createHandler((name) => env[name], fetchMock);
  const invoke = (body: object, token = "valid-session") =>
    handler(
      new Request("http://localhost/functions/v1/ai-credits", {
        method: "POST",
        headers: { Authorization: "Bearer " + token },
        body: JSON.stringify(body),
      }),
    );
  const background = (body: object, key = "b".repeat(64), owner = user) =>
    handler(
      new Request("http://localhost/functions/v1/ai-credits", {
        method: "POST",
        headers: {
          "X-Compile-Background-Key": key,
          "X-Compile-Background-Owner": owner,
        },
        body: JSON.stringify(body),
      }),
    );
  return { invoke, background, calls, walletBalance: () => wallet };
}

Deno.test("cloud pass purchase and task start require separate authenticated callers", async () => {
  const options = { backgroundEnabled: true, cloudBYOKEnabled: true };
  const { invoke, background, calls } = fixture(options);
  const requestId = "20000000-0000-4000-8000-000000000006";
  const buy = { action: "cloud_pass_buy", price: 20000, requestId };
  const start = { action: "cloud_pass_start", requestId };

  equal((await background(buy)).status, 403);
  equal((await invoke(start)).status, 403);
  equal((await background(start, "c".repeat(64))).status, 401);
  equal((await invoke({ ...buy, price: null })).status, 400);
  equal((await invoke({ ...buy, requestId: "invalid" })).status, 400);
  equal(
    (await fixture({ ...options, unverifiedEmail: true }).invoke(buy)).status,
    403,
  );
  equal(
    (await fixture({ ...options, cloudBYOKEnabled: false }).invoke(buy)).status,
    403,
  );

  equal((await invoke({ action: "cloud_pass_status" })).status, 200);
  equal((await invoke(buy)).status, 200);
  equal((await background(start)).status, 200);
  equal(
    calls.filter((call) => call.path.endsWith("/compile_credit_cloud_pass"))
      .map((call) => call.data),
    [
      { p_user: user, p_action: "status", p_id: null, p_price: null },
      { p_user: user, p_action: "buy", p_id: requestId, p_price: 20000 },
      { p_user: user, p_action: "start", p_id: requestId, p_price: null },
    ],
  );
  equal(
    calls.some((call) => call.path.endsWith("/compile_credit_reserve")),
    false,
  );
});

Deno.test("background turns require an allowlisted owner, use the shared queue and settle only once", async () => {
  const { background, calls, walletBalance } = fixture({
    backgroundEnabled: true,
    queueEnabled: true,
    loseSettlementReply: true,
  });
  const body = {
    action: "generate",
    requestId: "20000000-0000-4000-8000-000000000005",
    prompt: "read the file",
  };
  equal((await background(body, "c".repeat(64))).status, 401);
  equal(
    (await background(
      body,
      "b".repeat(64),
      "30000000-0000-0000-0000-000000000000",
    )).status,
    403,
  );
  equal((await background({ ...body, action: "checkout" })).status, 403);
  equal((await background({ ...body, requestId: undefined })).status, 403);
  equal(calls, []);
  equal((await background({ ...body, queueOnly: true })).status, 202);
  equal((await background({ ...body, queueOnly: true })).status, 200);
  equal(walletBalance(), 5000);
  equal(calls.filter((call) => call.path.endsWith("_reserve")), []);
  equal(await (await background(body)).json(), { text: "Hello", charged: 47 });
  equal((await background(body)).status, 409);
  equal(walletBalance(), 4953);
  equal(
    calls.filter((call) => call.path.endsWith("_reserve")).map((call) =>
      call.data.p_user
    ),
    [user],
  );
  equal(
    calls.filter((call) =>
      call.path === "/v1/responses" || call.path === "/auth/v1/user"
    ),
    [],
  );
  equal(
    (await fixture({ backgroundEnabled: true }).background(body)).status,
    503,
  );
});

Deno.test("queued wallet generation reserves once and settles once even after a lost reply", async () => {
  const { invoke, calls, walletBalance } = fixture({
    queueEnabled: true,
    loseSettlementReply: true,
  });
  const requestId = "20000000-0000-4000-8000-000000000002";
  const body = {
    action: "generate",
    requestId,
    prompt: "hi",
    workspaceStep: true,
    user: "another-account",
  };
  const queued = await invoke({ ...body, queueOnly: true });
  equal(queued.status, 202);
  equal(await queued.json(), { status: "queued" });
  equal(queued.headers.get("Retry-After"), "3");
  equal(
    await (await invoke({ ...body, prompt: undefined, queueOnly: true }))
      .json(),
    { status: "admitted" },
  );
  equal(walletBalance(), 5000);
  equal(calls.filter((call) => call.path.endsWith("_reserve")), []);
  const reply = await invoke(body);
  equal(await reply.json(), { text: "Hello", charged: 47 });
  equal((await invoke(body)).status, 409);
  equal(walletBalance(), 4953);
  const reserves = calls.filter((call) => call.path.endsWith("_reserve"));
  equal(reserves.map((call) => call.data), [{
    p_user: user,
    p_request: requestId,
    p_input: 38,
    p_output: 512,
  }]);
  const settlements = calls.filter((call) => call.path.endsWith("_settle"));
  equal(
    settlements.map((call) => call.data),
    Array(2).fill({ p_user: user, p_request: requestId, p_used: 47 }),
  );
  const generation = calls.filter((call) => call.path.endsWith("/generate"));
  equal(generation.map((call) => call.data), [{
    userId: user,
    requestId,
    input: { input: "hi", workspaceStep: true, max_output_tokens: 100 },
  }]);
  equal(generation[0].authorization, "Bearer " + "a".repeat(64));
});

Deno.test("canceling a queued request leaves credits untouched and uses the authenticated account", async () => {
  const { invoke, calls, walletBalance } = fixture({ queueEnabled: true });
  const requestId = "20000000-0000-4000-8000-000000000003";
  equal(
    (await invoke({ action: "generate", requestId, queueOnly: true })).status,
    202,
  );
  equal(
    (await invoke({
      action: "cancel_queue",
      requestId,
      user: "another-account",
    })).status,
    200,
  );
  equal(calls.find((call) => call.path.endsWith("/cancel"))?.data, {
    userId: user,
    requestId,
  });
  equal(calls.filter((call) => /_(reserve|settle)$/.test(call.path)), []);
  equal(walletBalance(), 5000);
});

Deno.test("metering uses the authenticated account and server-side model", async () => {
  const { invoke, calls } = fixture();
  const result = await invoke({
    action: "generate",
    prompt: "hi",
    user: "another-user",
    model: "expensive",
  });
  equal(result.status, 200);
  equal(await result.json(), { text: "Hello", charged: 47 });
  equal(calls.map((call) => call.path), [
    "/auth/v1/user",
    "/rest/v1/rpc/compile_credit_admit",
    "/rest/v1/rpc/compile_credit_acquire_inference",
    "/v1/responses/input_tokens",
    "/rest/v1/rpc/compile_credit_reserve",
    "/v1/responses",
    "/rest/v1/rpc/compile_credit_settle",
    "/rest/v1/rpc/compile_credit_release_inference",
  ]);
  equal(calls[2].data, {
    p_user: user,
    p_request: calls[4].data.p_request,
    p_limit: 2,
  });
  equal(calls[4].data.p_user, user);
  equal(calls[4].data.p_input, 38);
  equal(calls[5].data, {
    model: "configured-model",
    input: "hi",
    truncation: "disabled",
    store: false,
    max_output_tokens: 100,
  });
  equal(calls[6].data, {
    p_user: user,
    p_request: calls[4].data.p_request,
    p_used: 47,
  });
  equal(calls[7].data, { p_user: user, p_request: calls[4].data.p_request });
});

Deno.test("inconsistent positive or missing usage releases the hold and withholds the response", async () => {
  for (const used of [0, 139, undefined]) {
    const { invoke, calls } = fixture({
      reply: Response.json({
        usage: { total_tokens: used },
        output: [{
          type: "message",
          content: [{ type: "output_text", text: "Hello" }],
        }],
      }),
    });
    equal((await invoke({ action: "generate", prompt: "hi" })).status, 502);
    equal(calls.at(-2)?.data.p_used, 0);
  }
});

Deno.test("Starter coupon uses the verified account and server-side allowance", async () => {
  const { invoke, calls } = fixture({ couponCode: "STARTER-TEST" });
  const reply = await invoke({
    action: "redeem_starter",
    code: " starter-test ",
    user: "someone-else",
    plan: "plus",
    tokens: 1_000_000,
  });
  equal(reply.status, 200);
  equal(await reply.json(), { status: "redeemed", tokens: 100_000 });
  equal(calls[1].path, "/rest/v1/rpc/compile_credit_redeem_starter");
  equal(calls[1].data, { p_user: user });
  const balance = await invoke({ action: "balance" });
  equal((await balance.json()).starterCouponEnabled, true);
});

Deno.test("Starter coupon rejects invalid codes, unverified accounts and paused inference", async () => {
  const body = { action: "redeem_starter", code: "STARTER-TEST" };
  for (
    const [options, input, status] of [
      [{}, body, 503],
      [{ couponCode: body.code, unverifiedEmail: true }, body, 403],
      [{ couponCode: body.code }, { ...body, code: "WRONG" }, 400],
      [
        { couponCode: body.code, inferenceOrigin: "https://gateway.example" },
        body,
        503,
      ],
    ] as const
  ) {
    const { invoke, calls } = fixture(options);
    equal((await invoke(input)).status, status);
    equal(calls.map((call) => call.path), ["/auth/v1/user"]);
  }
});

Deno.test("Starter coupon reports a prior redemption and respects payment holds", async () => {
  const body = { action: "redeem_starter", code: "STARTER-TEST" };
  const duplicate = await fixture({
    couponCode: body.code,
    couponStatus: "already_redeemed",
  }).invoke(body);
  equal(duplicate.status, 200);
  equal(await duplicate.json(), { status: "already_redeemed" });
  const held = await fixture({
    couponCode: body.code,
    couponStatus: "payment_review",
  }).invoke(body);
  equal(held.status, 403);
});

Deno.test("the open-model gateway counts and generates with its own key and output limit", async () => {
  const { invoke, calls } = fixture({
    inferenceOrigin: "https://inference.example.com",
    inferenceKey: "gateway-test-key",
  });
  const result = await invoke({
    action: "generate",
    prompt: "hi",
    origin: "https://ignored.example",
    workspaceStep: true,
  });
  equal(result.status, 200);
  equal(await result.json(), { text: "Hello", charged: 47 });
  equal(calls[4].data.p_output, 512);
  for (const call of [calls[3], calls[5]]) {
    equal(call.origin, "https://inference.example.com");
    equal(call.authorization, "Bearer gateway-test-key");
    equal(call.redirect, "error");
    equal(call.data.text, { format: { type: "json_object" } });
    equal(call.data.temperature, 0);
  }
});

Deno.test("invalid gateway configuration never forwards the OpenAI or user credential", async () => {
  for (
    const options of [
      { inferenceOrigin: "http://inference.example.com", inferenceKey: "key" },
      {
        inferenceOrigin: "https://inference.example.com/custom",
        inferenceKey: "key",
      },
      { inferenceOrigin: "https://inference.example.com" },
    ]
  ) {
    const { invoke, calls } = fixture(options);
    equal((await invoke({ action: "generate", prompt: "hi" })).status, 503);
    equal(calls.map((call) => call.path), ["/auth/v1/user"]);
  }
});

Deno.test("invalid sessions and depleted balances never reach inference", async () => {
  const { invoke, calls } = fixture({ admission: 0 });
  equal(
    (await invoke({ action: "generate", prompt: "hi" }, "invalid")).status,
    401,
  );
  equal(calls.length, 1);
  equal((await invoke({ action: "generate", prompt: "hi" })).status, 402);
  equal(calls.length, 3);
});

Deno.test("rate-limited prompts never reach the upstream token counter", async () => {
  const { invoke, calls } = fixture({ admission: -1 });
  equal((await invoke({ action: "generate", prompt: "hi" })).status, 429);
  equal(calls.map((call) => call.path), [
    "/auth/v1/user",
    "/rest/v1/rpc/compile_credit_admit",
  ]);
});

Deno.test("reserve denial and rejected generation do not charge", async () => {
  for (const [output, status] of [[0, 402], [-1, 429]]) {
    const { invoke, calls } = fixture({ output });
    equal((await invoke({ action: "generate", prompt: "hi" })).status, status);
    equal(calls.at(-2)?.path, "/rest/v1/rpc/compile_credit_reserve");
    equal(calls.at(-1)?.path, "/rest/v1/rpc/compile_credit_release_inference");
  }
  const { invoke, calls } = fixture({
    reply: new Response(null, { status: 429 }),
  });
  equal((await invoke({ action: "generate", prompt: "hi" })).status, 502);
  equal(calls.at(-2)?.data.p_used, 0);
});

Deno.test("balance is scoped and long prompts are rejected before provider calls", async () => {
  const { invoke, calls } = fixture();
  equal(await (await invoke({ action: "balance", user: "foreign" })).json(), {
    available: 5000,
    checkoutMode: null,
    starterCouponEnabled: false,
  });
  equal(calls[1].data, { p_user: user });
  equal(
    (await invoke({ action: "generate", prompt: "x".repeat(512 * 1024) }))
      .status,
    413,
  );
  equal(calls.length, 3);
});

Deno.test("a payment review stops hosted AI at admission or reservation", async () => {
  for (
    const [options, lastCall] of [
      [{ admission: -2 }, "admit"],
      [{ output: -2 }, "reserve"],
    ] as const
  ) {
    const { invoke, calls } = fixture(options);
    equal((await invoke({ action: "generate", prompt: "hi" })).status, 403);
    const lastBusinessCall = calls.filter((call) =>
      !call.path.endsWith("/compile_credit_release_inference")
    ).at(-1);
    equal(lastBusinessCall?.path, "/rest/v1/rpc/compile_credit_" + lastCall);
  }
});

Deno.test("shared capacity rejects a request before inference or credit reservation", async () => {
  const { invoke, calls } = fixture({ capacity: 0, configuredLimit: "4" });
  const result = await invoke({
    action: "generate",
    prompt: "hi",
    limit: 999,
  });
  equal(result.status, 503);
  equal(result.headers.get("Retry-After"), "5");
  equal((await result.json()).code, "inference_busy");
  equal(calls.map((call) => call.path), [
    "/auth/v1/user",
    "/rest/v1/rpc/compile_credit_admit",
    "/rest/v1/rpc/compile_credit_acquire_inference",
  ]);
  equal(calls[2].data.p_limit, 4);
});

Deno.test("a duplicate in-flight account and an invalid limit are rejected without provider calls", async () => {
  const inFlight = fixture({ capacity: -1 });
  equal(
    (await inFlight.invoke({ action: "generate", prompt: "hi" })).status,
    429,
  );
  equal(inFlight.calls.length, 3);

  const invalid = fixture({ configuredLimit: "99" });
  equal(
    (await invalid.invoke({ action: "generate", prompt: "hi" })).status,
    503,
  );
  equal(invalid.calls.map((call) => call.path), ["/auth/v1/user"]);
});

Deno.test("a token counting failure releases the acquired lease without reserving credits", async () => {
  const { invoke, calls } = fixture({ countStatus: 503 });
  equal((await invoke({ action: "generate", prompt: "hi" })).status, 502);
  equal(calls.map((call) => call.path), [
    "/auth/v1/user",
    "/rest/v1/rpc/compile_credit_admit",
    "/rest/v1/rpc/compile_credit_acquire_inference",
    "/v1/responses/input_tokens",
    "/rest/v1/rpc/compile_credit_release_inference",
  ]);
  equal(calls[4].data, { p_user: user, p_request: calls[2].data.p_request });
});

Deno.test("an invalid concurrency limit also pauses new live checkout and coupons", async () => {
  const options = { liveCheckout: true, couponCode: "STARTER-TEST" };
  const valid = fixture(options);
  const validShop = await (await valid.invoke({ action: "shop" })).json();
  equal(validShop.checkoutEnabled, true);
  const validBalance = await (await valid.invoke({ action: "balance" })).json();
  equal(validBalance.starterCouponEnabled, true);

  const invalid = fixture({ ...options, configuredLimit: "99" });
  const balance = await (await invalid.invoke({ action: "balance" })).json();
  equal(balance.checkoutMode, "live");
  equal(balance.starterCouponEnabled, false);
  const shop = await (await invalid.invoke({ action: "shop" })).json();
  equal(shop.checkoutEnabled, false);
  equal(
    (await invalid.invoke({ action: "checkout", pack: "starter" })).status,
    503,
  );
  equal(invalid.calls.map((call) => call.path), [
    "/auth/v1/user",
    "/rest/v1/rpc/compile_credit_balance",
    "/auth/v1/user",
    "/rest/v1/rpc/compile_credit_shop",
    "/auth/v1/user",
  ]);
});
