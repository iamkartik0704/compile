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

## Grant tokens for a confirmed purchase

This pilot uses manual fulfillment. The app accepts no payment details. Configure each product’s allowance in the database, and issue a grant after verifying the payment and its associated account. This example uses a test plan and an example account ID. Replace them with your actual plan and account.

```sql
insert into compile_credits.plans (code, tokens)
values ('pilot-pack', 10000);

select public.compile_credit_grant(
  '00000000-0000-0000-0000-000000000000',
  'pilot-pack',
  'manual:receipt-001'
);
```

The allowance comes from the stored plan. A repeated receipt for the same account and plan does not add credits twice. Reusing a receipt for a different account or plan returns an error. Credits accumulate as one-time grants. This pilot has no automatic expiry, renewal, refund, or checkout. A future payment integration should verify the provider event, account, product and currency before calling the grant function with a unique paid order or invoice reference.

A network or provider failure can leave an in-flight reservation temporarily visible as unavailable tokens. A balance refresh or new request releases a hold after ten minutes if recorded usage never arrived. Requests that return a provider rejection release their hold immediately.
