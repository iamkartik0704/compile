begin;

create table compile_credits.packs (
  code text primary key references compile_credits.plans(code),
  label text not null,
  paise integer not null check (paise > 0)
);

insert into compile_credits.plans(code, tokens) values
  ('starter', 100000),
  ('plus', 300000);

insert into compile_credits.packs(code, label, paise) values
  ('starter', 'Starter', 14900),
  ('plus', 'Plus', 39900);

create table compile_credits.checkouts (
  id uuid primary key default gen_random_uuid(),
  user_id uuid not null references compile_credits.wallets(user_id) on delete cascade,
  plan_code text not null references compile_credits.packs(code),
  amount integer not null check (amount > 0),
  tokens integer not null check (tokens > 0),
  mode text not null check (mode in ('test','live')),
  link_id text unique,
  link_url text,
  payment_id text unique,
  paid_at timestamptz,
  created_at timestamptz not null default now(),
  expires_at timestamptz not null,
  check ((link_id is null) = (link_url is null)),
  check ((payment_id is null) = (paid_at is null))
);

create index checkouts_user_recent on compile_credits.checkouts(user_id, mode, created_at desc);
alter table compile_credits.packs enable row level security;
alter table compile_credits.checkouts enable row level security;

create function public.compile_credit_shop(p_user uuid, p_mode text)
returns jsonb language sql security definer set search_path = '' as $$
  select jsonb_build_object(
    'packs', coalesce((
      select jsonb_agg(jsonb_build_object('code', k.code, 'label', k.label, 'paise', k.paise, 'tokens', p.tokens) order by k.paise)
      from compile_credits.packs k join compile_credits.plans p using (code)
      where p.active
    ), '[]'::jsonb),
    'orders', coalesce((
      select jsonb_agg(to_jsonb(recent) order by recent.created_at desc)
      from (
        select id, plan_code, tokens, amount, mode, paid_at, expires_at, created_at,
          case when paid_at is null and expires_at > now() then link_url end as link_url
        from compile_credits.checkouts
        where user_id = p_user and mode = p_mode
        order by created_at desc limit 5
      ) recent
    ), '[]'::jsonb)
  );
$$;

-- Serialize link creation per account and cap new links, including abandoned setup attempts.
create function public.compile_credit_start_checkout(p_user uuid, p_code text, p_mode text)
returns jsonb language plpgsql security definer set search_path = '' as $$
declare
  pack record;
  checkout compile_credits.checkouts%rowtype;
begin
  select k.paise, p.tokens into pack
    from compile_credits.packs k join compile_credits.plans p using (code)
    where k.code = p_code and p.active;
  if not found then return jsonb_build_object('status','unknown_pack'); end if;

  insert into compile_credits.wallets(user_id) values(p_user) on conflict do nothing;
  perform 1 from compile_credits.wallets where user_id = p_user for update;

  select * into checkout from compile_credits.checkouts
    where user_id = p_user and mode = p_mode and plan_code = p_code
      and paid_at is null and expires_at > now() + interval '1 minute'
      and (link_id is not null or created_at > now() - interval '1 minute')
    order by created_at desc limit 1;
  if found then
    if checkout.link_id is null then return jsonb_build_object('status','pending'); end if;
    return jsonb_build_object('status','existing','url',checkout.link_url);
  end if;

  if (select count(*) from compile_credits.checkouts
      where user_id = p_user and created_at > now() - interval '1 hour') >= 6 then
    return jsonb_build_object('status','rate_limited');
  end if;
  insert into compile_credits.checkouts(user_id,plan_code,amount,tokens,mode,expires_at)
    values(p_user,p_code,pack.paise,pack.tokens,p_mode,now() + interval '30 minutes')
    returning * into checkout;
  return jsonb_build_object('status','create','id',checkout.id,'amount',checkout.amount,
    'tokens',checkout.tokens,'expires',floor(extract(epoch from checkout.expires_at)));
end;
$$;

create function public.compile_credit_bind_checkout(p_user uuid, p_id uuid, p_link text, p_url text)
returns boolean language plpgsql security definer set search_path = '' as $$
begin
  update compile_credits.checkouts set link_id = p_link, link_url = p_url
    where id = p_id and user_id = p_user and link_id is null
      and p_link ~ '^plink_[a-zA-Z0-9]+$' and p_url ~ '^https://rzp\.io/';
  return found;
end;
$$;

-- Called only after the server verifies Razorpay's signed event and fetches the paid link.
-- The recipient, amount and allowance come from the order created before checkout.
create function public.compile_credit_complete_checkout(
  p_id uuid, p_link text, p_payment text, p_amount integer, p_mode text
)
returns text language plpgsql security definer set search_path = '' as $$
declare
  checkout compile_credits.checkouts%rowtype;
begin
  select * into checkout from compile_credits.checkouts where id = p_id for update;
  if not found then return 'unknown'; end if;
  if checkout.link_id is null or checkout.link_id is distinct from p_link or checkout.amount is distinct from p_amount
     or checkout.mode is distinct from p_mode
     or p_payment is null or p_payment !~ '^pay_[a-zA-Z0-9]+$' then return 'mismatch'; end if;
  if checkout.payment_id is not null then
    if checkout.payment_id <> p_payment then return 'mismatch'; end if;
    return 'duplicate';
  end if;

  update compile_credits.checkouts set payment_id = p_payment, paid_at = now() where id = p_id;
  if checkout.mode = 'test' then return 'test_paid'; end if;

  update compile_credits.wallets set available = available + checkout.tokens where user_id = checkout.user_id;
  insert into compile_credits.grants(reference, user_id, plan_code, tokens)
    values ('razorpay:' || p_payment, checkout.user_id, checkout.plan_code, checkout.tokens);
  return 'credited';
end;
$$;

revoke all on function public.compile_credit_shop(uuid,text),
  public.compile_credit_start_checkout(uuid,text,text),
  public.compile_credit_bind_checkout(uuid,uuid,text,text),
  public.compile_credit_complete_checkout(uuid,text,text,integer,text)
  from public, anon, authenticated;
grant execute on function public.compile_credit_shop(uuid,text),
  public.compile_credit_start_checkout(uuid,text,text),
  public.compile_credit_bind_checkout(uuid,uuid,text,text),
  public.compile_credit_complete_checkout(uuid,text,text,integer,text)
  to service_role;

commit;
