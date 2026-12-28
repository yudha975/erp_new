# AXERP — operations runbook

**Who this is for.** A junior DevOps engineer should be able to follow §1–§7 top to bottom without
guessing. §8 is the incident playbook for when something is on fire. A senior can go straight to §6, §8
and §10. For the system's shape and the security model, read `ARCHITECTURE.md` first — it is the context
that makes the rest obvious.

**Conventions.** Commands are run from the project directory (`/opt/axerp` in production). Anything in
`<angle brackets>` is yours to fill in. "Expected" is what you should actually see — if you see something
else, stop and read the trap that matches in §11.

---

## 0. Quick reference

| Task | Command |
| :-- | :-- |
| Health | `curl -fsS https://<host>/healthz` → `ok` |
| Logs (systemd) | `journalctl -u axerp -f` |
| Logs (Docker) | `docker compose -f docker-compose.prod.yml logs -f app` |
| Restart | `systemctl restart axerp` / `docker compose … restart app` |
| Apply migrations | `make migrate` (containers: `docker compose … run --rm app /app/axerp-migrate`) |
| Backup now | `make backup` |
| Prove a backup restores | `make restore-drill` |
| Tenant isolation + permissions | `make test-isolation` |
| Where uploads live | `$STORAGE_ROOT` (default `storage/uploads`) |
| Where dumps live | `$BACKUP_DIR` (default `backups`) |

---

## 1. Prerequisites

| Need | Check | Expected |
| :-- | :-- | :-- |
| PostgreSQL 16 | `psql --version` | `psql (PostgreSQL) 16.x` |
| Two DB roles | `psql -d postgres -c "\du erp_owner erp_app"` | both listed, **neither a superuser** |
| Chromium (payslip PDFs) | `which chromium \|\| which google-chrome` | a path; otherwise set `CHROME_PATH` |
| Go 1.26 (only to build) | `go version` | `go1.26.x` |
| Node 22 (only to build assets) | `node --version` | `v22.x` |
| 2 GB RAM, a few GB disk | `free -h`, `df -h` | comfortable headroom |

Postgres must **not** be reachable from the internet. Only the proxy's 80/443 are public.

---

## 2. First install

### 2.0 One container (quickest)

The image carries PostgreSQL 16. It makes its own secrets, database, schema and first account, so
the only thing to provide is a volume at `/data`. Give it 1 GB of memory.

```bash
docker build -t axerp .
docker run -d --name axerp --restart unless-stopped -m 1g -p 127.0.0.1:8080:8080 -v axerp-data:/data axerp
docker logs axerp      # shows the username and password for the first login
```

On a platform that builds the repository's Dockerfile (Klotok, Coolify, Dokploy): choose the
repository, mount a volume at `/data`, leave **all variables empty**, and use a domain with HTTPS.
Login does not work over plain HTTP, because `APP_ENV=production` uses secure cookies.

- `/data` holds the database, uploads, secrets and backups. Without a volume there the container
  refuses to start. Use one container per volume.
- `ADMIN_USERNAME` and `ADMIN_PASSWORD` choose the first login. They are read once. Either way a new
  password is asked for after signing in.
- An update migrates the database by itself, after a backup. A backup is also made every day in
  `/data/backups` and kept for `BACKUP_RETAIN_DAYS` (7). They are on the same disk as the database,
  so **copy them elsewhere too**.
- There is no demo data. `make seed` is for development only: its accounts have public passwords.
- As soon as `DATABASE_URL` is set, none of this happens and the container runs only the app, as in
  2a.

### 2a. Docker Compose (separate database)

```bash
git clone <repo> /opt/axerp && cd /opt/axerp
cp deploy/env.production.example .env.production
# fill in: POSTGRES_OWNER_PASSWORD, both DSNs, SESSION_SECRET, CSRF_SECRET
#   openssl rand -base64 32   ← run twice
```

Then, in order — **do not skip step 3**, it is the classic fresh-install failure (see §11):

```bash
# 1. database up
docker compose -f docker-compose.prod.yml --env-file .env.production up -d db
docker compose -f docker-compose.prod.yml exec db pg_isready -U erp_owner
#    expected: "accepting connections"

# 2. roles and the extension, as the Postgres superuser
docker compose -f docker-compose.prod.yml exec db psql -U postgres -c \
  "CREATE ROLE erp_owner LOGIN PASSWORD '<owner-pw>'; CREATE ROLE erp_app LOGIN PASSWORD '<app-pw>';"
docker compose -f docker-compose.prod.yml exec db psql -U postgres -d axerp -c \
  "ALTER SCHEMA public OWNER TO erp_owner; CREATE EXTENSION IF NOT EXISTS pg_trgm;"
#    expected: ALTER SCHEMA / CREATE EXTENSION

# 3. schema + first data (the image ships axerp-migrate and axerp-seed for exactly this)
docker compose -f docker-compose.prod.yml --env-file .env.production run --rm app /app/axerp-migrate
#    expected: "applied: 0001_…" … "total migrations applied: 25"
#              "RLS coverage: OK (every table with tenant_id has RLS enabled + a policy)"

# 4. everything up
docker compose -f docker-compose.prod.yml --env-file .env.production up -d
```

Verify (all three must pass before you call it installed):

```bash
curl -fsS https://<host>/healthz                       # ok
curl -fsSI https://<host>/static/assets/app.js | head -1   # 200
docker compose logs app | grep -c "level\":\"ERROR"    # 0
```

### 2b. systemd (no Docker)

```bash
make build                                  # templ + Vite + Go → ./bin/ax-erp
install -d /opt/axerp/storage/uploads /opt/axerp/backups
cp bin/ax-erp /opt/axerp/axerp
cp -r web/dist /opt/axerp/web/dist          # the app serves this from its CWD
cp deploy/env.production.example /opt/axerp/.env.production   # then edit
cp deploy/axerp.service /etc/systemd/system/
systemctl daemon-reload && systemctl enable --now axerp
systemctl status axerp                       # expected: active (running)
```

`WorkingDirectory=/opt/axerp` in the unit exists for one reason: `web/dist` and `STORAGE_ROOT` are
resolved from the working directory. Change it and the app runs with unstyled pages.

---

## 3. First-run checks (five minutes, do them once)

```bash
make migrate            # expected: "no pending migrations" + "RLS coverage: OK"
make test-isolation     # expected: 4 isolation tests + the permission matrix, all PASS
make restore-drill      # expected: "drill: PASS — … restores, counts match, isolation intact"
```

Then log in as the owner, open **Pengaturan** and confirm the company name, and open **WhatsApp** to see
the connection state. The tenant-isolation suite needs a throwaway database — create it once with
`psql -d postgres -f db/setup_test.sql`.

---

## 4. Migrations and seeding

```bash
make migrate     # applies db/migrations/*.up.sql in order, then verifies RLS coverage
```

- The runner stops at the first failure, so a failed migration leaves the schema at the last good step —
  never half-applied.
- Applied migrations are recorded in `schema_migrations`. **Never edit a file that has run**; the runner
  will not re-run it. Add a new one.
- Each migration has a `.down.sql`, but rolling the schema back is a decision, not a reflex: prefer the
  dump you took before deploying.
- `make seed` loads the demo dataset and the permission catalogue. It is **not** idempotent in the sense
  of wiping data: it inserts what is missing. Do not run it against production data you care about.

---

## 5. Backups

```bash
make backup          # dump + validate + row-count snapshot + uploads tar + prune
make restore-drill   # restore the newest dump into a scratch DB and verify it
```

`scripts/backup.sh` uses `DB_URL` (the **owner** role — the runtime role cannot read every row it would
need). Schedule both:

```cron
15 2 * * *  cd /opt/axerp && ./scripts/backup.sh >> /var/log/axerp-backup.log 2>&1
30 3 * * 0  cd /opt/axerp && ./scripts/restore_drill.sh >> /var/log/axerp-restore.log 2>&1
```

### Offsite copy to Cloudflare R2

`scripts/backup.sh` uploads the dump, its row-count snapshot and the uploads archive to R2 with `rclone`
when `R2_REMOTE` is set, then **verifies the byte size that actually landed** — not merely that the upload
command exited 0. Any failure (rclone missing, upload error, size mismatch, or any other non-zero exit)
sends a `GAGAL` alert and fails the job, so a silent backup failure cannot go unnoticed.

One-time setup on the server:

```bash
curl -fsSL https://rclone.org/install.sh | sudo bash
rclone config     # n → name "r2" → s3 → Cloudflare → access key + secret → endpoint https://<account>.r2.cloudflarestorage.com
rclone lsd r2:    # must list the buckets; if not, the credentials are wrong
```

Then in `.env.production`: `R2_REMOTE=r2:axerp-backups`, and set a retention policy on the bucket
(lifecycle rule: delete objects older than e.g. 90 days) so R2 does not grow forever. Add a
`BACKUP_ALERT_TOKEN` (`openssl rand -hex 24`) and `APP_URL` so the result is announced.

### Backup result alerts

Every run announces its outcome through the WhatsApp pipeline to the number configured as the
**admin number** in Pengaturan → WhatsApp — set that to the superadmin's phone. The `backup_result`
template is seeded (`target_mode: personal`) and the message carries status, file, size, row count and
time, so "did last night's backup work?" is answerable from a phone.

The script calls `POST /internal/backup-alert` with `Authorization: Bearer $BACKUP_ALERT_TOKEN`. That
endpoint bypasses CSRF using the same shared secret — a machine caller has no session and no CSRF token.
With no token configured the endpoint returns 404, so an installation that does not want it exposes
nothing. The alert is skipped, not fatal, if the app is unreachable: the backup itself still succeeds.

**First run after enabling it:** watch the WhatsApp delivery log for the `backup_result` entry, and
confirm the recipient is the superadmin. Note that the WhatsApp gateway must be **enabled** for the
message to actually send — while it is disabled the app accepts the alert and queues nothing, by design.

**Keep a copy off the machine.** A dump on the same disk as the database is not a backup.

### Restoring by hand

```bash
psql -d postgres -c "CREATE DATABASE axerp_restore OWNER erp_owner"
psql -d axerp_restore -c "ALTER SCHEMA public OWNER TO erp_owner"   # as a superuser
psql -d axerp_restore -c "CREATE EXTENSION IF NOT EXISTS pg_trgm"   # as a superuser
pg_restore --no-owner --dbname="postgres://<admin>@localhost:5432/axerp_restore" backups/<newest>.dump
psql -d axerp_restore -c "GRANT USAGE ON SCHEMA public TO erp_app"
```

Restore as the **administrative role, not `erp_owner`**: the dump contains
`COMMENT ON EXTENSION pg_trgm`, and only an extension's owner may comment on it, so as `erp_owner` the
first statement fails and the restore aborts before creating a single table — which looks exactly like a
corrupt backup.

---

## 6. Upgrade and rollback

```bash
cd /opt/axerp
./scripts/backup.sh                 # 1. always a fresh dump first
git pull                            # 2. or checkout the release tag
make build                          # 3. or: docker compose -f docker-compose.prod.yml build app
make migrate                        # 4. schema
systemctl restart axerp             # 5. or: docker compose … up -d app
curl -fsS https://<host>/healthz    # 6. ok
journalctl -u axerp -n 50           # 7. no ERROR lines
```

**Rollback.** `git checkout <previous tag> && make build && systemctl restart axerp`. If the release
included a migration, the schema is now ahead of the code — that is usually fine (migrations are
additive), but if it is not, restore the dump from step 1. Deploys do not log users out: sessions live in
the database.

---

## 7. Health, logs and monitoring

| What | Where | Good looks like |
| :-- | :-- | :-- |
| Liveness | `GET /healthz` | `ok` |
| Application logs | stdout (JSON) | `{"level":"INFO","msg":"request",…}`; `ERROR` only on real faults |
| WhatsApp | Settings → WhatsApp | connection state `open`, delivery log shows real provider ids |
| Notification queue | `SELECT status, count(*) FROM notification_outbox GROUP BY 1` | mostly `sent`; `queued` should drain within a minute |
| Sessions | `SELECT count(*) FROM sessions WHERE expiry > now()` | roughly the number of signed-in people |
| Disk | uploads + dumps live on disk | headroom; check before it fills |

Point an uptime monitor at `/healthz` — it needs no authentication and touches the database only lightly.

---

## 8. Incident playbooks

Each one: **symptom → diagnose → act**. Diagnose before acting; a wrong fix on a money system is worse
than five minutes of reading.

### 8.1 The site is down
1. `curl -fsS https://<host>/healthz` and `systemctl status axerp`.
2. Not running → `journalctl -u axerp -n 100`. A migration error or a bad `DATABASE_URL` is the usual
   cause; check §11.
3. Running but the proxy returns 502 → the proxy cannot reach the app; check the app's port and that the
   proxy points at the right service name.
4. Running and healthy, but pages are unstyled → the working directory is wrong (§11).

### 8.2 500 errors on specific pages
1. `journalctl -u axerp -n 100 | grep ERROR`. The log line names the module and the SQL error.
2. A single page failing while others work is usually data: a row that violates an assumption. Reproduce
   with the id from the log line.
3. If it started after a deploy, see §6 rollback — do not "fix forward" on a live money system until you
   know the cause.

### 8.3 Database is down
1. `pg_isready -h <host> -U erp_app`. The app returns errors on every page but does **not** corrupt
   anything; nothing is written outside a transaction.
2. Bring Postgres up, then `curl /healthz`. The app reconnects on its own (pooled connections); no restart
   needed.
3. Check the disk first — a full disk is the most common reason Postgres stops.

### 8.4 Disk full
1. `df -h` and `du -sh $STORAGE_ROOT $BACKUP_DIR`.
2. Dumps are the usual culprit: `ls -1t $BACKUP_DIR | tail -n +$((BACKUP_RETAIN_DAYS+1))` shows what
   retention should have removed. Prune deliberately, keeping the newest **and** the offsite copy.
3. Uploads grow with photos; archive older months rather than deleting them (they are evidence for
   attendance and payments).

### 8.5 A migration failed
1. Read the error — the runner names the file, e.g. `migration 0009_customers failed: … permission denied
   to create extension "pg_trgm"` (§11).
2. The schema is at the last successful migration. Fix the cause and re-run `make migrate`; it resumes.
3. If the failure left an object behind, drop just that object — do not drop the schema.

### 8.6 Something looks wrong with the data
1. **Do not delete rows.** Money and stock are voided, not deleted, so the trail stays intact.
2. `Jejak Audit` in the app shows who changed what, when.
3. Restore the newest dump into a scratch database (§5) and compare before touching production.
4. If you must restore production, tell the users first: anything entered after the dump is lost.

### 8.7 WhatsApp is not sending
1. Settings → WhatsApp: connection state. `close` means the instance needs re-pairing in Evolution's own
   manager (a phone/Q R code step — not doable from AXERP).
2. Queue backing up? `SELECT status, count(*) FROM notification_outbox GROUP BY 1`. `failed` rows carry
   the provider's error text; `queued` rows drain within a minute if the gateway is reachable.
3. Reminder: when the gateway is disabled the app sends nothing **by design** — tickets keep working.

### 8.8 Payslip PDFs fail
1. The app tells you when no browser is found. `which chromium`, or set `CHROME_PATH`.
2. Verify the whole chain: `curl -fsS -o /tmp/p.pdf -b <cookie> https://<host>/payslips/<id>/pdf &&
   file /tmp/p.pdf` → `PDF document`.

---

## 9. Configuration and secrets

- All configuration is environment variables (`deploy/env.production.example` documents every one).
- **`DATABASE_URL` must use `erp_app`.** Pointing it at `erp_owner` disables tenant isolation silently —
  the app works and quietly shows every tenant's data.
- Rotating `SESSION_SECRET` logs everyone out; rotating `CSRF_SECRET` invalidates in-flight forms. Both
  are safe, just disruptive.
- Business configuration (company, WhatsApp credentials, geofence, payroll rules, document numbering) is
  **not** environment: it lives in the database and is edited in **Pengaturan**.

---

## 10. Go-live review checklist

Run this before handing the system to the operator:

- [ ] `make migrate` → "no pending migrations", "RLS coverage: OK"
- [ ] `make test-isolation` → isolation suite + permission matrix, all PASS
- [ ] `make backup` then `make restore-drill` → "drill: PASS"
- [ ] `curl /healthz` → `ok`, over HTTPS, with a valid certificate
- [ ] Nightly backup **and** weekly offsite copy scheduled, and observed running at least once
- [ ] Uptime monitor pointed at `/healthz`
- [ ] Stub WhatsApp rows cleared from `notification_outbox`, real credentials entered, one live message
      sent per template and its provider id confirmed in the delivery log
- [ ] Demo data replaced with the real customers, employees and assets (or a clean start agreed with the
      client)
- [ ] Admin/CS/HR users created, roles checked against the permission matrix, and the owner knows how to
      change a permission in **Peran & Hak Akses**
- [ ] Operator has read `HANDBOOK.md`, and UAT has been run with them

---

## 11. Traps that have actually bitten this project

| Symptom | Cause | Fix |
| :-- | :-- | :-- |
| Fresh install fails at migration 9 with *permission denied to create extension "pg_trgm"* | extensions need a superuser; `erp_owner` is not one | `CREATE EXTENSION pg_trgm;` as the superuser, then re-run `make migrate`. `db/setup_local.sql` and `db/setup_test.sql` now do this. |
| Restore aborts immediately | restoring as `erp_owner`, which cannot comment on the extension | restore as the admin role, then `GRANT USAGE ON SCHEMA public TO erp_app` |
| Pages render unstyled after deploy | process working directory is not where `web/dist` is | set `WorkingDirectory` / run from `/opt/axerp` |
| A code change does not appear in the browser | the proxy cached the HTML, so it serves the old `?v=` asset URL | purge the proxy cache; the app fingerprints assets correctly on its own |
| Payslip PDF says no browser is available | Chromium not installed or not on PATH | install it, or set `CHROME_PATH` |
| Reports show a WhatsApp delivery that never happened | the delivery log still holds stub rows from development | clear `notification_outbox` before go-live (see §10) |
| Two of every reminder | two app instances running, each with its own workers | run a single instance (see ARCHITECTURE §4) |
