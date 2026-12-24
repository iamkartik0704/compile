# Compile AI credits

Compile-hosted requests use a balance tied to the signed-in Supabase account. The server counts input tokens with the configured model provider, reserves enough tokens for input and bounded output, and then charges the provider-reported total. Unused reserved tokens return to the balance. Your own API keys and local models keep their existing behavior.

## Configure a pilot

1. Apply all migrations in `supabase/migrations` in filename order to the Supabase project used for Compile sign-in.
2. Set `OPENAI_API_KEY` and `COMPILE_CREDIT_MODEL` as Edge Function secrets. Choose a text model that supports both the Responses and input-token-count endpoints. Deploy the `ai-credits` Edge Function from this repository. The function validates the signed-in user with Supabase Auth before using the server-only service role.
3. Set the desktop build’s public values `VITE_SUPABASE_URL`, `VITE_SUPABASE_ANON_KEY`, and `VITE_COMPILE_AI_CREDITS=true`. GitHub Actions reads these from its build variables. Keep the provider key and Supabase service-role key on the server. The desktop route accepts standard Supabase cloud URLs and loopback URLs for development.
4. Open Compile, sign in, and choose **Compile AI (credits)** in the AI model picker. The composer shows the available token balance. The hosted model supports text prompts, including Workspace task and CI Replay context. Hosted replies appear after the provider reports usage and the server settles the request. Use a personally configured provider for image attachments.

Deployment references

- [Deploy Supabase Edge Functions](https://supabase.com/docs/guides/functions/deploy)
- [Supabase function secrets](https://supabase.com/docs/guides/functions/secrets)
- [OpenAI token counting API](https://developers.openai.com/api/docs/guides/token-counting)

## Open-model pilot

Use a staging Supabase project and a server that implements both `POST /v1/responses/input_tokens` and `POST /v1/responses`. Set `COMPILE_INFERENCE_ORIGIN` to the inference gateway's HTTPS origin, `COMPILE_INFERENCE_API_KEY` to its dedicated gateway credential, and `COMPILE_CREDIT_MODEL` to the server's model alias. The gateway credential stays in the Edge Function. Keep live checkout disabled during the pilot.

Bind llama.cpp to a private interface and publish only the two required routes through an authenticated HTTPS gateway. Run a single-model server with a fixed context, disable context shifting, and leave model tools disabled. Verify that the input count includes the chat template, the generation respects its output cap, and the provider reports total usage. Compile caps pilot responses at 512 output tokens per call to fit the desktop request timeout. [llama.cpp server reference](https://github.com/ggml-org/llama.cpp/tree/master/tools/server)

The gateway also needs to support JSON object output for workspace tool calls. A temporary tunnel is suitable for synthetic staging tasks. Its hostname can change when the tunnel restarts. Update `COMPILE_INFERENCE_ORIGIN` after verifying the new URL rejects requests without a valid bearer token and returns the correct usage for an authenticated request. Use a stable, authenticated endpoint before serving customer traffic. [Cloudflare Quick Tunnels](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/)

## Shared inference queue

With the Worker integration enabled, **Compile AI (credits)** chat and workspace tasks wait for the same inference slots as the Worker API. Compile displays a waiting message after the server confirms the queue entry. The desktop polls with the same request ID for up to five minutes and starts generation once admitted. The wallet has no hold while the request is queued. After admission, Supabase reserves and settles the provider's actual usage against that request ID. A duplicate reservation is rejected, and repeating settlement with the original usage does not deduct more credits.

1. Apply the credit ledger migrations to a staging Supabase project, including the reservation replay migration.
2. Update the Caddy or private Nginx configuration from [the inference guide](../worker/README.md) and reload it. The authenticated origin must serve both Responses endpoints. Confirm that the configured llama.cpp model supports JSON output for workspace tasks.
3. Generate a dedicated 64-character lowercase hexadecimal key. Configure it as the Worker's `COMPILE_AGENT_QUEUE_KEY` and the Edge Function's `COMPILE_INFERENCE_QUEUE_KEY`. Set the Edge Function's `COMPILE_INFERENCE_QUEUE_ORIGIN` to that Worker's HTTPS origin. Keep both keys server-side. The deployment order is private origin, Worker, database migration, Edge Function, then a new desktop build.
4. In the new build, sign in to two or more separate staging accounts with test credits. Occupy both slots and submit a third request. Confirm the waiting message appears and the queued wallet balance stays unchanged. When a slot opens, verify the message clears and the wallet decreases exactly by the reported usage. Repeat with a workspace task and cancel it while queued. The canceled poll should not leave a credit hold.

Keep the existing provider settings during migration for clients that use the legacy route and for checkout readiness checks. The Worker uses its model alias for queued inference. The Edge Function remains the sole paid-credit ledger. [Supabase Edge Function limits](https://supabase.com/docs/guides/functions/limits)

## Legacy hosted model concurrency

Apply the hosted inference concurrency migration before deploying the updated Edge Function. The function defaults to two concurrent hosted requests across all accounts. Set the server-side `COMPILE_AI_MAX_CONCURRENT` secret to a whole number from 1 to 16 only after measuring the configured provider. An invalid value disables hosted generation, new live checkout links, and new Starter coupon redemptions until you correct it. Existing payment webhooks still run.

After checking the account, the function claims a shared Postgres slot before token counting or credit reservation. When all slots are in use it returns HTTP 503 with `code: inference_busy` and `Retry-After: 5`. Busy responses leave the token balance intact. A second in-flight request for the same account returns HTTP 429. This limit applies to Compile-hosted generation. Customer-owned model connections and checkout use their existing paths.

The function releases the slot when it finishes. If a worker stops abruptly, the lease expires after three minutes and the next request can reclaim the slot. Credit reservation and settlement keep their existing recovery rules.

Verify on the staging Supabase project with synthetic accounts and test credits. Send bursts of 1, 5, 10, 25, and 50 authenticated requests. Confirm that rejected requests retain their balance, completed requests settle the provider-reported usage, and a rejected account can retry after a slot opens. Record the latency of completed and busy requests separately.

## Razorpay test checkout

The desktop model picker exposes **Get tokens** to signed-in users when checkout is configured. Packs are one-time purchases with no automatic renewal or expiry. Payments and prices are in INR.

| Pack | Price | Tokens |
| --- | ---: | ---: |
| Starter | ₹149 | 100,000 |
| Plus | ₹399 | 300,000 |

1. Create your Razorpay account and use its **Test Mode** API keys.
2. Set these Edge Function secrets in the same Supabase project:

   - `COMPILE_RAZORPAY_MODE=test`
   - `RAZORPAY_KEY_ID` and `RAZORPAY_KEY_SECRET` from Razorpay Test Mode
   - `RAZORPAY_WEBHOOK_SECRET` to a separate randomly generated secret you also configure in Razorpay
   - `RAZORPAY_ACCOUNT_ID` to the merchant account ID (`acc_…`). Required in Live Mode.

3. Use a staging Supabase project, apply the same migrations, and deploy the updated `ai-credits` function with test credentials.
4. In Razorpay Test Mode register `https://<project-ref>.supabase.co/functions/v1/ai-credits/razorpay-webhook` for `payment_link.paid`, `refund.processed`, and `payment.dispute.created`, `payment.dispute.under_review`, `payment.dispute.action_required`, `payment.dispute.won`, `payment.dispute.lost`, and `payment.dispute.closed`. Use the webhook secret from step 2 and configure Razorpay’s webhook alert email. Compile verifies the raw signature and checks the link and its captured, unrefunded payment before fulfillment. [Payment Link events](https://razorpay.com/docs/webhooks/payment-links/) · [Webhook signature verification](https://razorpay.com/docs/webhooks/validate-test/) · [Refund events](https://razorpay.com/docs/webhooks/refunds/) · [Dispute events](https://razorpay.com/docs/webhooks/disputes/)
5. In a credit-enabled Compile build, sign in, choose **Compile AI (credits)**, and buy a pack. Complete a Razorpay test payment in the browser. Return to **Get tokens** and wait for **Test payment confirmed**. Test payments leave the spendable token balance unchanged.
6. Verify delivery in the Razorpay Dashboard. Resend the paid event, then process a test refund. Confirm there is one checkout and one refund review. Check that the review appears in **Get tokens** and that the test purchase has no spendable grant. Exercise the dispute events supported in Test Mode. [Razorpay dispute testing](https://razorpay.com/docs/payments/disputes/test-integration/)

## Go live

Complete Razorpay merchant activation and the staging checks first. In the production Supabase project, set the live API keys, merchant account ID, a separate random webhook secret of at least 32 characters, and `COMPILE_RAZORPAY_MODE=live`. Register the live webhook for the same events. Configure the production AI provider and verify a funded pilot account can generate a response and settle the reported usage. Verify that the desktop build exposes **Get tokens**. Keep `COMPILE_RAZORPAY_ALLOW_LIVE` off until these checks pass, then set it to `true`. Live checkout requires a configured inference credential and `COMPILE_CREDIT_MODEL`. Webhook processing continues if checkout is paused. A verified full live payment credits its original allowance once. [Razorpay merchant activation](https://razorpay.com/docs/payments/set-up/)

Before creating a live payment link, the Edge Function checks that the configured model can count input tokens. If the provider is unavailable, new link creation pauses. To pause new sales manually, turn off `COMPILE_RAZORPAY_ALLOW_LIVE`. Keep the live webhook and credentials in place so already-issued payment links can settle. Outstanding links remain valid until they expire or are cancelled in Razorpay.

## Starter coupon

Set `COMPILE_STARTER_COUPON_CODE` as an Edge Function secret to enable a free Starter pack. Codes use 6–32 ASCII letters, numbers, or hyphens and are case-insensitive. Use a separate code in staging. Configure working hosted inference before publishing the production code, even when paid checkout is paused.

In Compile, sign in with a verified email, choose **Compile AI (credits)** and open **Get tokens**. Enter the code under **Starter coupon** and select **Redeem**. The wallet receives the Starter pack's 100,000 tokens once for the lifetime of the account. The coupon grants tokens directly without a Razorpay order. Removing the code pauses new redemptions. Rotating it preserves past redemptions.

## Payment reviews

Compile fetches refund and dispute evidence from Razorpay before recording a case. An unresolved case on a live purchase pauses new checkouts and new hosted AI requests for that account. In-flight requests can settle normally. If Razorpay has already refunded the payment when the paid event arrives, Compile records the refund against the order and withholds the grant. Repeated deliveries cannot restore credits to a refunded order. Test cases appear in order history and never pause a live balance.

Use the Razorpay Dashboard to reconcile the original payment, refund, and dispute status. Monitor open cases from the privileged SQL editor and act on dispute deadlines in Razorpay.

```sql
select r.case_id, r.payment_id, r.amount as paise, r.recorded_at,
       c.id as checkout_id, c.user_id, c.tokens as quoted_tokens,
       g.tokens as granted_tokens
from compile_credits.payment_reviews r
left join compile_credits.checkouts c
  on c.mode = r.mode and c.payment_id = r.payment_id
left join compile_credits.grants g
  on g.reference = 'razorpay:' || r.payment_id and g.user_id = c.user_id
where r.mode = 'live' and r.resolved_at is null
order by r.recorded_at;
```

Only a database operator can release a hold. Reconcile any granted tokens against the net payment first, including tokens already spent. Record the outcome in `resolution` and set `resolved_at` in the same transaction as any wallet adjustment. Keep the hold open if the balance or provider outcome remains unresolved. If a withheld payment still qualifies for full credits after review, resend its original paid event. The function will fetch current payment details before it fulfills the order.

The paid event can also supply verified refund totals for an order that was already credited. Check for those orders with `provider_refunded_amount > provider_refund_reviewed_amount` on `compile_credits.checkouts` and the corresponding Razorpay grant. Once you reconcile that amount, update `provider_refund_reviewed_amount` in the same transaction as the wallet adjustment and any matching case resolution.

## Manual fulfillment

You can grant pilot tokens after verifying a payment and its associated account. This example uses a separate test plan and an example account ID. Replace them with your actual plan and account.

```sql
insert into compile_credits.plans (code, tokens)
values ('pilot-pack', 10000);

select public.compile_credit_grant(
  '00000000-0000-0000-0000-000000000000',
  'pilot-pack',
  'manual:receipt-001'
);
```

The allowance comes from the stored plan. A repeated receipt for the same account and plan does not add credits twice. Reusing a receipt for a different account or plan returns an error. Use a different reference prefix for manually verified receipts. Razorpay checkout payments are fulfilled by the webhook.

A network or provider failure can leave an in-flight reservation temporarily visible as unavailable tokens. A balance refresh or new request releases a hold after ten minutes if recorded usage never arrived. Requests that return a provider rejection release their hold immediately.
