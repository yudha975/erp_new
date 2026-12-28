#!/bin/bash
# Starts the container in one of two ways:
#
#   DATABASE_URL is set   the app alone, with a database that runs elsewhere (Compose)
#   DATABASE_URL is empty everything in one container: PostgreSQL, secrets, migrations and
#                         the first account are taken care of here. All data is in /data.
set -euo pipefail

if [ $# -gt 0 ]; then
	exec "$@" # for example: docker compose run --rm app /app/axerp-migrate
fi
if [ -n "${DATABASE_URL:-}" ]; then
	exec /app/axerp
fi

DATA=/data
PGDATA=$DATA/postgres
SECRETS=$DATA/secrets.env
export PATH="/usr/lib/postgresql/16/bin:$PATH"

say() { echo "axerp: $*"; }
fail() {
	echo "axerp: $*" >&2
	exit 1
}

# Without a volume, the whole company would be gone after the next update.
if ! mountpoint -q "$DATA" && [ "${ALLOW_DATA_LOSS:-}" != yes ]; then
	fail "nothing keeps $DATA. Mount a volume there (in Klotok, enter it as Folder to keep), or set DATABASE_URL to use another database."
fi
[ -w "$DATA" ] || fail "$DATA is not writable for user $(id -u). Run: chown -R $(id -u) on the folder behind it."
umask 077

# ---- secrets, made once and kept with the data ------------------------------------------
if [ ! -f "$SECRETS" ]; then
	[ ! -d "$PGDATA" ] || fail "$SECRETS is missing, but there is a database. Put it back from a copy of the volume."
	random() { head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
	{
		echo "KEPT_ADMIN_PW=$(random)"
		echo "KEPT_OWNER_PW=$(random)"
		echo "KEPT_APP_PW=$(random)"
		echo "KEPT_SESSION_SECRET=$(random)"
		echo "KEPT_CSRF_SECRET=$(random)"
	} >"$SECRETS.new"
	mv "$SECRETS.new" "$SECRETS"
fi
. "$SECRETS"
export SESSION_SECRET="${SESSION_SECRET:-$KEPT_SESSION_SECRET}"
export CSRF_SECRET="${CSRF_SECRET:-$KEPT_CSRF_SECRET}"

# ---- database ---------------------------------------------------------------------------
if [ ! -d "$PGDATA" ]; then
	say "creating the database"
	rm -rf "$PGDATA.new" # an earlier start may have been interrupted
	initdb -D "$PGDATA.new" -U postgres --pwfile=<(echo "$KEPT_ADMIN_PW") \
		--auth=scram-sha-256 --encoding=UTF8 --locale=C.UTF-8 >/dev/null
	mv "$PGDATA.new" "$PGDATA"
fi
[ "$(cat "$PGDATA/PG_VERSION")" = 16 ] || fail "the database in $PGDATA was made by PostgreSQL $(cat "$PGDATA/PG_VERSION"), and this image has 16."

rm -f "$PGDATA/postmaster.pid" # nothing else can be running in a new container
# Only this container can connect. The app itself never gets more than the role erp_app.
postgres -D "$PGDATA" -c listen_addresses=127.0.0.1 -c unix_socket_directories= \
	-c shared_buffers=64MB -c max_connections=40 -c log_min_messages=warning &
PG=$!
APP=
KEEPER=

finish() {
	trap - EXIT TERM INT
	[ -z "$KEEPER" ] || kill "$KEEPER" 2>/dev/null || true
	if [ -n "$APP" ] && kill -TERM "$APP" 2>/dev/null; then
		for _ in $(seq 50); do kill -0 "$APP" 2>/dev/null && sleep 0.1 || break; done
	fi
	kill -INT "$PG" 2>/dev/null || true # ends connections, then writes everything
	wait "$PG" 2>/dev/null || true
	exit "${1:-1}"
}
trap 'finish $?' EXIT
trap 'finish 0' TERM INT

for _ in $(seq 300); do
	pg_isready -q -h 127.0.0.1 && break
	kill -0 "$PG" 2>/dev/null || fail "PostgreSQL did not start. Its messages are above."
	sleep 0.2
done
pg_isready -q -h 127.0.0.1 || fail "PostgreSQL was not ready within a minute."

# Harmless to repeat, so an interrupted first start repairs itself.
admin() { PGPASSWORD=$KEPT_ADMIN_PW psql -qX -h 127.0.0.1 -U postgres -v ON_ERROR_STOP=1 "$@"; }
admin -d postgres -v owner_pw="$KEPT_OWNER_PW" -v app_pw="$KEPT_APP_PW" <<'SQL'
SELECT 'CREATE ROLE erp_owner LOGIN' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'erp_owner')\gexec
SELECT 'CREATE ROLE erp_app LOGIN' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'erp_app')\gexec
ALTER ROLE erp_owner PASSWORD :'owner_pw';
ALTER ROLE erp_app PASSWORD :'app_pw';
SELECT 'CREATE DATABASE axerp OWNER erp_owner' WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'axerp')\gexec
SQL
admin -d axerp <<'SQL'
SET client_min_messages = warning;
ALTER SCHEMA public OWNER TO erp_owner;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
GRANT USAGE ON SCHEMA public TO erp_app;
ALTER DEFAULT PRIVILEGES FOR ROLE erp_owner IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO erp_app;
ALTER DEFAULT PRIVILEGES FOR ROLE erp_owner IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO erp_app;
SQL

export DATABASE_URL="postgres://erp_app:$KEPT_APP_PW@127.0.0.1:5432/axerp?sslmode=disable"
export MIGRATE_DATABASE_URL="postgres://erp_owner:$KEPT_OWNER_PW@127.0.0.1:5432/axerp?sslmode=disable"
export STORAGE_ROOT=$DATA/uploads
export BACKUP_DIR=$DATA/backups
export RETAIN_DAYS="${BACKUP_RETAIN_DAYS:-7}"
mkdir -p "$STORAGE_ROOT" "$BACKUP_DIR"

# ---- schema and first data, once for every new version of the app -----------------------
VERSION=$(sha256sum /app/axerp-migrate /app/axerp-seed | sha256sum | cut -c1-64)
if [ "$(cat "$DATA/version" 2>/dev/null || true)" != "$VERSION" ]; then
	if [ -f "$DATA/version" ]; then
		say "new version, making a backup before the database changes"
		/app/scripts/backup.sh || fail "the backup did not work, so nothing was changed."
	fi
	/app/axerp-migrate
	/app/axerp-seed -init
	echo "$VERSION" >"$DATA/version"
fi

# ---- the app, and a backup every day ----------------------------------------------------
/app/axerp &
APP=$!
(
	trap - EXIT TERM INT
	while sleep 3600; do
		[ -n "$(find "$BACKUP_DIR" -name 'axerp-*.dump' -mmin -1410 -print -quit)" ] || /app/scripts/backup.sh || true
	done
) &
KEEPER=$!

# If either one ends, stop both, and let the container be started again.
code=0
wait -n "$APP" "$PG" || code=$?
say "the app or its database ended (code $code)"
[ "$code" -ne 0 ] || code=1
finish "$code"
