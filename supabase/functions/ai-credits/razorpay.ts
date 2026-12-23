import { readBytes, RequestError } from "./request.ts";

type Rpc = (name: string, data: object) => Promise<unknown>;
type PurchaseMode = "test" | "live";
type Payment = { payment_id: string; amount: number; status: string };
type PaymentLink = {
  id: string;
  short_url: string;
  reference_id: string;
  amount: number;
  amount_paid: number;
  currency: string;
  status: string;
  accept_partial: boolean;
  order_id: string;
  payments?: Payment[] | null;
};

type CapturedPayment = {
  id: string;
  order_id: string;
  status: string;
  captured: boolean;
  amount: number;
  currency: string;
  amount_refunded: number;
};

type PaymentReview = {
  id: string;
  payment_id: string;
  amount: number;
  currency: string;
  status: string;
};

const disputeEvents = new Set([
  "payment.dispute.created",
  "payment.dispute.under_review",
  "payment.dispute.action_required",
  "payment.dispute.won",
  "payment.dispute.lost",
  "payment.dispute.closed",
]);

function hostedCheckoutURL(input: string) {
  const url = new URL(input);
  if (url.origin !== "https://rzp.io" || url.username || url.password) {
    throw new RequestError(
      502,
      "Razorpay returned an invalid checkout address.",
    );
  }
  return url.href;
}

async function validSignature(
  raw: Uint8Array<ArrayBuffer>,
  signature: string,
  secret: string,
) {
  if (!/^[0-9a-f]{64}$/i.test(signature)) return false;
  const key = await crypto.subtle.importKey(
    "raw",
    new TextEncoder().encode(secret),
    { name: "HMAC", hash: "SHA-256" },
    false,
    ["verify"],
  );
  const bytes = Uint8Array.from(
    signature.match(/../g)!,
    (byte) => parseInt(byte, 16),
  );
  return crypto.subtle.verify("HMAC", key, bytes, raw);
}

export function createCheckout(
  env: (name: string) => string | undefined,
  request: typeof fetch,
  rpc: Rpc,
  hostedAIConfigured: boolean,
  hostedAIReady: () => Promise<boolean>,
) {
  const configured = env("COMPILE_RAZORPAY_MODE");
  const keyId = env("RAZORPAY_KEY_ID");
  const keySecret = env("RAZORPAY_KEY_SECRET");
  const webhookSecret = env("RAZORPAY_WEBHOOK_SECRET");
  const merchant = env("RAZORPAY_ACCOUNT_ID");
  const mode: PurchaseMode | null =
    configured === "test" && keyId?.startsWith("rzp_test_")
      ? "test"
      : configured === "live" && keyId?.startsWith("rzp_live_")
      ? "live"
      : null;
  const canCreate = mode === "test" ||
    (hostedAIConfigured && env("COMPILE_RAZORPAY_ALLOW_LIVE") === "true");
  const configuredSecrets = keySecret && webhookSecret && (
    mode === "test" ||
    (mode === "live" && /^acc_[a-zA-Z0-9]+$/.test(merchant ?? "") &&
      webhookSecret.length >= 32 && webhookSecret !== keySecret)
  );
  const checkoutMode = configuredSecrets && canCreate ? mode : null;

  async function razorpay<T>(path: string, body?: object): Promise<T> {
    const response = await request(
      `https://api.razorpay.com/v1/${path}`,
      {
        method: body ? "POST" : "GET",
        headers: {
          Authorization: `Basic ${btoa(`${keyId}:${keySecret}`)}`,
          "Content-Type": "application/json",
        },
        body: body ? JSON.stringify(body) : undefined,
        redirect: "error",
        signal: AbortSignal.timeout(12_000),
      },
    );
    if (!response.ok) {
      throw new RequestError(
        502,
        "Razorpay could not process the checkout. Try again shortly.",
      );
    }
    return response.json();
  }

  async function reviewPayment(
    kind: "refund" | "dispute",
    reported: Partial<PaymentReview> | undefined,
  ) {
    const caseId = reported?.id;
    const paymentId = reported?.payment_id;
    const casePattern = kind === "refund"
      ? /^rfnd_[a-zA-Z0-9]+$/
      : /^disp_[a-zA-Z0-9]+$/;
    if (
      typeof caseId !== "string" || !casePattern.test(caseId) ||
      typeof paymentId !== "string" || !/^pay_[a-zA-Z0-9]+$/.test(paymentId)
    ) {
      throw new RequestError(
        400,
        "Invalid Razorpay payment review identifiers.",
      );
    }

    const path = kind === "refund"
      ? `payments/${paymentId}/refunds/${caseId}`
      : `disputes/${caseId}`;
    const review = await razorpay<PaymentReview>(path);
    if (review.id !== caseId || review.payment_id !== paymentId) {
      throw new RequestError(
        409,
        "Razorpay returned a different payment review.",
      );
    }
    if (review.currency !== "INR") return;
    if (!Number.isSafeInteger(review.amount) || review.amount <= 0) {
      throw new RequestError(
        409,
        "Razorpay returned an invalid review amount.",
      );
    }
    if (kind === "refund" && review.status !== "processed") {
      throw new RequestError(409, "Razorpay has not confirmed the refund.");
    }
    // A won event can arrive before an older dispute event. The provider's
    // current state is authoritative, and an existing hold needs reconciliation.
    if (kind === "dispute" && review.status === "won") return;

    await rpc("record_payment_review", {
      p_mode: mode,
      p_case: caseId,
      p_payment: paymentId,
      p_amount: review.amount,
    });
  }

  return {
    mode: configuredSecrets ? mode : null,
    async shop(user: string) {
      if (!configuredSecrets) {
        return { mode: null, checkoutEnabled: false, packs: [], orders: [] };
      }
      const catalog = await rpc("shop", {
        p_user: user,
        p_mode: mode,
      }) as object;
      return { ...catalog, mode, checkoutEnabled: !!checkoutMode };
    },

    async start(user: string, code: unknown) {
      if (!checkoutMode) {
        throw new RequestError(503, "Checkout is unavailable.");
      }
      if (typeof code !== "string" || !/^[a-z0-9-]{1,32}$/.test(code)) {
        throw new RequestError(400, "Choose an available pack.");
      }
      const order = await rpc("start_checkout", {
        p_user: user,
        p_code: code,
        p_mode: checkoutMode,
      }) as {
        status: string;
        id: string;
        amount: number;
        tokens: number;
        expires: number;
        url: string;
      };
      if (order.status === "existing") {
        return { url: hostedCheckoutURL(order.url) };
      }
      if (order.status === "unknown_pack") {
        throw new RequestError(400, "Choose an available pack.");
      }
      if (order.status === "payment_review") {
        throw new RequestError(
          403,
          "Checkout is paused while a payment is under review.",
        );
      }
      if (order.status !== "create") {
        throw new RequestError(
          429,
          "A checkout is being prepared or the retry limit was reached. Try again shortly.",
        );
      }
      if (
        checkoutMode === "live" && !(await hostedAIReady().catch(() => false))
      ) {
        throw new RequestError(
          503,
          "New purchases are paused while Compile-hosted AI is unavailable.",
        );
      }

      const link = await razorpay<PaymentLink>("payment_links", {
        reference_id: order.id,
        amount: order.amount,
        currency: "INR",
        accept_partial: false,
        expire_by: order.expires,
        description: `Compile AI – ${order.tokens} tokens`,
      });
      if (
        !/^plink_[a-zA-Z0-9]+$/.test(link.id) ||
        link.reference_id !== order.id ||
        link.amount !== order.amount || link.currency !== "INR" ||
        link.accept_partial !== false || link.status !== "created"
      ) {
        throw new RequestError(
          502,
          "Razorpay returned an unexpected checkout.",
        );
      }
      const url = hostedCheckoutURL(link.short_url);
      const binding = {
        p_user: user,
        p_id: order.id,
        p_link: link.id,
        p_url: url,
      };
      const saved = await rpc("bind_checkout", binding).catch(() =>
        rpc("bind_checkout", binding)
      );
      if (saved !== true) {
        throw new RequestError(
          503,
          "Checkout could not be saved. Try again shortly.",
        );
      }
      return { url };
    },

    async webhook(req: Request) {
      if (!mode || !configuredSecrets || !webhookSecret) {
        throw new RequestError(503, "Checkout is unavailable.");
      }
      const raw = await readBytes(req, 64 * 1024);
      if (
        !(await validSignature(
          raw,
          req.headers.get("X-Razorpay-Signature") ?? "",
          webhookSecret,
        ))
      ) {
        throw new RequestError(401, "Invalid Razorpay signature.");
      }

      let event;
      try {
        event = JSON.parse(new TextDecoder().decode(raw));
      } catch {
        throw new RequestError(400, "Invalid Razorpay event.");
      }
      if (merchant && event?.account_id !== merchant) {
        throw new RequestError(403, "Razorpay merchant did not match.");
      }
      if (event?.event === "refund.processed") {
        await reviewPayment("refund", event.payload?.refund?.entity);
        return { received: true };
      }
      if (disputeEvents.has(event?.event)) {
        await reviewPayment("dispute", event.payload?.dispute?.entity);
        return { received: true };
      }
      if (event?.event !== "payment_link.paid") return { received: true };

      const link = event.payload?.payment_link?.entity;
      const payment = event.payload?.payment?.entity;
      if (
        typeof link?.reference_id !== "string" ||
        !/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(
          link.reference_id,
        )
      ) {
        return { received: true }; // Another product's Payment Link.
      }
      if (
        typeof link?.id !== "string" || !/^plink_[a-zA-Z0-9]+$/.test(link.id) ||
        typeof payment?.id !== "string" ||
        !/^pay_[a-zA-Z0-9]+$/.test(payment.id)
      ) {
        throw new RequestError(400, "Invalid Razorpay payment identifiers.");
      }

      const known = await rpc("checkout_matches", {
        p_id: link.reference_id,
        p_link: link.id,
        p_mode: mode,
      });
      if (known === false) return { received: true };
      if (known !== true) {
        throw new RequestError(503, "The checkout could not be verified.");
      }
      const paid = await razorpay<PaymentLink>("payment_links/" + link.id);
      if (
        paid.id !== link.id || paid.reference_id !== link.reference_id ||
        paid.status !== "paid" ||
        paid.accept_partial !== false || paid.currency !== "INR" ||
        !Number.isSafeInteger(paid.amount) ||
        paid.amount <= 0 || paid.amount !== paid.amount_paid ||
        !paid.payments?.some((entry) =>
          entry.payment_id === payment.id &&
          (entry.status === "captured" || entry.status === "refunded") &&
          entry.amount === paid.amount
        )
      ) {
        throw new RequestError(
          409,
          "Razorpay has not confirmed the full payment.",
        );
      }
      const captured = await razorpay<CapturedPayment>(
        "payments/" + payment.id,
      );
      const refunded = captured.amount_refunded;
      if (
        captured.id !== payment.id || !paid.order_id ||
        captured.order_id !== paid.order_id ||
        (captured.status !== "captured" && captured.status !== "refunded") ||
        captured.captured !== true ||
        captured.amount !== paid.amount ||
        captured.currency !== paid.currency ||
        !Number.isSafeInteger(refunded) || refunded < 0 ||
        refunded > paid.amount ||
        (captured.status === "refunded" && refunded === 0)
      ) {
        throw new RequestError(
          409,
          "Razorpay has not confirmed the captured payment details.",
        );
      }
      const applied = await rpc("complete_verified_checkout", {
        p_id: paid.reference_id,
        p_link: paid.id,
        p_payment: payment.id,
        p_amount: paid.amount,
        p_mode: mode,
        p_refunded: refunded,
      });
      if (
        ![
          "credited",
          "duplicate",
          "test_paid",
          "unknown",
          "payment_review",
          "refunded",
        ]
          .includes(
            String(applied),
          )
      ) {
        throw new RequestError(
          409,
          "The payment did not match the original checkout.",
        );
      }
      return { received: true };
    },
  };
}
