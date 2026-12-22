# Compile AI credits

Compile-hosted requests use a balance tied to the signed-in Supabase account. The server counts the input with OpenAI, reserves enough tokens for input and bounded output, and then charges the provider-reported total. Unused reserved tokens return to the balance. Your own API keys and local models keep their existing behavior.

## Configure a pilot

1. Apply `supabase/migrations/20261223000000_ai_token_credits.sql` to the Supabase project used for Compile sign-in.
2. Set `OPENAI_API_KEY` and `COMPILE_CREDIT_MODEL` as Edge Function secrets. Choose a text model that supports both the Responses and input-token-count endpoints. Deploy the `ai-credits` Edge Function from this repository. The function validates the signed-in user with Supabase Auth before using the server-only service role.
3. Set the desktop build’s public values `VITE_SUPABASE_URL`, `VITE_SUPABASE_ANON_KEY`, and `VITE_COMPILE_AI_CREDITS=true`. Keep the provider key and Supabase service-role key on the server. The desktop route accepts standard Supabase cloud URLs and loopback URLs for development.
4. Open Compile, sign in, and choose **Compile AI (credits)** in the AI model picker. The composer shows the available token balance. The hosted model supports text prompts, including Workspace task and CI Replay context. Hosted replies appear after the provider reports usage and the server settles the request. Use a personally configured provider for image attachments.

Deployment references

- [Deploy Supabase Edge Functions](https://supabase.com/docs/guides/functions/deploy)
- [Supabase function secrets](https://supabase.com/docs/guides/functions/secrets)
- [OpenAI token counting API](https://developers.openai.com/api/docs/guides/token-counting)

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
   - `RAZORPAY_WEBHOOK_SECRET` to a separate secret you also configure in Razorpay

3. Apply the Razorpay pack migration after the credit ledger migration, then deploy the updated `ai-credits` function.
4. In Razorpay Test Mode register `https://<project-ref>.supabase.co/functions/v1/ai-credits/razorpay-webhook` for **payment_link.paid**. Use the webhook secret from step 2. The function verifies the original signed request and checks that the payment link and its captured, unrefunded payment match before recording the outcome. [Payment Link events](https://razorpay.com/docs/webhooks/payment-links/) · [Webhook signature verification](https://razorpay.com/docs/webhooks/validate-test/) · [Fetch a payment](https://razorpay.com/docs/api/payments/fetch-with-id/)
5. In a credit-enabled Compile build, sign in, choose **Compile AI (credits)**, and buy a pack. Complete a Razorpay test payment in the browser. Return to **Get tokens** and wait for **Test payment confirmed**. Test payments leave the spendable token balance unchanged.

Live checkout stays disabled until the account uses live credentials, `COMPILE_RAZORPAY_MODE=live`, and `COMPILE_RAZORPAY_ALLOW_LIVE=true`. Register the webhook in Razorpay Live Mode with a separate secret. In live mode a verified full payment credits the originally quoted allowance once. You can pause new checkout links by turning off the allow-live flag while keeping the live webhook configured for existing links. The integration currently handles successful payments only. Refunds and disputes require manual handling.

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
