begin;

do $$
declare
  account_id constant uuid := '10000000-0000-4000-8000-000000000001';
  other_id constant uuid := '10000000-0000-4000-8000-000000000002';
  order_id constant uuid := '20000000-0000-4000-8000-000000000001';
  duplicate_order_id constant uuid := '20000000-0000-4000-8000-000000000002';
  job_id constant uuid := '30000000-0000-4000-8000-000000000001';
  offer jsonb;
  purchased jsonb;
  active jsonb;
begin
  if has_function_privilege('authenticated', 'public.compile_credit_cloud_pass(uuid,text,uuid,integer)', 'execute')
    or has_function_privilege('anon', 'public.compile_credit_cloud_pass(uuid,text,uuid,integer)', 'execute')
    or not has_function_privilege('service_role', 'public.compile_credit_cloud_pass(uuid,text,uuid,integer)', 'execute') then
    raise exception 'Pass RPC privileges differ from policy';
  end if;

  insert into auth.users(id) values (account_id), (other_id);
  insert into compile_credits.wallets(user_id, available) values (account_id, 50000), (other_id, 1000);
  offer := public.compile_credit_cloud_pass(account_id, 'status', null, null);
  if (offer->>'price')::integer <> 20000 or (offer->>'taskLimit')::integer <> 4 then
    raise exception 'Unexpected offer: %', offer;
  end if;
  if public.compile_credit_cloud_pass(account_id, 'buy', order_id, 1)->>'status' <> 'price_changed'
    or public.compile_credit_cloud_pass(other_id, 'buy', order_id, 20000)->>'status' <> 'insufficient_credits' then
    raise exception 'An invalid purchase passed';
  end if;

  purchased := public.compile_credit_cloud_pass(account_id, 'buy', order_id, 20000);
  active := public.compile_credit_cloud_pass(account_id, 'buy', duplicate_order_id, 20000);
  if (purchased->>'expiresAt')::timestamptz <> now() + interval '24 hours'
    or purchased->>'status' <> 'purchased'
    or (purchased->>'available')::integer <> 30000
    or active->>'status' <> 'active'
    or (active->>'available')::integer <> 30000
    or public.compile_credit_cloud_pass(account_id, 'buy', order_id, 20000)->>'status' <> 'active' then
    raise exception 'Day pass did not activate or debit exactly once: %, %', purchased, active;
  end if;

  if public.compile_credit_cloud_pass(other_id, 'start', job_id, null)->>'status' <> 'pass_required' then
    raise exception 'A different account used the pass';
  end if;
  if public.compile_credit_cloud_pass(account_id, 'start', job_id, null)->>'status' <> 'started'
    or public.compile_credit_cloud_pass(account_id, 'start', job_id, null)->>'status' <> 'already_started' then
    raise exception 'Task admission was not idempotent';
  end if;
  for task in 1..3 loop
    if public.compile_credit_cloud_pass(account_id, 'start', gen_random_uuid(), null)->>'status' <> 'started' then
      raise exception 'Pass rejected an included start';
    end if;
  end loop;
  if public.compile_credit_cloud_pass(account_id, 'start', gen_random_uuid(), null)->>'status' <> 'pass_required' then
    raise exception 'Pass exceeded four starts';
  end if;

  update compile_credits.cloud_passes set expires_at = now() where user_id = account_id;
  if public.compile_credit_cloud_pass(account_id, 'buy', duplicate_order_id, 20000)->>'status' <> 'order_expired'
    or public.compile_credit_cloud_pass(account_id, 'start', gen_random_uuid(), null)->>'status' <> 'pass_required'
    or public.compile_credit_balance(account_id) <> 30000 then
    raise exception 'An expired pass replay charged or admitted a task';
  end if;
end;
$$;

rollback;
