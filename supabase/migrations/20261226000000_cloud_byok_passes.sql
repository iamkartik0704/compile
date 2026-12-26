begin;

create table compile_credits.cloud_passes (
  id uuid primary key default gen_random_uuid(),
  user_id uuid not null references compile_credits.wallets(user_id) on delete cascade,
  price integer not null check (price > 0),
  task_limit integer not null check (task_limit > 0),
  expires_at timestamptz not null
);
create index on compile_credits.cloud_passes (user_id, expires_at desc);

create table compile_credits.cloud_pass_orders (
  user_id uuid not null references compile_credits.wallets(user_id) on delete cascade,
  request_id uuid not null,
  pass_id uuid not null references compile_credits.cloud_passes(id) on delete cascade,
  primary key (user_id, request_id)
);

create table compile_credits.cloud_pass_starts (
  user_id uuid not null references compile_credits.wallets(user_id) on delete cascade,
  job_id uuid not null,
  pass_id uuid not null references compile_credits.cloud_passes(id) on delete cascade,
  primary key (user_id, job_id)
);
create index on compile_credits.cloud_pass_starts (pass_id);

alter table compile_credits.cloud_passes enable row level security;
alter table compile_credits.cloud_pass_orders enable row level security;
alter table compile_credits.cloud_pass_starts enable row level security;

create function public.compile_credit_cloud_pass(
  p_user uuid, p_action text, p_id uuid, p_price integer
)
returns jsonb language plpgsql security definer set search_path = '' as $$
declare
  offer_price constant integer := 20000;
  offer_hours constant integer := 24;
  offer_tasks constant integer := 4;
  balance bigint;
  pass compile_credits.cloud_passes%rowtype;
  remaining integer := 0;
  outcome text := 'ok';
begin
  if p_user is null or p_action is null or p_action not in ('status', 'buy', 'start')
    or (p_action <> 'status' and p_id is null) then
    raise exception 'Invalid cloud pass request';
  end if;

  -- refresh_wallet locks the same row used for purchases, refunds and model usage.
  balance := compile_credits.refresh_wallet(p_user);
  if compile_credits.account_under_review(p_user) then
    return jsonb_build_object('status', 'payment_review');
  end if;
  if p_action = 'buy' and p_price is distinct from offer_price then
    return jsonb_build_object('status', 'price_changed');
  end if;

  if p_action = 'buy' then
    select existing.* into pass
      from compile_credits.cloud_pass_orders as orders
      join compile_credits.cloud_passes as existing on existing.id = orders.pass_id
      where orders.user_id = p_user and orders.request_id = p_id;
    if found then
      if pass.expires_at <= now() then
        return jsonb_build_object('status', 'order_expired');
      end if;
      outcome := 'active';
    end if;
  elsif p_action = 'start' and exists (
    select 1 from compile_credits.cloud_pass_starts where user_id = p_user and job_id = p_id
  ) then
    return jsonb_build_object('status', 'already_started');
  end if;

  if pass.id is null then
    select * into pass from compile_credits.cloud_passes
      where user_id = p_user and expires_at > now()
      order by expires_at desc limit 1;
  end if;

  if p_action = 'buy' and outcome <> 'active' then
    if pass.id is null then
      if balance < offer_price then
        return jsonb_build_object('status', 'insufficient_credits');
      end if;
      insert into compile_credits.cloud_passes(user_id, price, task_limit, expires_at)
        values (p_user, offer_price, offer_tasks, now() + make_interval(hours => offer_hours))
        returning * into pass;
      update compile_credits.wallets set available = available - offer_price
        where user_id = p_user returning available into balance;
      outcome := 'purchased';
    else
      outcome := 'active';
    end if;
    -- Record even a no-charge purchase request against its original pass.
    insert into compile_credits.cloud_pass_orders(user_id, request_id, pass_id)
      values (p_user, p_id, pass.id);
  end if;

  if pass.id is not null then
    select pass.task_limit - count(*)::integer into remaining
      from compile_credits.cloud_pass_starts where pass_id = pass.id;
  end if;
  if p_action = 'start' then
    if pass.id is null or remaining < 1 then
      return jsonb_build_object('status', 'pass_required');
    end if;
    insert into compile_credits.cloud_pass_starts(user_id, job_id, pass_id)
      values (p_user, p_id, pass.id);
    return jsonb_build_object('status', 'started');
  end if;

  return jsonb_build_object(
    'status', outcome, 'price', offer_price, 'durationHours', offer_hours,
    'taskLimit', offer_tasks, 'remaining', remaining,
    'expiresAt', pass.expires_at, 'available', balance
  );
end;
$$;

revoke all on function public.compile_credit_cloud_pass(uuid,text,uuid,integer)
  from public, anon, authenticated;
grant execute on function public.compile_credit_cloud_pass(uuid,text,uuid,integer)
  to service_role;

commit;
