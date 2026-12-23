begin;

alter table compile_credits.checkouts add column provider_refunded_amount integer not null default 0
  check (provider_refunded_amount between 0 and amount);
alter table compile_credits.checkouts add column provider_refund_reviewed_amount integer not null default 0
  check (provider_refund_reviewed_amount between 0 and provider_refunded_amount);

create or replace function compile_credits.account_under_review(p_user uuid)
returns boolean language sql stable set search_path = '' as $$
  select exists (
    select from compile_credits.checkouts c join compile_credits.payment_reviews r
      on r.mode = c.mode and r.payment_id = c.payment_id
    where c.user_id = p_user and c.mode = 'live' and r.resolved_at is null
  ) or exists (
    select from compile_credits.checkouts c join compile_credits.grants g
      on g.reference = 'razorpay:' || c.payment_id and g.user_id = c.user_id
    where c.user_id = p_user and c.mode = 'live'
      and c.provider_refunded_amount > c.provider_refund_reviewed_amount
  );
$$;

create function public.compile_credit_checkout_matches(p_id uuid, p_link text, p_mode text)
returns boolean language sql stable security definer set search_path = '' as $$
  select exists (
    select from compile_credits.checkouts
    where id = p_id and mode = p_mode and (link_id is null or link_id = p_link)
  );
$$;

create or replace function public.compile_credit_bind_checkout(p_user uuid, p_id uuid, p_link text, p_url text)
returns boolean language plpgsql security definer set search_path = '' as $$
begin
  if p_link is null or p_link !~ '^plink_[a-zA-Z0-9]+$'
     or p_url is null or p_url !~ '^https://rzp\.io/' then return false; end if;
  update compile_credits.checkouts set link_id = p_link, link_url = p_url
    where id = p_id and user_id = p_user and link_id is null and expires_at > now();
  if found then return true; end if;
  return exists (
    select from compile_credits.checkouts
    where id = p_id and user_id = p_user and link_id = p_link and link_url = p_url
  );
end;
$$;

-- A paid delivery may first reach Compile after the payment has been refunded.
-- Record the provider total and associate the payment for reconciliation.
create function public.compile_credit_complete_verified_checkout(
  p_id uuid, p_link text, p_payment text, p_amount integer, p_mode text, p_refunded integer
)
returns text language plpgsql security definer set search_path = '' as $$
declare
  checkout compile_credits.checkouts%rowtype;
begin
  if p_payment is null or p_payment !~ '^pay_[a-zA-Z0-9]+$'
     or p_amount is null or p_refunded is null or p_refunded not between 0 and p_amount
     or p_mode is null or p_mode not in ('test', 'live') then return 'mismatch'; end if;

  perform pg_advisory_xact_lock(hashtextextended('compile:razorpay:' || p_mode || ':' || p_payment, 0));
  select * into checkout from compile_credits.checkouts where id = p_id for update;
  if not found then return 'unknown'; end if;
  if checkout.link_id is null or checkout.link_id is distinct from p_link
     or checkout.amount is distinct from p_amount or checkout.mode is distinct from p_mode
     or (checkout.payment_id is not null and checkout.payment_id <> p_payment) then return 'mismatch'; end if;

  perform 1 from compile_credits.wallets where user_id = checkout.user_id for update;
  if checkout.payment_id is null or p_refunded > checkout.provider_refunded_amount then
    update compile_credits.checkouts set payment_id = p_payment, paid_at = coalesce(paid_at, now()),
      provider_refunded_amount = greatest(provider_refunded_amount, p_refunded) where id = p_id;
  end if;
  if compile_credits.payment_under_review(p_mode, p_payment) then return 'payment_review'; end if;
  if greatest(p_refunded, checkout.provider_refunded_amount) > 0 then return 'refunded'; end if;
  if checkout.mode = 'test' then
    if checkout.payment_id is not null then return 'duplicate'; end if;
    return 'test_paid';
  end if;

  insert into compile_credits.grants(reference, user_id, plan_code, tokens)
    values ('razorpay:' || p_payment, checkout.user_id, checkout.plan_code, checkout.tokens)
    on conflict (reference) do nothing;
  if not found then return 'duplicate'; end if;
  update compile_credits.wallets set available = available + checkout.tokens where user_id = checkout.user_id;
  return 'credited';
end;
$$;

-- Preserve the entry point used by an older Edge Function during deployment.
create or replace function public.compile_credit_complete_checkout(
  p_id uuid, p_link text, p_payment text, p_amount integer, p_mode text
)
returns text language sql security definer set search_path = '' as $$
  select public.compile_credit_complete_verified_checkout(p_id, p_link, p_payment, p_amount, p_mode, 0);
$$;

create or replace function public.compile_credit_shop(p_user uuid, p_mode text)
returns jsonb language sql security definer set search_path = '' as $$
  with account as (select compile_credits.account_under_review(p_user) as held)
  select jsonb_build_object(
    'paymentReview', account.held,
    'packs', coalesce((
      select jsonb_agg(jsonb_build_object('code', k.code, 'label', k.label, 'paise', k.paise, 'tokens', p.tokens) order by k.paise)
      from compile_credits.packs k join compile_credits.plans p using (code)
      where p.active
    ), '[]'::jsonb),
    'orders', coalesce((
      select jsonb_agg(to_jsonb(recent) order by recent.created_at desc)
      from (
        select id, c.plan_code, c.tokens, amount, mode, paid_at, expires_at, created_at, provider_refunded_amount,
          (compile_credits.payment_under_review(mode, payment_id) or (
            mode = 'live' and g.reference is not null
            and provider_refunded_amount > provider_refund_reviewed_amount
          )) as payment_review,
          g.reference is not null as credited,
          case when not account.held and paid_at is null and expires_at > now() then link_url end as link_url
        from compile_credits.checkouts c
        left join compile_credits.grants g on g.reference = 'razorpay:' || c.payment_id and g.user_id = c.user_id
        where c.user_id = p_user and mode = p_mode
        order by created_at desc limit 5
      ) recent
    ), '[]'::jsonb)
  ) from account;
$$;

revoke all on function public.compile_credit_checkout_matches(uuid,text,text),
  public.compile_credit_complete_verified_checkout(uuid,text,text,integer,text,integer)
  from public, anon, authenticated;
grant execute on function public.compile_credit_checkout_matches(uuid,text,text),
  public.compile_credit_complete_verified_checkout(uuid,text,text,integer,text,integer)
  to service_role;

commit;
