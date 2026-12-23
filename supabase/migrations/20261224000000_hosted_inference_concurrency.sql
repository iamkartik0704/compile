begin;

create table compile_credits.inference_leases (
  request_id uuid primary key,
  user_id uuid not null unique,
  expires_at timestamptz not null
);

alter table compile_credits.inference_leases enable row level security;

-- All Edge Function instances share this guard. The transaction ends before any
-- network call to the model. Expiry recovers capacity after an interrupted worker.
create function public.compile_credit_acquire_inference(p_user uuid, p_request uuid, p_limit integer)
returns integer language plpgsql security definer set search_path = '' as $$
begin
  if p_user is null or p_request is null or p_limit is null or p_limit not between 1 and 16 then
    raise exception 'Invalid hosted inference lease';
  end if;

  perform pg_catalog.pg_advisory_xact_lock(1698909065, 1);
  delete from compile_credits.inference_leases where expires_at <= clock_timestamp();

  if exists(select 1 from compile_credits.inference_leases where user_id = p_user) then return -1; end if;
  if (select count(*) from compile_credits.inference_leases) >= p_limit then return 0; end if;

  insert into compile_credits.inference_leases(request_id, user_id, expires_at)
    values(p_request, p_user, clock_timestamp() + interval '3 minutes');
  return 1;
end;
$$;

create function public.compile_credit_release_inference(p_user uuid, p_request uuid)
returns boolean language sql security definer set search_path = '' as $$
  with released as (
    delete from compile_credits.inference_leases
      where request_id = p_request and user_id = p_user
      returning request_id
  )
  select exists(select 1 from released);
$$;

revoke all on function public.compile_credit_acquire_inference(uuid,uuid,integer),
  public.compile_credit_release_inference(uuid,uuid) from public, anon, authenticated;
grant execute on function public.compile_credit_acquire_inference(uuid,uuid,integer),
  public.compile_credit_release_inference(uuid,uuid) to service_role;

commit;
