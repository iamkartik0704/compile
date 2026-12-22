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
) {
  const configured = env("COMPILE_RAZORPAY_MODE");
  const keyId = env("RAZORPAY_KEY_ID");
  const keySecret = env("RAZORPAY_KEY_SECRET");
  const webhookSecret = env("RAZORPAY_WEBHOOK_SECRET");
  const mode: PurchaseMode | null =
    configured === "test" && keyId?.startsWith("rzp_test_")
      ? "test"
      : configured === "live" && keyId?.startsWith("rzp_live_")
      ? "live"
      : null;
  const canCreate = mode === "test" ||
    env("COMPILE_RAZORPAY_ALLOW_LIVE") === "true";
  const checkoutMode = keySecret && webhookSecret && canCreate ? mode : null;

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

  return {
    mode: checkoutMode,
    async shop(user: string) {
      if (!checkoutMode) {
        return { mode: null, packs: [], orders: [] };
      }
      const catalog = await rpc("shop", {
        p_user: user,
        p_mode: checkoutMode,
      }) as object;
      return { ...catalog, mode: checkoutMode };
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
      if (order.status !== "create") {
        throw new RequestError(
          429,
          "A checkout is being prepared or the retry limit was reached. Try again shortly.",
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
      const saved = await rpc("bind_checkout", {
        p_user: user,
        p_id: order.id,
        p_link: link.id,
        p_url: url,
      });
      if (saved !== true) {
        throw new RequestError(
          503,
          "Checkout could not be saved. Try again shortly.",
        );
      }
      return { url };
    },

    async webhook(req: Request) {
      if (!mode || !keySecret || !webhookSecret) {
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

      const paid = await razorpay<PaymentLink>("payment_links/" + link.id);
      if (
        paid.id !== link.id || paid.reference_id !== link.reference_id ||
        paid.status !== "paid" ||
        paid.accept_partial !== false || paid.currency !== "INR" ||
        !Number.isSafeInteger(paid.amount) ||
        paid.amount <= 0 || paid.amount !== paid.amount_paid ||
        !paid.payments?.some((entry) =>
          entry.payment_id === payment.id && entry.status === "captured" &&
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
      if (
        captured.id !== payment.id || !paid.order_id ||
        captured.order_id !== paid.order_id ||
        captured.status !== "captured" || captured.captured !== true ||
        captured.amount !== paid.amount ||
        captured.currency !== paid.currency ||
        captured.amount_refunded !== 0
      ) {
        throw new RequestError(
          409,
          "Razorpay has not confirmed an unrefunded captured payment.",
        );
      }
      const applied = await rpc("complete_checkout", {
        p_id: paid.reference_id,
        p_link: paid.id,
        p_payment: payment.id,
        p_amount: paid.amount,
        p_mode: mode,
      });
      if (
        !["credited", "duplicate", "test_paid", "unknown"].includes(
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
