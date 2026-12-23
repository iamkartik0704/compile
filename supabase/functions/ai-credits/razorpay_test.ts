import { createHandler } from "./index.ts";

const order = "eaf33d39-f43e-41d1-a804-5ff452817c34";
const user = "10000000-0000-0000-0000-000000000000";
const link = "plink_Pack";
const payment = "pay_Pack";
const merchant = "acc_Compile";
const webhookSecret = "compile-test-webhook-secret-for-fixtures";
const refund = {
  id: "rfnd_Pack",
  payment_id: payment,
  amount: 1000,
  currency: "INR",
  status: "processed",
};
const dispute = { ...refund, id: "disp_Pack", status: "lost" };
const url = "https://rzp.io/rzp/sample";
const paid = {
  id: link,
  order_id: "order_pack",
  reference_id: order,
  status: "paid",
  currency: "INR",
  amount: 14900,
  amount_paid: 14900,
  accept_partial: false,
  payments: [{ payment_id: payment, status: "captured", amount: 14900 }],
};
const captured = {
  id: payment,
  order_id: paid.order_id,
  status: "captured",
  captured: true,
  amount: 14900,
  currency: "INR",
  amount_refunded: 0,
};
function equal(actual: unknown, expected: unknown) {
  if (JSON.stringify(actual) !== JSON.stringify(expected)) {
    throw new Error(
      `Expected ${JSON.stringify(expected)}, got ${JSON.stringify(actual)}`,
    );
  }
}

function fixture({
  mode = "test",
  allowLive,
  proof = paid,
  paymentProof = captured,
  shortURL = url,
  fulfillment = "test_paid",
  refundProof = refund,
  disputeProof = dispute,
  merchantId = merchant,
  hostedAIConfigured = true,
  hostedAIReady = true,
  checkoutMatches = true,
  bindConnectionLost = false,
}: {
  mode?: string;
  allowLive?: string;
  proof?: typeof paid;
  paymentProof?: typeof captured;
  shortURL?: string;
  fulfillment?: string;
  refundProof?: typeof refund;
  disputeProof?: typeof dispute;
  merchantId?: string;
  hostedAIConfigured?: boolean;
  hostedAIReady?: boolean;
  checkoutMatches?: boolean;
  bindConnectionLost?: boolean;
} = {}) {
  const calls: { path: string; data: Record<string, unknown> }[] = [];
  let bindAttempts = 0;
  const env: Record<string, string | undefined> = {
    SUPABASE_URL: "https://project.supabase.co",
    SUPABASE_SERVICE_ROLE_KEY: "server-test",
    COMPILE_RAZORPAY_MODE: mode,
    COMPILE_RAZORPAY_ALLOW_LIVE: allowLive,
    RAZORPAY_KEY_ID: `rzp_${mode}_fake`,
    RAZORPAY_KEY_SECRET: "key-secret",
    RAZORPAY_WEBHOOK_SECRET: webhookSecret,
    RAZORPAY_ACCOUNT_ID: merchantId,
    OPENAI_API_KEY: hostedAIConfigured ? "test-provider-key" : undefined,
    COMPILE_CREDIT_MODEL: hostedAIConfigured ? "test-model" : undefined,
  };
  const fetchMock: typeof fetch = async (input, init) => {
    const path = new URL(String(input)).pathname;
    const data = typeof init?.body === "string" ? JSON.parse(init.body) : {};
    const headers = new Headers(init?.headers);
    calls.push({ path, data });
    if (path.includes("/payment_links")) {
      equal(
        headers.get("authorization"),
        "Basic " + btoa(`rzp_${mode}_fake:key-secret`),
      );
    }
    switch (path) {
      case "/auth/v1/user":
        return Response.json({ id: user });
      case "/rest/v1/rpc/compile_credit_shop":
        return Response.json({ packs: [], orders: [] });
      case "/rest/v1/rpc/compile_credit_start_checkout":
        return Response.json({
          status: "create",
          id: order,
          amount: 14900,
          tokens: 100000,
          expires: 1819000000,
        });
      case "/v1/responses/input_tokens":
        return hostedAIReady
          ? Response.json({ input_tokens: 10 })
          : new Response(null, { status: 503 });
      case "/v1/payment_links":
        return Response.json({
          ...paid,
          status: "created",
          short_url: shortURL,
        });
      case "/v1/payment_links/" + link:
        return Response.json(proof);
      case "/v1/payments/" + payment:
        return Response.json(paymentProof);
      case `/v1/payments/${payment}/refunds/${refund.id}`:
        return Response.json(refundProof);
      case "/v1/disputes/" + dispute.id:
        return Response.json(disputeProof);
      case "/rest/v1/rpc/compile_credit_record_payment_review":
        return Response.json(null);
      case "/rest/v1/rpc/compile_credit_bind_checkout":
        bindAttempts++;
        if (bindConnectionLost && bindAttempts === 1) {
          throw new Error("Lost the checkout binding response.");
        }
        return Response.json(true);
      case "/rest/v1/rpc/compile_credit_checkout_matches":
        return Response.json(checkoutMatches);
      case "/rest/v1/rpc/compile_credit_complete_verified_checkout":
        return Response.json(fulfillment);
      default:
        throw new Error("Unexpected endpoint: " + path);
    }
  };
  const handler = createHandler((name) => env[name], fetchMock);
  const root = "http://localhost/functions/v1/ai-credits";
  return {
    calls,
    checkout: () =>
      handler(
        new Request(root, {
          method: "POST",
          headers: { Authorization: "Bearer test-session" },
          body: JSON.stringify({
            action: "checkout",
            pack: "starter",
            amount: 1,
            user: "foreign",
          }),
        }),
      ),
    webhook: async (
      {
        tamper = false,
        eventName = "payment_link.paid",
        account = merchant,
      } = {},
    ) => {
      const body = JSON.stringify({
        event: eventName,
        account_id: account,
        payload: {
          payment_link: { entity: { id: link, reference_id: order } },
          payment: { entity: { id: payment } },
          refund: { entity: { id: refund.id, payment_id: payment } },
          dispute: { entity: { id: dispute.id, payment_id: payment } },
        },
      });
      const text = new TextEncoder();
      const hmac = await crypto.subtle.importKey(
        "raw",
        text.encode(webhookSecret),
        {
          name: "HMAC",
          hash: "SHA-256",
        },
        false,
        ["sign"],
      );
      const bytes = new Uint8Array(
        await crypto.subtle.sign("HMAC", hmac, text.encode(body)),
      );
      const signature = [...bytes].map((n) => n.toString(16).padStart(2, "0"))
        .join("");
      return handler(
        new Request(root + "/razorpay-webhook", {
          method: "POST",
          headers: { "X-Razorpay-Signature": signature },
          body: tamper ? body + " " : body,
        }),
      );
    },
  };
}

Deno.test("checkout takes price and account from the server", async () => {
  const { checkout, calls } = fixture();
  const result = await checkout();
  equal(result.status, 200);
  equal(await result.json(), { url });
  equal(calls[1].data, { p_user: user, p_code: "starter", p_mode: "test" });
  equal(calls[2].data.amount, 14900);
  equal(calls[3].data, { p_user: user, p_id: order, p_link: link, p_url: url });
});

Deno.test("checkout retries the same link binding when its response is lost", async () => {
  const { checkout, calls } = fixture({ bindConnectionLost: true });
  equal((await checkout()).status, 200);
  equal(calls.filter((call) => call.path === "/v1/payment_links").length, 1);
  equal(calls.at(-1), calls.at(-2));
});

Deno.test("checkout rejects untrusted links and keeps live mode off by default", async () => {
  const invalid = fixture({ shortURL: "https://rzp.io.example.com/i/fake" });
  equal((await invalid.checkout()).status, 502);
  equal(invalid.calls.length, 3);
  const disabled = fixture({ mode: "live" });
  equal((await disabled.checkout()).status, 503);
  equal(disabled.calls.length, 1);
  const paused = fixture({ mode: "live", fulfillment: "credited" });
  equal((await paused.webhook()).status, 200);
  equal(paused.calls.at(-1)?.data.p_mode, "live");
});

Deno.test("webhook verifies raw signature then fetches full captured payment", async () => {
  const { webhook, calls } = fixture({
    mode: "live",
    allowLive: "true",
    fulfillment: "credited",
  });
  equal((await webhook({ tamper: true })).status, 401);
  equal(
    (await webhook({ eventName: "payment_link.partially_paid" })).status,
    200,
  );
  equal(calls.length, 0);
  equal((await webhook()).status, 200);
  equal(calls.map((call) => call.path), [
    "/rest/v1/rpc/compile_credit_checkout_matches",
    "/v1/payment_links/" + link,
    "/v1/payments/" + payment,
    "/rest/v1/rpc/compile_credit_complete_verified_checkout",
  ]);
  equal(calls[3].data, {
    p_id: order,
    p_link: link,
    p_payment: payment,
    p_amount: 14900,
    p_mode: "live",
    p_refunded: 0,
  });
});

Deno.test("already refunded captured payments are acknowledged and reconciled", async () => {
  const { webhook, calls } = fixture({
    paymentProof: { ...captured, status: "refunded", amount_refunded: 14900 },
    fulfillment: "refunded",
  });
  equal((await webhook()).status, 200);
  equal(calls.at(-1)?.data.p_refunded, 14900);
});

Deno.test("paid links for a different checkout are ignored before calling Razorpay", async () => {
  const { webhook, calls } = fixture({ checkoutMatches: false });
  equal((await webhook()).status, 200);
  equal(calls.map(({ path }) => path), [
    "/rest/v1/rpc/compile_credit_checkout_matches",
  ]);
});

Deno.test("mismatched captured payments and invalid refund totals cannot fulfill", async () => {
  for (
    const paymentProof of [
      { ...captured, amount_refunded: 15000 },
      { ...captured, status: "refunded", amount_refunded: 0 },
      { ...captured, order_id: "order_other" },
    ]
  ) {
    const { webhook, calls } = fixture({ paymentProof });
    equal((await webhook()).status, 409);
    equal(calls.length, 3);
  }
});

Deno.test("incorrect payment evidence cannot reach fulfillment", async () => {
  for (
    const proof of [
      { ...paid, reference_id: crypto.randomUUID() },
      { ...paid, currency: "USD" },
      { ...paid, amount_paid: 5 },
      {
        ...paid,
        payments: [{
          amount: 14900,
          payment_id: payment,
          status: "authorized",
        }],
      },
    ]
  ) {
    const { webhook, calls } = fixture({ proof });
    equal((await webhook()).status, 409);
    equal(calls.length, 2);
  }
});

Deno.test("payment reviews require verified provider evidence even while checkout is paused", async () => {
  const { webhook, calls } = fixture({ mode: "live" });
  equal(
    (await webhook({ eventName: "refund.processed", tamper: true })).status,
    401,
  );
  equal((await webhook({ account: "acc_Other" })).status, 403);
  equal(calls.length, 0);
  for (
    const [eventName, caseId, path] of [
      [
        "refund.processed",
        refund.id,
        `/v1/payments/${payment}/refunds/${refund.id}`,
      ],
      ["payment.dispute.created", dispute.id, "/v1/disputes/" + dispute.id],
    ]
  ) {
    equal((await webhook({ eventName })).status, 200);
    equal(calls.at(-2)?.path, path);
    equal(calls.at(-1), {
      path: "/rest/v1/rpc/compile_credit_record_payment_review",
      data: {
        p_mode: "live",
        p_case: caseId,
        p_payment: payment,
        p_amount: 1000,
      },
    });
  }
});

Deno.test("unprocessed refunds, mismatched disputes and stale dispute events cannot create a hold", async () => {
  const pending = fixture({ refundProof: { ...refund, status: "pending" } });
  equal((await pending.webhook({ eventName: "refund.processed" })).status, 409);
  equal(pending.calls.length, 1);
  const mismatch = fixture({
    disputeProof: { ...dispute, payment_id: "pay_Other" },
  });
  equal(
    (await mismatch.webhook({ eventName: "payment.dispute.lost" })).status,
    409,
  );
  equal(mismatch.calls.length, 1);
  const won = fixture({ disputeProof: { ...dispute, status: "won" } });
  equal(
    (await won.webhook({ eventName: "payment.dispute.created" })).status,
    200,
  );
  equal(won.calls.length, 1);
});

Deno.test("live checkout requires the merchant ID and acknowledges payments withheld for review", async () => {
  const incomplete = fixture({
    mode: "live",
    allowLive: "true",
    merchantId: "",
  });
  equal((await incomplete.checkout()).status, 503);
  equal((await incomplete.webhook()).status, 503);
  const held = fixture({ mode: "live", fulfillment: "payment_review" });
  equal((await held.webhook()).status, 200);
});

Deno.test("missing hosted AI configuration pauses live sales without stopping paid webhooks or test checkout", async () => {
  const live = fixture({
    mode: "live",
    allowLive: "true",
    hostedAIConfigured: false,
    fulfillment: "credited",
  });
  equal((await live.checkout()).status, 503);
  equal(live.calls.map((call) => call.path), ["/auth/v1/user"]);
  equal((await live.webhook()).status, 200);
  const test = fixture({ hostedAIConfigured: false });
  equal((await test.checkout()).status, 200);
});

Deno.test("a live inference outage blocks new payment links and leaves webhook handling available", async () => {
  const { checkout, webhook, calls } = fixture({
    mode: "live",
    allowLive: "true",
    hostedAIReady: false,
    fulfillment: "credited",
  });
  equal((await checkout()).status, 503);
  equal(calls.map(({ path }) => path), [
    "/auth/v1/user",
    "/rest/v1/rpc/compile_credit_start_checkout",
    "/v1/responses/input_tokens",
  ]);
  equal((await webhook()).status, 200);
  const recovered = fixture({ mode: "live", allowLive: "true" });
  equal((await recovered.checkout()).status, 200);
});
