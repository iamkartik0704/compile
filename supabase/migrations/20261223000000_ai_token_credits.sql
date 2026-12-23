-- Store purchased allowances and metered requests outside the client-facing API.
begin;

create schema compile_credits;
revoke all on schema compile_credits from public, anon, authenticated;

create table compile_credits.plans (
  code text primary key,
  tokens integer not null check (tokens > 0),
  active boolean not null default true
);

create table compile_credits.wallets (
  user_id uuid primary key references auth.users(id) on delete cascade,
  available bigint not null default 0 check (available >= 0)
);

create table compile_credits.grants (
  reference text primary key,
  user_id uuid not null references compile_credits.wallets(user_id) on delete cascade,
  plan_code text not null references compile_credits.plans(code),
  tokens integer not null check (tokens > 0),
  granted_at timestamptz not null default now()
);

create table compile_credits.requests (
  id uuid primary key,
  user_id uuid not null references compile_credits.wallets(user_id) on delete cascade,
  reserved integer not null check (reserved > 0),
  used integer check (used >= 0 and used <= reserved),
  created_at timestamptz not null default now()
);

create index on compile_credits.requests (user_id, created_at);

alter table compile_credits.plans enable row level security;
alter table compile_credits.wallets enable row level security;
alter table compile_credits.grants enable row level security;
alter table compile_credits.requests enable row level security;

-- Fulfillment callers must supply a unique verified payment or invoice reference.
create function public.compile_credit_grant(p_user uuid, p_plan text, p_reference text)
returns bigint language plpgsql security definer set search_path = '' as $$
declare
  allowance integer;
  existing compile_credits.grants%rowtype;
  balance bigint;
begin
  if p_reference is null or char_length(p_reference) not between 1 and 160 or p_reference <> btrim(p_reference) then
    raise exception 'Invalid credit grant reference';
  end if;

  insert into compile_credits.wallets(user_id) values(p_user) on conflict do nothing;
  select available into balance from compile_credits.wallets where user_id = p_user for update;

  select * into existing from compile_credits.grants where reference = p_reference;
  if not found then
    select tokens into allowance from compile_credits.plans where code = p_plan and active;
    if not found then raise exception 'Unknown or inactive credit plan'; end if;
    insert into compile_credits.grants(reference, user_id, plan_code, tokens)
      values(p_reference, p_user, p_plan, allowance)
      on conflict (reference) do nothing returning * into existing;
    if found then
      update compile_credits.wallets set available = available + allowance
        where user_id = p_user returning available into balance;
      return balance;
    end if;
    -- A concurrent fulfillment for another account can claim this reference.
    select * into strict existing from compile_credits.grants where reference = p_reference;
  end if;
  if existing.user_id is distinct from p_user or existing.plan_code is distinct from p_plan then
    raise exception 'Credit grant reference already assigned';
  end if;
  return balance;
end;
$$;

create function compile_credits.refresh_wallet(p_user uuid)
returns bigint language plpgsql set search_path = '' as $$
declare
  balance bigint;
  restored bigint;
begin
  select available into balance from compile_credits.wallets where user_id = p_user for update;
  if not found then return 0; end if;

  -- Network/runtime failures may leave a hold. After the provider timeout has
  -- passed, restore it on the next attempt instead of charging estimated usage.
  with expired as (
    update compile_credits.requests set used = 0
      where user_id = p_user and used is null and created_at < now() - interval '10 minutes'
      returning reserved
  )
  select coalesce(sum(reserved), 0) into restored from expired;
  if restored > 0 then
    update compile_credits.wallets set available = available + restored
      where user_id = p_user returning available into balance;
  end if;
  return balance;
end;
$$;

create function public.compile_credit_balance(p_user uuid)
returns bigint language sql security definer set search_path = '' as $$
  select compile_credits.refresh_wallet(p_user);
$$;

-- The wallet lock stays held until the reservation transaction commits.
create function public.compile_credit_reserve(p_user uuid, p_request uuid, p_input integer, p_output integer)
returns integer language plpgsql security definer set search_path = '' as $$
declare
  balance bigint;
  output_limit integer;
begin
  if p_input is null or p_input not between 1 and 1000000
    or p_output is null or p_output not between 16 and 4096 then
    raise exception 'Invalid token budget';
  end if;

  balance := compile_credits.refresh_wallet(p_user);
  if exists(select 1 from compile_credits.requests where user_id = p_user and used is null)
    or (select count(*) from compile_credits.requests
        where user_id = p_user and created_at > now() - interval '1 minute') >= 30 then
    return -1;
  end if;

  output_limit := least(p_output, greatest(balance - p_input, 0));
  if output_limit < 16 then return 0; end if;

  insert into compile_credits.requests(id, user_id, reserved) values(p_request, p_user, p_input + output_limit);
  update compile_credits.wallets set available = available - p_input - output_limit where user_id = p_user;
  return output_limit;
end;
$$;

create function public.compile_credit_settle(p_user uuid, p_request uuid, p_used integer)
returns boolean language plpgsql security definer set search_path = '' as $$
declare
  request compile_credits.requests%rowtype;
begin
  perform 1 from compile_credits.wallets where user_id = p_user for update;
  select * into request from compile_credits.requests where id = p_request and user_id = p_user;
  if not found or p_used is null or p_used < 0 or p_used > request.reserved then return false; end if;
  if request.used is not null then return request.used = p_used; end if;
  update compile_credits.requests set used = p_used where id = p_request;
  update compile_credits.wallets set available = available + request.reserved - p_used where user_id = p_user;
  return true;
end;
$$;

revoke all on function public.compile_credit_grant(uuid,text,text),
  public.compile_credit_balance(uuid),
  public.compile_credit_reserve(uuid,uuid,integer,integer),
  public.compile_credit_settle(uuid,uuid,integer)
  from public, anon, authenticated;
revoke execute on function compile_credits.refresh_wallet(uuid) from public, anon, authenticated;
grant execute on function public.compile_credit_grant(uuid,text,text),
  public.compile_credit_balance(uuid),
  public.compile_credit_reserve(uuid,uuid,integer,integer),
  public.compile_credit_settle(uuid,uuid,integer)
  to service_role;

commit;
