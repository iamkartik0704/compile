begin;

-- Keep the existing wallet lock and payment-review gate. A replay of an
-- already-used request ID must return a denial before another reservation.
create or replace function public.compile_credit_reserve(p_user uuid, p_request uuid, p_input integer, p_output integer)
returns integer language plpgsql security definer set search_path = '' as $$
begin
  perform 1 from compile_credits.wallets where user_id = p_user for update;
  if compile_credits.account_under_review(p_user) then return -2; end if;
  if exists(select 1 from compile_credits.requests where id = p_request and user_id = p_user) then return -1; end if;
  return compile_credits.compile_credit_reserve(p_user, p_request, p_input, p_output);
end;
$$;

commit;
