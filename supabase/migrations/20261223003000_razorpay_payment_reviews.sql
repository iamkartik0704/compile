begin;

-- Keep provider evidence independent of delivery order. A refund or dispute
-- can arrive before the paid webhook associates that payment with a checkout.
create table compile_credits.payment_reviews (
  mode text not null check (mode in ('test', 'live')),
  case_id text not null check (case_id ~ '^(rfnd|disp)_[a-zA-Z0-9]+$'),
  payment_id text not null check (payment_id ~ '^pay_[a-zA-Z0-9]+$'),
  amount integer not null check (amount > 0),
  recorded_at timestamptz not null default now(),
  resolved_at timestamptz,
  resolution text,
  primary key (mode, case_id),
  check ((resolved_at is null and resolution is null)
      or (resolved_at is not null and nullif(btrim(resolution), '') is not null))
);
alter table compile_credits.payment_reviews enable row level security;
revoke all on compile_credits.payment_reviews from public, anon, authenticated, service_role;
create index payment_reviews_open on compile_credits.payment_reviews(mode, payment_id)
  where resolved_at is null;

create function compile_credits.payment_under_review(p_mode text, p_payment text)
returns boolean language sql stable set search_path = '' as $$
  select exists (
    select from compile_credits.payment_reviews
    where mode = p_mode and payment_id = p_payment and resolved_at is null
  );
$$;

create function compile_credits.account_under_review(p_user uuid)
returns boolean language sql stable set search_path = '' as $$
  select exists (
    select from compile_credits.checkouts c join compile_credits.payment_reviews r
      on r.mode = c.mode and r.payment_id = c.payment_id
    where c.user_id = p_user and c.mode = 'live' and r.resolved_at is null
  );
$$;

create function public.compile_credit_record_payment_review(
  p_mode text, p_case text, p_payment text, p_amount integer
)
returns void language plpgsql security definer set search_path = '' as $$
begin
  -- Use the same lock order as fulfillment, then serialize against spending.
  perform pg_advisory_xact_lock(hashtextextended('compile:razorpay:' || p_mode || ':' || p_payment, 0));
  perform 1 from compile_credits.wallets w join compile_credits.checkouts c using (user_id)
    where c.mode = p_mode and c.payment_id = p_payment for update of w;
  insert into compile_credits.payment_reviews(mode, case_id, payment_id, amount)
    values(p_mode, p_case, p_payment, p_amount)
    on conflict (mode, case_id) do nothing;
end;
$$;

create or replace function public.compile_credit_complete_checkout(
  p_id uuid, p_link text, p_payment text, p_amount integer, p_mode text
)
returns text language plpgsql security definer set search_path = '' as $$
declare
  checkout compile_credits.checkouts%rowtype;
begin
  if p_payment is null or p_payment !~ '^pay_[a-zA-Z0-9]+$' then return 'mismatch'; end if;
  perform pg_advisory_xact_lock(hashtextextended('compile:razorpay:' || p_mode || ':' || p_payment, 0));
  select * into checkout from compile_credits.checkouts where id = p_id for update;
  if not found then return 'unknown'; end if;
  if checkout.link_id is null or checkout.link_id is distinct from p_link or checkout.amount is distinct from p_amount
     or checkout.mode is distinct from p_mode then return 'mismatch'; end if;
  if checkout.payment_id is not null and checkout.payment_id <> p_payment then return 'mismatch'; end if;

  perform 1 from compile_credits.wallets where user_id = checkout.user_id for update;
  if checkout.payment_id is null then
    update compile_credits.checkouts set payment_id = p_payment, paid_at = now() where id = p_id;
  end if;
  if compile_credits.payment_under_review(p_mode, p_payment) then return 'payment_review'; end if;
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
        select id, c.plan_code, c.tokens, amount, mode, paid_at, expires_at, created_at,
          compile_credits.payment_under_review(mode, payment_id) as payment_review,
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

-- Preserve the existing checkout, admission, and reservation rules. Each
-- wrapper holds the wallet lock through the guarded operation.
alter function public.compile_credit_start_checkout(uuid,text,text) set schema compile_credits;
alter function public.compile_credit_admit(uuid) set schema compile_credits;
alter function public.compile_credit_reserve(uuid,uuid,integer,integer) set schema compile_credits;

revoke all on function compile_credits.compile_credit_start_checkout(uuid,text,text),
  compile_credits.compile_credit_admit(uuid),
  compile_credits.compile_credit_reserve(uuid,uuid,integer,integer),
  compile_credits.payment_under_review(text,text),
  compile_credits.account_under_review(uuid)
  from public, anon, authenticated, service_role;

create function public.compile_credit_start_checkout(p_user uuid, p_code text, p_mode text)
returns jsonb language plpgsql security definer set search_path = '' as $$
begin
  perform 1 from compile_credits.wallets where user_id = p_user for update;
  if compile_credits.account_under_review(p_user) then
    return jsonb_build_object('status', 'payment_review');
  end if;
  return compile_credits.compile_credit_start_checkout(p_user, p_code, p_mode);
end;
$$;

create function public.compile_credit_admit(p_user uuid)
returns integer language plpgsql security definer set search_path = '' as $$
begin
  perform 1 from compile_credits.wallets where user_id = p_user for update;
  if compile_credits.account_under_review(p_user) then return -2; end if;
  return compile_credits.compile_credit_admit(p_user);
end;
$$;

create function public.compile_credit_reserve(p_user uuid, p_request uuid, p_input integer, p_output integer)
returns integer language plpgsql security definer set search_path = '' as $$
begin
  perform 1 from compile_credits.wallets where user_id = p_user for update;
  if compile_credits.account_under_review(p_user) then return -2; end if;
  return compile_credits.compile_credit_reserve(p_user, p_request, p_input, p_output);
end;
$$;

revoke all on function public.compile_credit_record_payment_review(text,text,text,integer),
  public.compile_credit_start_checkout(uuid,text,text),
  public.compile_credit_admit(uuid),
  public.compile_credit_reserve(uuid,uuid,integer,integer)
  from public, anon, authenticated;
grant execute on function public.compile_credit_record_payment_review(text,text,text,integer),
  public.compile_credit_start_checkout(uuid,text,text),
  public.compile_credit_admit(uuid),
  public.compile_credit_reserve(uuid,uuid,integer,integer)
  to service_role;

commit;
