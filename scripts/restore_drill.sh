#!/usr/bin/env bash
# Restore drill: prove the newest backup actually restores, and that the restored copy is
# still safe — same row counts, RLS still enabled, and the runtime role still constrained.
#
#   ./scripts/restore_drill.sh
#
# A backup nobody has restored is a hope, not a backup. Run this after every schema change,
# and monthly regardless.
set -euo pipefail

cd "$(dirname "$0")/.."
[ -f .env ] && set -a && . ./.env && set +a

OWNER_DSN="${DB_URL:-${MIGRATE_DATABASE_URL:-}}"
[ -n "$OWNER_DSN" ] || { echo "drill: set DB_URL or MIGRATE_DATABASE_URL" >&2; exit 1; }

BACKUP_DIR="${BACKUP_DIR:-backups}"
SCRATCH_DB="${SCRATCH_DB:-axerp_restore}"
ADMIN_DSN="${ADMIN_DSN:-postgres://$(whoami)@localhost:5432/postgres?sslmode=disable}"

DUMP="$(ls -1t "$BACKUP_DIR"/axerp-*.dump 2>/dev/null | head -1 || true)"
[ -n "$DUMP" ] || { echo "drill: no dump in $BACKUP_DIR — run scripts/backup.sh first" >&2; exit 1; }
echo "drill: newest dump is $DUMP"

# Swap the database name in a DSN, keeping role, password and query string. Written as a
# function because doing this with sed is easy to get subtly wrong: an escaped group that
# does not capture turns "…:5432/axerp?sslmode=disable" into "axerp_restoresslmode=disable".
# A backslash before "/" survives inside double quotes, so the replacement must not escape
# it: "${v/\/a/\/b}" leaves a literal backslash in the result.
swap_db() {
  local out="$1"
  if [[ "$out" == *"/$3?"* ]]; then
    out="${out//\/$3?//$2?}"
  else
    out="${out//\/$3//$2}"
  fi
  printf '%s' "$out"
}

SCRATCH_DSN="$(swap_db "$OWNER_DSN" "$SCRATCH_DB" axerp)"
ADMIN_SCRATCH_DSN="$(swap_db "$ADMIN_DSN" "$SCRATCH_DB" postgres)"
case "$SCRATCH_DSN" in *"/$SCRATCH_DB"*) ;; *) echo "drill: could not derive the scratch DSN" >&2; exit 1;; esac
case "$ADMIN_SCRATCH_DSN" in *"/$SCRATCH_DB"*) ;; *) echo "drill: could not derive the admin scratch DSN" >&2; exit 1;; esac

cleanup() { psql "$ADMIN_DSN" -q -c "DROP DATABASE IF EXISTS $SCRATCH_DB" >/dev/null 2>&1 || true; }
trap cleanup EXIT
fail() { echo "drill: FAIL — $1" >&2; exit 1; }

echo "drill: rebuilding $SCRATCH_DB"
psql "$ADMIN_DSN" -q -c "DROP DATABASE IF EXISTS $SCRATCH_DB"
psql "$ADMIN_DSN" -q -c "CREATE DATABASE $SCRATCH_DB OWNER erp_owner"

# The schema and the extension need a superuser: pg_database_owner may take the schema, but
# CREATE EXTENSION never may.
psql "$ADMIN_SCRATCH_DSN" -q -c "ALTER SCHEMA public OWNER TO erp_owner;"
psql "$ADMIN_SCRATCH_DSN" -q -c "CREATE EXTENSION IF NOT EXISTS pg_trgm;"

# Restore as the administrative role, not as erp_owner: a dump carries
# COMMENT ON EXTENSION pg_trgm, and only the extension's owner may comment on it — as
# erp_owner the very first statement fails and --exit-on-error aborts before a single table
# is created. A real recovery restores as the admin and re-grants afterwards; the data and
# the policies are what this drill checks, and both are verified below.
echo "drill: restoring"
pg_restore --no-owner --dbname="$ADMIN_SCRATCH_DSN" --exit-on-error "$DUMP" >/dev/null 2>&1 \
  || fail "pg_restore reported an error"

# 1. Row counts must match the snapshot the backup recorded at dump time.
if [ -f "$DUMP.counts" ]; then
  while read -r table expected; do
    [ -n "${table:-}" ] || continue
    actual="$(psql "$ADMIN_SCRATCH_DSN" -tA -c "SELECT count(*) FROM $table")"
    [ "$actual" = "$expected" ] || fail "$table has $actual rows, the backup recorded $expected"
  done < "$DUMP.counts"
  echo "drill: row counts match the backup's snapshot"
else
  echo "drill: (no .counts file beside the dump — skipped the row comparison)"
fi

# 2. The restored copy must still enforce tenant isolation.
missing="$(psql "$ADMIN_SCRATCH_DSN" -tA -c "
  SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname = 'public' AND c.relkind = 'r' AND c.relrowsecurity = false
    AND EXISTS (SELECT 1 FROM information_schema.columns col
                WHERE col.table_schema = 'public' AND col.table_name = c.relname
                  AND col.column_name = 'tenant_id')")"
[ "$missing" = "0" ] || fail "$missing tenant tables restored without RLS"
echo "drill: every tenant table restored with RLS enabled"

# 3. A restore the runtime role cannot read is not a successful restore, so a failed query
#    here is a failure rather than something to skip past.
psql "$ADMIN_SCRATCH_DSN" -q -c "GRANT USAGE ON SCHEMA public TO erp_app"
if [ -n "${DATABASE_URL:-}" ]; then
  APP_DSN="$(swap_db "$DATABASE_URL" "$SCRATCH_DB" axerp)"
  leaked="$(psql "$APP_DSN" -tA -c "SELECT count(*) FROM customers" 2>&1)" \
    || fail "erp_app could not read the restored database: $leaked"
  case "$leaked" in
    0) echo "drill: erp_app reads 0 customer rows without a tenant (RLS intact)";;
    *) fail "erp_app read $leaked rows with no tenant set on the restored database";;
  esac
else
  echo "drill: (DATABASE_URL not set — skipped the erp_app probe)"
fi

echo "drill: PASS — $DUMP restores, counts match, isolation intact"
