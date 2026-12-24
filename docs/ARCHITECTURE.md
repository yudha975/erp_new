# AXERP — architecture

For a senior DevOps engineer taking ownership, and for a junior who needs to know what not to break.

---

## 1. What it is, in one paragraph

A single Go binary that serves a server-rendered web application for an ISP: customers, ticketing, work
orders, inventory and assets, HR (attendance, leave, payroll), and finance (operational cash, recurring
bills, the owner's private book, commissions). It talks to one PostgreSQL database, sends WhatsApp
messages through an external Evolution API v2 instance, and renders payslip PDFs with a headless browser.
There is no application server, no container orchestration requirement, and no message queue: the binary
plus Postgres is the whole system.

## 2. Runtime components

```
        ┌────────────┐  HTTPS   ┌──────────────────────┐  TCP 5432  ┌──────────────┐
client ─▶  reverse   ├─────────▶│  axerp (Go binary)   ├───────────▶│ PostgreSQL 16│
        │  proxy     │          │  HTTP + 2 workers    │            │  erp_owner   │
        └────────────┘          └───┬──────────┬───────┘            │  erp_app     │
                                    │          │                    └──────────────┘
                       headless  ┌──▼───┐   ┌──▼────────────┐
                       Chromium  │ PDFs │   │ Evolution API │  (WhatsApp, external)
                                 └──────┘   └───────────────┘
```

| Piece | Detail |
| :-- | :-- |
| Web tier | One Go process (`cmd/server`). chi router, server-rendered HTML (templ), assets built by Vite. No separate frontend server. |
| Assets | `web/dist` on disk, served at `/static/*` with a `?v=<hash>` fingerprint computed at startup. **Read relative to the process working directory** — a wrong CWD gives a working app with unstyled pages. |
| Sessions | In Postgres (table `sessions`), 8-hour lifetime and idle timeout, cookie `ax_session` (HttpOnly, SameSite=Lax, Secure in production). CSRF is a session-bound synchronizer token, so tokens are **per session** — important when scripting or load testing. |
| Database | PostgreSQL 16, two roles (below), 25 migrations embedded in the binary and applied by `cmd/migrate`. |
| Uploads | `STORAGE_ROOT` (default `storage/uploads`) — filesystem, **outside** the served directory, reachable only through `/files/{id}` behind authentication. Back these up with the database. |
| PDFs | `internal/platform/pdf` shells out to Chrome/Chromium (`CHROME_PATH`). Missing browser = payslip PDFs unavailable, everything else fine. |
| WhatsApp | Evolution API v2 over HTTP (`base_url`, `instance`, `apikey`). Optional: when disabled the app drops notifications silently rather than failing, so tickets keep working. |

## 3. The security model (read this before touching the database)

Tenant isolation is enforced by **PostgreSQL Row-Level Security**, not by application code.

- Every tenant-scoped table has a `tenant_id` and a policy comparing it to `current_tenant()`.
- `current_tenant()` reads `app.tenant_id`, which the app sets **per transaction** via
  `SET LOCAL app.tenant_id`. Outside a transaction the setting is absent and every policy fails closed —
  which is why "no tenant set" returns zero rows rather than everything.
- **`erp_app` is the runtime role and must not own the tables.** RLS is skipped for a table's owner, so if
  the app connects as `erp_owner`, isolation is off while everything still appears to work.
- `erp_owner` owns the schema, runs migrations and dumps.

`internal/platform/db/isolation_test.go` proves all of this against a real database (`make test-isolation`):
RLS enabled on every tenant table, zero rows without a tenant, no cross-tenant reads or writes.
`internal/web/permissions_test.go` boots the real app and checks the route × role matrix.

## 4. Background work — and the one scaling rule

Two workers run **inside the web process**, started from `cmd/server/main.go`:

| Worker | Interval | Job |
| :-- | :-- | :-- |
| Notification outbox | 15 s | Sends queued WhatsApp messages, retries with backoff, records the provider's error text. |
| Bill reminders | 30 min | Creates H-3 and due-date reminders for recurring bills. |

**Because they are in-process, the system assumes a single instance.** Running two copies means every
reminder and every notification is sent twice. If you ever need more capacity, scale the web tier only
after moving these workers out, or run one instance with `-` no worker flag (does not exist yet — it would
have to be added).

A restart therefore briefly pauses reminder generation. The outbox is durable (rows in
`notification_outbox`), so queued messages survive and are sent when the process returns.

## 5. Where state lives

| State | Location | Survives a restart? | Backed up by `make backup`? |
| :-- | :-- | :-- | :-- |
| All business data | PostgreSQL | yes | yes |
| Sessions | PostgreSQL | yes (logins survive a deploy) | yes |
| Uploads (photos, proofs, receipts) | `STORAGE_ROOT` on disk | yes | yes (tar archive beside the dump) |
| Built assets | `web/dist` on disk | yes | no — rebuild from source |
| Queued notifications | PostgreSQL | yes | yes |

Nothing important lives only in memory. There is no cache to warm and no queue to drain before a deploy.

## 6. Configuration surface

Everything is environment variables (see `deploy/env.production.example`):

| Variable | Meaning |
| :-- | :-- |
| `APP_ENV` | `production` enables secure cookies and quieter logs |
| `PORT` | HTTP port (default 8080) |
| `DATABASE_URL` | **runtime role (`erp_app`)** — RLS applies |
| `MIGRATE_DATABASE_URL` | owner role — migrations and seeding only |
| `DB_URL` | owner role — used by `scripts/backup.sh` |
| `SESSION_SECRET`, `CSRF_SECRET` | 32+ byte secrets; rotating them logs everyone out |
| `STORAGE_ROOT` | upload directory |
| `BACKUP_DIR`, `BACKUP_RETAIN_DAYS` | backup location and retention |
| `CHROME_PATH` | headless browser for PDFs |

There is no config file and no runtime settings for infrastructure: what is in the database is business
configuration (company name, WhatsApp credentials, geofence, payroll rules), managed in **Pengaturan**.

## 7. Request lifecycle (why a page can be slow)

1. Reverse proxy → chi middleware: request id, real IP, structured logging, panic recovery.
2. `/static/*` is served **before** the session middleware (assets need no session).
3. Session load → CSRF check → authentication → permission check (`Require`/`RequireAny`).
4. Handler opens **one transaction per tenant-scoped query group** with `SET LOCAL app.tenant_id`; the
   page view model is assembled from several small queries rather than one large join.
5. HTML is rendered server-side; Alpine.js and ApexCharts add interactivity in the browser.

Consequence: page cost is roughly "number of queries on that page". The dashboard and reports are the
heaviest; both were measured well inside budget on seed data (`interim_report.md` §16.2d).

## 8. Deliberate limitations

Known and accepted, so nobody rediscovers them as bugs:

- **Single instance** (see §4).
- **No double-entry ledger.** Finance is a cash book plus an owner book; a balance sheet / P&L would need
  the ledger described in the project plan §14, which the client deferred.
- **No customer subscription billing yet.** Monthly fees are not invoiced by the system; income is
  recorded as payments on orders.
- **No offline queue for the web UI** except attendance (service worker + IndexedDB), which is deliberate:
  technicians work on phones with poor signal.
- **Payroll periods are calendar months**; the financial *reporting* period (25→24 cycle) is separate and
  configurable per view.
- **`web/dist` and `STORAGE_ROOT` are resolved from the working directory** — the most common deployment
  mistake.
