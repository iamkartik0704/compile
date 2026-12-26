#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."

db="$(docker run --rm --detach --network none \
  --env POSTGRES_HOST_AUTH_METHOD=trust \
  postgres:16-alpine@sha256:44c4ee9810eff91f7eab4d822642e01115b1a9eccce4bcbdde7604752d68eac6)"
trap 'docker stop "$db" >/dev/null 2>&1 || true' EXIT

for attempt in {1..30}; do
  if docker exec "$db" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
docker exec "$db" pg_isready -h 127.0.0.1 -U postgres

{
  cat <<'SQL'
create role anon nologin;
create role authenticated nologin;
create role service_role nologin bypassrls;
create schema auth;
create table auth.users (id uuid primary key);
SQL
  cat supabase/migrations/*.sql
  cat supabase/tests/cloud_byok_passes.sql
} | docker exec --interactive "$db" psql --no-psqlrc --quiet --set ON_ERROR_STOP=1 --username postgres

echo 'Cloud day pass ledger checks passed.'
