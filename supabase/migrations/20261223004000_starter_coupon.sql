begin;

-- Use a fixed campaign reference so rotating the public code does not reset
-- eligibility. The wallet lock serializes redemptions with purchases and usage.
create function public.compile_credit_redeem_starter(p_user uuid)
returns jsonb language plpgsql security definer set search_path = '' as $$
declare
  grant_reference text := 'coupon:starter-lifetime:' || p_user::text;
begin
  insert into compile_credits.wallets(user_id) values (p_user) on conflict do nothing;
  perform 1 from compile_credits.wallets where user_id = p_user for update;
  if compile_credits.account_under_review(p_user) then
    return jsonb_build_object('status', 'payment_review');
  end if;
  if exists (select from compile_credits.grants where reference = grant_reference) then
    return jsonb_build_object('status', 'already_redeemed');
  end if;
  if not exists (select from compile_credits.plans where code = 'starter' and active) then
    return jsonb_build_object('status', 'unavailable');
  end if;

  perform public.compile_credit_grant(p_user, 'starter', grant_reference);
  return jsonb_build_object(
    'status', 'redeemed',
    'tokens', (select tokens from compile_credits.grants where reference = grant_reference)
  );
end;
$$;

revoke all on function public.compile_credit_redeem_starter(uuid) from public, anon, authenticated;
grant execute on function public.compile_credit_redeem_starter(uuid) to service_role;

commit;
