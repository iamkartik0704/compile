begin;

alter table compile_credits.wallets
  add column count_window timestamptz,
  add column count_attempts integer not null default 0 check (count_attempts between 0 and 30);

-- Count attempts before calling the provider, including prompts that cannot
-- later be counted or afforded. The wallet lock serializes admission.
create function public.compile_credit_admit(p_user uuid)
returns integer language plpgsql security definer set search_path = '' as $$
begin
  if compile_credits.refresh_wallet(p_user) < 17 then return 0; end if;
  if exists(select 1 from compile_credits.requests where user_id = p_user and used is null) then return -1; end if;

  update compile_credits.wallets
    set count_window = case when count_window is null or count_window <= now() - interval '1 minute'
         then now() else count_window end,
        count_attempts = case when count_window is null or count_window <= now() - interval '1 minute'
         then 1 else count_attempts + 1 end
    where user_id = p_user and (count_window is null or count_window <= now() - interval '1 minute' or count_attempts < 30);
  if not found then return -1; end if;
  return 1;
end;
$$;

revoke all on function public.compile_credit_admit(uuid) from public, anon, authenticated;
grant execute on function public.compile_credit_admit(uuid) to service_role;

commit;
