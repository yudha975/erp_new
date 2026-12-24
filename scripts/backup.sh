#!/usr/bin/env bash
# Nightly database backup. Run from cron/systemd-timer on the server:
#   15 2 * * *  cd /srv/axerp && ./scripts/backup.sh >> /var/log/axerp-backup.log 2>&1
#
# Uses the OWNER role: erp_app cannot read every row it would need to dump. Set the DSN
# in the environment or in .env (DB_URL), and PGPASSWORD for a non-peer connection.
set -euo pipefail

cd "$(dirname "$0")/.."
[ -f .env ] && set -a && . ./.env && set +a

DSN="${DB_URL:-${MIGRATE_DATABASE_URL:-}}"
if [ -z "$DSN" ]; then
  echo "backup: set DB_URL or MIGRATE_DATABASE_URL" >&2
  exit 1
fi

# ---- alerting ---------------------------------------------------------------------------
# The result is announced through the app's WhatsApp pipeline (client decision, 3 Oct 2026),
# so it lands in the delivery log the operator already watches. The token is the same one
# the endpoint checks; with no token the alert is simply skipped.
APP_URL="${APP_URL:-http://127.0.0.1:8080}"
ALERT_TOKEN="${BACKUP_ALERT_TOKEN:-}"

alert() { # status message [file] [size] [rows]
  [ -n "$ALERT_TOKEN" ] || { echo "backup: (no BACKUP_ALERT_TOKEN — alert skipped)"; return 0; }
  if ! curl -fsS -m 20 -X POST "$APP_URL/internal/backup-alert" \
      -H "Authorization: Bearer $ALERT_TOKEN" \
      --data-urlencode "status=$1" --data-urlencode "message=$2" \
      --data-urlencode "file=${3:-}" --data-urlencode "size=${4:-}" \
      --data-urlencode "rows=${5:-}" > /dev/null; then
    echo "backup: WARNING — the result could not be announced (is the app reachable at $APP_URL?)" >&2
  fi
}

# Any unexpected exit reports failure: a backup that dies silently is the failure mode this
# whole script exists to prevent.
trap 'rc=$?; [ "$rc" -ne 0 ] && alert "GAGAL" "Backup gagal (kode $rc). Periksa log server."' EXIT

BACKUP_DIR="${BACKUP_DIR:-backups}"
RETAIN_DAYS="${RETAIN_DAYS:-14}"
STAMP="$(date +%Y%m%d-%H%M)"
FILE="$BACKUP_DIR/axerp-$STAMP.dump"
mkdir -p "$BACKUP_DIR"

echo "backup: dumping to $FILE"
pg_dump --format=custom --compress=9 --file="$FILE" "$DSN"

# A dump that cannot be listed cannot be restored; fail now rather than at 3am.
pg_restore --list "$FILE" > /dev/null

# Record what the source held, so the restore drill can compare like with like.
psql "$DSN" -tA -F' ' -c "
  SELECT 'tenants', count(*) FROM tenants
  UNION ALL SELECT 'customers', count(*) FROM customers
  UNION ALL SELECT 'sales_orders', count(*) FROM sales_orders
  UNION ALL SELECT 'work_orders', count(*) FROM work_orders
  UNION ALL SELECT 'cash_transactions', count(*) FROM cash_transactions
  UNION ALL SELECT 'payroll_items', count(*) FROM payroll_items
  UNION ALL SELECT 'audit_logs', count(*) FROM audit_logs" > "$FILE.counts"

# Uploaded files live on disk, outside the database.
if [ -d "${STORAGE_ROOT:-storage/uploads}" ]; then
  tar -czf "$FILE.uploads.tgz" -C "$(dirname "${STORAGE_ROOT:-storage/uploads}")" "$(basename "${STORAGE_ROOT:-storage/uploads}")"
  echo "backup: uploads archived"
fi

# ---- offsite copy (Cloudflare R2 through rclone) ----------------------------------------
# R2_REMOTE is an rclone remote, e.g. "r2:axerp-backups". Configure it once with
# `rclone config` (provider Cloudflare) and test with `rclone lsd r2:`.
OFFSITE="hanya tersimpan di server ini"
if [ -n "${R2_REMOTE:-}" ]; then
  if ! command -v rclone > /dev/null; then
    echo "backup: rclone is not installed — the offsite copy was NOT made" >&2
    OFFSITE="LOKAL SAJA — rclone tidak terpasang, salinan offsite TIDAK dibuat"
  else
    copy_ok=1
    for artifact in "$FILE" "$FILE.counts" "$FILE.uploads.tgz"; do
      [ -e "$artifact" ] || continue
      rclone copy "$artifact" "$R2_REMOTE" --s3-no-check-bucket || copy_ok=0
    done
    if [ "$copy_ok" -ne 1 ]; then
      OFFSITE="GAGAL diunggah ke R2"
      echo "backup: offsite upload failed" >&2
      alert "GAGAL" "Backup terbentuk tetapi GAGAL diunggah ke R2. Salinan offsite tidak ada — periksa kredensial rclone." \
        "$(basename "$FILE")" "$(du -h "$FILE" | cut -f1)"
      exit 1
    fi
    # Verify what actually landed, not that the command exited 0.
    local_size=$(wc -c < "$FILE" | tr -d ' ')
    remote_size=$(rclone size --json "$R2_REMOTE/$(basename "$FILE")" 2>/dev/null | sed -n 's/.*"bytes":\([0-9]*\).*/\1/p')
    if [ "$local_size" = "$remote_size" ]; then
      OFFSITE="tersalin ke R2 ($(basename "$FILE"), terverifikasi ukurannya)"
      echo "backup: offsite verified — $local_size bytes on R2"
    else
      OFFSITE="diunggah tetapi ukuran TIDAK cocok"
      echo "backup: offsite size mismatch (local $local_size, remote ${remote_size:-unknown})" >&2
      alert "GAGAL" "Berkas di R2 ukurannya tidak sama dengan yang lokal (${local_size} vs ${remote_size:-tidak diketahui}). Jangan anggap backup ini aman." \
        "$(basename "$FILE")" "$(du -h "$FILE" | cut -f1)"
      exit 1
    fi
  fi
fi

# Retention, after the offsite copy exists.
find "$BACKUP_DIR" -name 'axerp-*.dump*' -mtime "+$RETAIN_DAYS" -print -delete

SIZE="$(du -h "$FILE" | cut -f1)"
KEPT="$(ls -1 "$BACKUP_DIR"/axerp-*.dump 2>/dev/null | wc -l | tr -d ' ')"
echo "backup: done — $FILE ($SIZE), kept $KEPT dumps"

ROWS="$(wc -l < "$FILE.counts" 2>/dev/null | tr -d ' ')"
alert "BERHASIL" "$OFFSITE. Disimpan lokal, retensi ${RETAIN_DAYS} hari, total $KEPT backup." \
  "$(basename "$FILE")" "$SIZE" "$ROWS tabel"
