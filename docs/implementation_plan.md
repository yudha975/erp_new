# Ax ERP — Implementation Plan

**Sources:** `prd.md` (product requirements), `erp_design.md` (design system), stakeholder answers to the open questions (2026-09-28, two rounds)
**Date:** 2026-09-28 · **Status:** Draft v1.2
**Target:** ERP for an ISP business — HRIS, ticketing & customer service, sales/work orders, inventory & assets, finance (operational + private owner) — built **multi-tenant-ready** (SaaS later, single company now), deployed on the company's own server.

---

## 1. Approach

Build a **modular monolith in Go**: one deployable binary serving server-rendered HTML, backed by PostgreSQL, with a background worker for WhatsApp notifications, due-date reminders, and payslip PDF generation.

Why this shape:

- **Finance and payroll need transactions.** Kasbon deduction, payroll runs, owner-cash injection, and bill payments touch several tables at once. One database with real transactions is far simpler and safer than distributed services.
- **The UI is data-dense CRUD, not an interactive app.** The design spec is card dashboards and tables. Server-rendered pages with Alpine.js islands (modals, image preview, dynamic rows) keeps the codebase small and fast, matching the PRD's frontend direction (Vite + Tailwind + Alpine).
- **Tenant isolation is enforced twice.** `tenant_id` on every domain row *and* PostgreSQL Row-Level Security, so a missing `WHERE` clause cannot leak another tenant's data once the app becomes SaaS. Single tenant in production for now; the machinery is in place from M0.
- **Offline capability only where it matters.** Field staff (technicians/freelancers) can clock in without signal via a small PWA queue; office users stay online-only. This avoids the cost of an offline-first app while covering the real field case.
- **Payroll is configuration, not code.** The owner/HR build the earnings and deduction components in the UI; no deploy needed to change a rate or a fine.

**Deferred to Phase 2 (post-go-live backlog):** customer monthly billing module (design kept in §5.11, toggle off — Decision #3), platform-admin tenant-management UI, object storage (S3/R2), payment gateway, customer self-service portal, full double-entry general ledger, native mobile app, WhatsApp official Cloud API (Evolution API v2 is used instead), TOTP 2FA.

---

## 2. Stack decisions

| Layer | Choice | Why | Alternative |
| :-- | :-- | :-- | :-- |
| Language | Go 1.23+ | Required by PRD | — |
| HTTP router | `chi` (v5) | Thin, idiomatic, good middleware chain | stdlib `ServeMux` |
| Templates | `templ` | Type-safe components; the design system is component-heavy | `html/template` |
| Frontend build | Vite 6 | Required by PRD (HMR dev, hashed/minified prod bundles) | — |
| CSS | Tailwind CSS v4 via `@tailwindcss/vite`, tokens in `@theme` | Design doc is token-based; v4 maps 1:1 | Tailwind 3.4 + config file |
| Client JS | Alpine.js 3 | PRD asks for client-side modals/preview | Vanilla modules |
| Charts | ApexCharts | Matches design spec (gradient area, rounded bars, custom tooltips) | Chart.js |
| Database | PostgreSQL 16 **with Row-Level Security** | Money as `numeric`, JSONB audit snapshots, and RLS as the second layer of tenant isolation (Decision #5) | MySQL 8 (no RLS — would need app-only isolation) |
| DB access | `sqlc` + `pgx/v5` | Compile-time-checked SQL; tenant filter baked into every query *and* enforced by RLS | GORM |
| Migrations | `golang-migrate` (run as DB owner; app connects as a non-owner role) | Plain SQL up/down, CI-friendly | Goose, Atlas |
| Sessions | `alexedwards/scs/v2` (Postgres store) | Server-side, revocable | Signed cookies |
| CSRF | `gorilla/csrf` | Standard for form apps | Double-submit token |
| Passwords | Argon2id | Current best practice | bcrypt |
| Validation | `go-playground/validator/v10` | Struct-tag validation | Hand-rolled |
| Config | Env vars + `.env` dev, validated at boot | 12-factor | Viper |
| Logging | `log/slog` JSON + request IDs | Stdlib, structured | zerolog |
| Jobs | `robfig/cron/v3` + DB outbox, one transaction per tenant | Reminders/WA retry without extra infrastructure; RLS stays enforced | River/Asynq |
| WhatsApp | **Evolution API v2** (client's existing vendor) behind a `notif.Provider` interface | Decision #4/#1 — already deployed, QR pairing, groups + personal chats, REST API | Any gateway via the same interface |
| PDF (payslips) | HTML template → PDF with headless Chromium (`chromedp`), same page also printable | Decision #6 — both formats from one template | `maroto`/`gofpdf` |
| Offline field attendance | Small PWA: service worker + IndexedDB outbox, sync on reconnect | Decision #7 | — |
| Dev runtime | Docker Compose (Postgres) + `make dev` (templ watch + Vite + `air`) | One-command onboarding | — |
| CI | GitHub Actions: `golangci-lint`, `go test ./...`, Vite build, Docker image | Standard | GitLab CI |

---

## 3. Architecture

```mermaid
flowchart LR
  subgraph B["Browser / PWA"]
    UI["Server-rendered pages (templ)<br/>Alpine.js · ApexCharts · selfie capture"]
    SW["Service worker + IndexedDB outbox<br/>(field staff attendance only)"]
  end
  UI -->|HTTPS, session cookie| WEB["Go HTTP server (chi)<br/>request-id → session → tenant → CSRF → RBAC → handler"]
  SW -.->|sync on reconnect| WEB
  WEB --> SVC["Module services<br/>identity/tenancy · hr · attendance · payroll · requests<br/>customers · tickets · sales · work-orders<br/>inventory · assets · finance · dashboard"]
  SVC --> DB[("PostgreSQL 16<br/>tenant_id + RLS policy on every domain table")]
  SVC --> ST["Storage (local disk → S3/R2 later)"]
  SVC --> OB[("notification_outbox")]
  SVC -.-> PDF["Chromium (headless)<br/>payslip PDF"]
  WK["Worker: cron + outbox poller<br/>iterates tenants, one tx per tenant"] --> OB
  WK --> EVO["Evolution API v2<br/>REST · groups + personal"]
  WK --> PDF
  WK --> DB
  V["Vite build (Tailwind · Alpine · ApexCharts)"] -.->|manifest.json → go:embed| WEB
```

**Request flow:** handler → service (business rules, transactions, tenant scoping) → `sqlc` queries. Handlers never write SQL; services never touch `http.Request`. Every DB access goes through `tenant.WithTenant(ctx, tenantID, fn)`, which opens a transaction and issues `SET LOCAL app.tenant_id = …` before queries — so RLS policies apply to every statement.

**Tenancy:** every domain table has `tenant_id`, `ENABLE ROW LEVEL SECURITY` + `FORCE ROW LEVEL SECURITY`, and a policy `USING (tenant_id = current_setting('app.tenant_id')::bigint)`. The app connects as a dedicated non-owner role (`erp_app`) so it cannot bypass policies; migrations and seeding run as the owner. Background jobs iterate active tenants and process each inside `WithTenant`, keeping RLS enforced end to end. See §6.1.

**Asset pipeline:** Vite builds to `web/dist` (hashed files + `manifest.json`); the Go binary embeds it and resolves names through the manifest. In dev, templates point at the Vite dev server for HMR.

**Worker:** one goroutine in the server process (also runnable via `cmd/worker`):
- polls `notification_outbox`, sends through Evolution API with exponential backoff, records status;
- nightly cron: due-date reminders (H-3 and due date), low-stock alerts, attendance recap;
- payslip PDF batch generation (Chromium).

**Notifications:** `notif.Service` renders DB-backed templates (`wa_templates`, editable in Settings) and enqueues to the outbox. Each template has a **target mode**: `group`, `personal`, or `both` (Decision #4) — resolved against configured group IDs (technician group) and personal numbers (Admin/NOC). Modules call this service; nothing else talks to Evolution API.

**Storage:** `storage.Storage` interface (`Put`, `GetURL`, `Delete`). v1 = local disk (`storage/uploads/<tenant>/<yyyy>/<mm>/`), images downscaled + thumbnailed server-side; v2 = S3/R2 driver, key format unchanged.

---

## 4. Repository layout

```
erp/
├── cmd/
│   ├── server/main.go            # HTTP server + worker
│   ├── worker/main.go            # optional standalone worker
│   └── seed/main.go              # tenant provisioning + seed roles/permissions/demo data
├── internal/
│   ├── modules/
│   │   ├── identity/             # tenants, users, roles, permissions, auth, audit
│   │   ├── hr/                   # employees, positions, shifts
│   │   ├── attendance/           # clock in/out, selfie, geofence, offline sync, recap
│   │   ├── requests/             # leave, claims, kasbon + approval engine
│   │   ├── payroll/              # components, runs, payslips (HTML+PDF), freelance fees
│   │   ├── customers/            # customer DB, packages, prospects, CSV import
│   │   ├── tickets/              # ticketing + technician claim flow
│   │   ├── sales/                # sales orders + payments
│   │   ├── workorders/           # work orders, installation, NOC activation
│   │   ├── inventory/            # items, stock movements, opname
│   │   ├── assets/               # company assets, assignment to customers
│   │   ├── finance/              # cash, bills, owner finance, charts
│   │   └── dashboard/            # KPI aggregation, reports
│   ├── platform/
│   │   ├── db/ config/ web/ (middleware, respond, flash, pagination)
│   │   ├── authz/ (RBAC)  tenant/ (WithTenant + RLS session var)  storage/
│   │   ├── notif/ (Evolution v2 client)  jobs/  files/  pdf/ (Chromium renderer)  format/
│   └── queries/                  # *.sql for sqlc
├── db/migrations/                # tables + RLS policies live together here
├── web/
│   ├── views/                    # *.templ per module
│   ├── static/src/               # app.js, charts.js, sw.js (service worker), styles.css
│   ├── dist/                     # Vite output (embedded)
│   └── vite.config.ts
├── package.json  go.mod  Makefile  Dockerfile  docker-compose.yml  .env.example
```

---

## 5. Domain & data model

**Conventions**

- PK `bigint generated always as identity`; **every domain table has `tenant_id` + RLS policy** with composite indexes and tenant-scoped unique constraints (e.g. `unique(tenant_id, code)`).
- Human-facing codes (`CUST-000123`, `TKT-2026-000456`) from `number_sequences` (per tenant, prefixes configurable).
- `created_at/updated_at timestamptz` (UTC, rendered WIB), `created_by/updated_by bigint`.
- Money `numeric(14,2)`, IDR, rendered `Rp1.234.567`.
- Soft delete only where history matters (customers, employees, items); elsewhere explicit statuses.
- Simple statuses as `text` + `CHECK`; user-editable lookups (categories, units, packages, payroll components) as tables.
- Critical writes always emit an `audit_logs` row.

### 5.1 Tenancy & identity
- `tenants` — name, slug, domain (nullable, future subdomain routing), status. v1: one row.
- `users` — tenant_id, username, email, phone, password_hash, name, avatar, is_active, is_platform_admin (reserved), last_login_at.
- `roles` — tenant_id, code, name, is_system. Seeded per tenant: `owner`, `hr_admin`, `admin_cs`, `technician`, `staff`, `freelance`.
- `permissions` — global definitions, key `module.resource.action`.
- `role_permissions`, `user_roles`, and `user_permissions` (per-user grant/deny overrides — **this is the mechanism for "Freelance can log in but only pages the admin sets"**, Decision #9). Resolved set = (roles ∪ grants) − denies; nav and route guards both use it.
- `sessions`, `login_attempts`, `audit_logs` (actor, action, entity_type, entity_id, before/after JSONB, ip, ua, at).
- `settings` — tenant_id + key/value JSONB (§6.7).

### 5.2 HR
- `employees` — user_id (nullable), employee_no, name, position_id, department_id, type (`permanent|contract|freelance`), join_date, end_date, base_salary, bank_account, status.
- `positions`, `departments`.
- `shifts` — name, start_time, end_time, grace_minutes, work_days; `employee_shifts` (effective-dated assignment).

### 5.3 Attendance
- `attendance` — employee_id, date, shift_id, clock_in_at, clock_in_lat/lng, clock_in_distance_m, selfie_in_file_id, clock_out_at/lng/selfie_out_file_id, status (`present|late|leave|sick|absent|holiday`), late_minutes, source (`web|offline_sync|manual`), captured_at vs received_at, sync_flag, correction trail.
- **Selfie required** (Decision #7): camera capture (`getUserMedia`, fallback `capture="user"`), compressed client-side to ~1280px JPEG before upload.
- **Geofence** (PRD: toggleable): when `settings.geofence.enabled`, haversine distance against the office location; behavior configurable — reject or record-with-flag. Distance and GPS accuracy always stored.
- **Offline tolerance for field staff only** (Decision #7): PWA service worker + IndexedDB outbox for roles holding `attendance.offline` (seeded: technician, freelance). Queued entries store captured_at, coordinates, selfie blob; on reconnect they POST with `source=offline_sync`. The server records captured and received time and flags anomalies (future timestamp, or gap beyond a threshold) into an HR review queue. Office roles always require a live connection.
- `attendance_corrections` — HR edits with approval trail (never silent).
- Unique: one row per employee per shift per date. Index `(tenant_id, employee_id, date)`.

### 5.4 Requests & approvals
- `approval_flows` — request_type, ordered steps JSONB (`[{level, approver_type: role|user, approver_id}]`), per tenant.
- `approval_requests` — type (`leave|claim|kasbon|attendance_correction`), ref, requester, flow_snapshot JSONB (frozen at submit), current_level, status, timestamps.
- `approval_actions` — request_id, level, actor, action, note, at.
- `leave_requests`, `claims` (receipt upload), `kasbons` (principal, installment_amount, tenor_months, remaining, status) + `kasbon_installments` (period, amount, status).

### 5.5 Payroll (fully configurable — Decision #5)
- `payroll_periods` (month, status `draft|final|paid`, unique per tenant+month), `payroll_runs`, `payroll_items` (snapshot JSONB of every component, gross, deductions, THP, payslip file refs).
- `payroll_components` (master, editable in UI without code changes) — code, name, type (`earning|deduction`), calc (`fixed|percent`), `calc_config` JSONB (`{percent_of: "base"|"gross", rate: 2.5}`), active; `employee_components` (effective-dated amounts/rates per employee).
- **Seeded earnings components** (Decision #2): Gaji Pokok (base), PPh (percentage), BPJS (percentage), Tunj. Jabatan (amount), Tunj. Luar Kota (amount), Tunj. Transport (amount), Tunj. Prestasi (amount), Tunj. Asuransi (amount), Tunj. Pendidikan (amount). PPh and BPJS are seeded as percentage components whose base (% of base salary or gross) and rate are set in the UI; their earning/deduction type is a per-tenant configuration field, so the owner can flip them if the accounting treatment changes.
- **Rules in Settings (Decision #5):** flat late fine — amount configurable, **editable by owner, admin, and HR via the `hr.payroll.settings` permission**; absence deduction = base ÷ divisor, configurable **22 or 26**; all editable, no deploy.
- Sources per run: attendance (flat late fines, absences), due `kasbon_installments` (marked `deducted` on finalize), approved claims (reimbursement), `freelance_fees` (from completed tickets/WOs — one payout batch covers everyone), manual adjustment lines.
- **Payslips (Decision #6/#4):** printable HTML and downloadable PDF generated from the same template via headless Chromium; staff print/download their own from self-service; HR can batch-generate and download. No WhatsApp delivery of payslips (disabled for now).

### 5.6 Customers & packages
- `customers` — code, name, phone, email, address, status (`aktif|suspend|berhenti`), package_id, shareloc_url + lat/lng, house_photo_file_id, installed_at, notes. Indexed on code, phone, trigram name/address for autocomplete.
- `customer_technical` — ip_address, pppoe_user, pppoe_pass, router, modem_sn, odp/port, coverage_status (`covered|prospect`), coverage_note, coverage_checked_by/at.
  - **PPPoE/IP visible per role, all roles by default** (Decision #8): gated by `crm.customer.technical.view`, seeded granted to every role so it can be restricted later.
- **Coverage check is manual** (Decision #3): admin checks Google Maps, then sets coverage status + note in the app. The UI shows an "Open in Google Maps" link built from the customer's shareloc/coordinates. A `CoverageChecker` interface wraps this manual implementation so automation (Mikrotik/RADIUS) can be added later without touching the SO flow.
- `packages` — name, speed_mbps, monthly_price, active. `prospects` — not-covered leads for network expansion.

### 5.7 Ticketing & WhatsApp
- `tickets` — number, type (`perbaikan|psb|lainnya`), customer_id, title, description, priority, status (`open|in_progress|done|cancelled`), created_by, claimed_by, claimed_at, started_at, done_at, resolution_note, fee_amount, location snapshot.
- `ticket_logs` (status history + comments → timeline UI), photos via `files`.
- `wa_templates` — key (`ticket_created`, `ticket_claimed`, `ticket_done`, `so_created`, `bill_reminder`, …), body with `{{placeholders}}`, **`target_mode` = `group|personal|both`** (Decision #4), recipient resolution, active; edited in Settings with live preview.
- `notification_outbox` (payload, status, attempts, last_error, sent_at) + `notification_logs` page recording Evolution message ids and delivery results.

### 5.8 Sales orders → work orders
- `sales_orders` — number, customer_id (null until converted), draft customer fields, package_id, payment_type (`dp|tunai|tempo|installment`), dp_amount, status (`pending|aktif|cancelled|prospek`), coverage_status/note, technician_note, converted_at.
- `so_payments` — kind (`dp|installment|settlement`), amount, paid_at, method, proof, recorded_by.
- `work_orders` — number, so_id, customer_id, type (`instalasi|perbaikan`), status (`pending|aktif|cancelled|done`), scheduled_at, install_notes, tested_at, activated_at; `wo_technicians`, `wo_items` (materials → stock movements out + asset assignment to the customer).
- Flow (PRD §7.4): SO created → admin checks coverage manually (Google Maps) → not covered = `prospek` + prospect record; covered = customer saved/converted → WO → technician installs (materials, photos) → NOC enters IP/PPPoE/router → test → activation sets customer `aktif`, SO `aktif`, WO `done`, fires WA notifications.

### 5.9 Inventory & assets
- `items` — sku, name, category_id, unit_id, min_qty, stock_qty (transactional, `SELECT … FOR UPDATE`), cost, active; `item_categories`, `units`.
- `stock_movements` — item_id, direction, qty, unit_cost, ref_type (`purchase|wo|ticket|opname|adjustment|return`), ref_id, note, actor. Stock card report reads this.
- `stock_opnames` + lines (system vs counted, variance) → approval posts adjustments.
- `assets` — code, name, category, serial_no, purchase_date, cost, condition (`aktif|rusak|hilang`), warehouse, customer_id (nullable), wo_id, photos; `asset_assignments` history (assigned/returned, condition, note).

### 5.10 Finance
- `cash_categories` (scope operational/owner), `cash_transactions` (date, direction, category, amount, description, ref_type/ref_id, proof, voided_at/by — void instead of delete).
- `bills` (name, vendor, amount, due_day, recurrence) + `bill_payments` (period, amount, proof, cash_transaction_id).
- `owner_transactions` — type (`personal_income|personal_expense|injection`), amount, category, note, proof.
  - **Injection link:** the same DB transaction inserts a `cash_transactions` in-row (ref → owner_transaction), so owner balance decreases and company cash increases atomically; voiding either side voids both, audited.
- Balances are computed sums over indexed dates; monthly chart data via grouped queries exposed as small JSON endpoints.

### 5.11 Customer billing — **Phase 2 backlog, disabled for now** (Decision #3)
Schema and module are designed but not built in v1: `invoices` (number, customer, period, package snapshot, amount, discount, tax, due_date, status `draft|issued|paid|partial|overdue|void`), `invoice_payments` (→ cash-in), generation batch (configurable day, prorate toggle), printable/PDF invoice + receipt, reminders, aging report. Everything sits behind `settings.billing.enabled`, so it can be added post-go-live without touching existing modules (it depends only on customers, packages, and finance).

---

## 6. Cross-cutting concerns

**6.1 Tenancy & RLS (Decision #5).** Two layers:
1. **Application:** `tenant.WithTenant(ctx, tenantID, fn)` opens a transaction, runs `SET LOCAL app.tenant_id = $1`, then executes all sqlc queries for that request. Every query is written tenant-scoped (and reviewed for it).
2. **Database:** every tenant-scoped table has `ENABLE ROW LEVEL SECURITY` + `FORCE ROW LEVEL SECURITY` with policy `USING (tenant_id = current_setting('app.tenant_id')::bigint)`. The app connects as `erp_app` (non-owner, cannot bypass RLS); migrations/seed run as the owner role. A CI test walks `pg_class`/`pg_policies` and fails if any tenant-scoped table lacks RLS — so a forgotten policy is caught at build time, not in production.

Tenant resolution: from the session (v1: the single tenant; future: subdomain/domain → tenant). Tenant provisioning (roles, settings, sequences) is one service function, so SaaS onboarding later is a single call. Background jobs iterate active tenants, one transaction each — RLS is never disabled.

**6.2 Auth.** Username/email + password (Argon2id), server-side sessions, remember-me, lockout after N failed attempts, forced password change for new accounts, logout-all-devices. TOTP 2FA for owner is a noted stretch item.

**6.3 RBAC.** Permission keys `module.resource.action` (`hr.attendance.manage`, `hr.payroll.run`, `hr.payroll.settings`, `crm.customer.write`, `crm.customer.technical.view`, `tkt.ticket.claim`, `fin.cash.write`, `fin.owner.view`, `inv.item.write`, `sys.settings.write`, `sys.audit.view`, …). Resolved set = (role permissions ∪ user grants) − user denies. Enforced at three points: route middleware, nav rendering, and service-level row scoping (`RequireSelf`: own payslips, own attendance, own requests, own tickets). Critical writes (roles/permissions, settings, master data, payroll finalize, voids) are owner-only by default and grantable. Payroll settings are explicitly granted to **owner, admin, and HR** (Decision #2). Freelancers log in and see only their granted pages.

**6.4 Approval engine.** Generic: flows configured per request type in Settings (e.g. HR → Owner), snapshot stored per request, final approval triggers a module callback (activate kasbon schedule, mark claim reimbursable, apply leave). Approvers get in-app notification + optional WA.

**6.5 Audit log.** Actor, action, entity, before/after JSONB, IP, UA for all critical writes; owner-only viewer; feeds dashboard "recent activity".

**6.6 WhatsApp via Evolution API v2 (Decision #4/#1).** `notif.Provider` interface with one implementation: an HTTP client for the client's existing Evolution API **v2** instance — base URL, instance name, and API key (`apikey` header) from env/settings. Sends text and media to groups and/or personal numbers; each template's `target_mode` decides. Endpoints: `POST /message/sendText/{instance}`, `POST /message/sendMedia/{instance}`, `GET /instance/connectionState/{instance}` (exact paths verified against the running v2 instance in M8). Connection state is shown on a Settings page, with a link to Evolution's own QR manager for pairing — the app never hosts the WhatsApp session. Delivery results are logged; retries via the outbox.

**6.7 Settings (per tenant).** Company profile + logo, numbering prefixes, geofence (enabled, coordinates, radius, enforce/flag), approval chains, payroll rules (flat late fine amount, absence divisor 22/26 — editable by owner/admin/HR), attendance rules (selfie required, offline-enabled roles), WA (base URL, instance name, API key, group IDs, Admin/NOC number, templates + target modes), packages. Billing keys exist but are hidden until that module ships.

**6.8 Locale & format.** Stored UTC, rendered Asia/Jakarta; Indonesian date format; IDR helpers; UI in Bahasa Indonesia (PRD language), codebase in English.

**6.9 Conventions.** List pages: server-side pagination/sort/filters in the query string. Mutations: POST + redirect + flash (PRG). Server-side validation with inline errors; Alpine for client niceties. `number_sequences` per tenant.

---

## 7. UI implementation (design system → code)

**Tokens** (Tailwind v4 `@theme`): `--color-bg-app #F1F2F4`, `--color-bg-surface #FFFFFF`, `--color-bg-dark #1A222C`, `--color-border #E2E8F0`, `--color-text-primary #0F172A`, `--color-text-secondary #64748B`, `--color-text-muted #ABA9A8`, `--color-primary #219BF8`, `--color-primary-hover #117EAD`, `--color-accent-light #A3E5F0`, `--color-accent-mid #49BBE9`, success `#10B981`, warning `#F59E0B`, danger `#EF4444`. Dark theme overrides the same tokens under a `dark` class on `<html>`, persisted in a cookie.

**Typography:** Inter, six roles as utilities — display-kpi 32/700, h1 24/600, h2 18/600, body-lg 16/500, body-sm 14/400, caption 12/500.

**Layout:** fixed sidebar (260px, collapsible to 80px, dark `#1A222C`) + sticky topbar (72px: global search, notification bell, date range, user menu) + fluid 12-column canvas (24–32px padding, 20–24px gap).

**Reusable component package** (`web/views/components/`): KPI card, chart card, data table (sortable, badges, row hover, pagination, density switcher persisted per user), status badge, filter bar, modal (Alpine + focus trap), full-screen image preview, toast, form controls (currency `Rp` input, date, file upload with preview, dynamic repeatable rows — used by the payroll component builder), camera selfie capture widget (getUserMedia + fallback, client-side compression, retake), offline queue indicator (Alpine + service worker state), approval timeline, empty state, skeleton loaders.

**Charts:** dashboard area chart (cash flow 30 days, gradient), bar chart (monthly activation/SO comparison), donut (expense categories); owner finance monthly income-vs-expense + running balance. Fed by pre-aggregated JSON endpoints, mounted via one Alpine `chart` directive so they re-render on theme toggle.

**Responsive:** desktop-first for data entry; mobile first-class for clock in/out (selfie), ticket list/claim/done with photo, payslip view/download. Sidebar becomes a drawer below `lg`; tables become card lists below `md`; right panels stack. Transitions 150–200ms; skeletons on dashboard and list pages.

---

## 8. Phased delivery plan

Estimates are ideal dev-days for one experienced full-stack Go developer. Two parallel tracks are possible after M1 (HR track: M2→M5; Ops track: M6→M9), then M10→M12.

| # | Milestone | Scope summary | Depends on | Est. (dev-days) |
| :- | :-- | :-- | :-- | :-- |
| M0 | Foundation | Repo, CI, Compose, config, migrations, **tenant + RLS scaffold**, Vite pipeline, base layout + tokens, theme toggle | — | 6–9 |
| M1 | Identity, RBAC & Settings | Auth, users, roles/permissions matrix + per-user overrides, audit log, settings, numbering, tenant provisioning + seed | M0 | 8–10 |
| M2 | HR core | Employees, positions, shifts, self-service shell | M1 | 5–7 |
| M3 | Attendance | Clock in/out + **selfie** + geofence, **offline PWA for field staff**, lateness, recap, corrections | M2 | 9–12 |
| M4 | Requests & approvals | Leave, claims, kasbon + generic approval engine | M2 | 7–9 |
| M5 | Payroll | **Configurable components (seeded per Decision #2)**, flat late fine + 22/26 divisor settings, runs, kasbon deduction, freelance fees, payslip HTML **+ PDF** | M3, M4 | 10–12 |
| M6 | Customers & packages | Customer DB, technical data (PPPoE/IP visible per role), CSV import, prospects, **manual coverage check + Maps link** | M1 | 6–8 |
| M7 | Inventory & assets | Items, stock in/out, opname, asset registry + customer link | M1 | 8–10 |
| M8 | Ticketing & WhatsApp | Tickets, claim flow, **Evolution API v2 integration** (group/personal/both), templates, outbox, logs | M6 | 8–10 |
| M9 | Sales orders → work orders | SO + payments, WO + technicians, install, NOC activation | M6, M7 | 8–10 |
| M10 | Finance | Cash in/out, recurring bills + reminders, owner finance + injection sync, charts | M1 (parallel) | 8–10 |
| M11 | Dashboard, reports & polish | KPI dashboard, all reports/exports, density, skeletons, mobile pass, empty states | M3–M10 | 8–10 |
| M12 | Hardening & go-live | Security/perf pass, **RLS + tenant isolation tests**, backups + restore drill, server deployment, data import, UAT, handover | M11 | 6–8 |

**Total ~97–125 dev-days** (billing module deferred). One developer ≈ 5–6 months. Two developers ≈ 12–16 weeks of work, ~18–20 weeks calendar including UAT and buffer.

**Suggested schedule (2 developers, 2-week sprints):** S1 M0+M1 · S2 M1 finish + M2 · S3 M3 ∥ M6 · S4 M4 ∥ M7 · S5 M5 ∥ M8 · S6 M5 ∥ M8 · S7 M10 ∥ M9 · S8 M10 ∥ M9 · S9 M11 · S10 M12 + UAT.

### Implementation status (as of 29 Sep 2026)

Built and verified end to end against the local database, milestone by milestone:

| # | State | Notes / verification |
| :- | :-- | :-- |
| M0 | ✅ done | Shell, tokens, theme toggle, Vite+embed pipeline. Docker Compose replaced by a local Homebrew PostgreSQL 16 (no Docker on this machine); `db/setup_local.sql` creates `erp_owner`/`erp_app`. |
| M1 | ✅ done | Identity, RBAC (46 permissions), per-user overrides, audit log, settings, numbering. gorilla/csrf replaced by a session-backed synchronizer token (the embedded browser had no usable Origin/Referer). |
| M2 | ✅ done | Departments, positions, shifts, employees. |
| M3 | ✅ done | Selfie + geofence attendance, offline PWA queue, corrections, recap/export. |
| M4 | ✅ done | Leave/claim/kasbon with a configurable approval engine; approved leave stamps attendance. |
| M5 | ✅ done | Configurable components (PPh/BPJS default 0%), flat late fine, 22/26 divisor, kasbon deduction, freelance fees, payslip HTML+PDF, **payment records with funding source (owner-only)**. |
| M6 | ✅ done | Customer DB + technical data, packages, prospects, CSV import with preview, autocomplete. |
| M7 | ✅ done | Items/stock ledger (weighted average, overdraft refused), stock opname, assets + customer link. |
| M8 | ✅ done | Tickets + claim flow, Evolution API v2 client, outbox with retry, template/placeholder management (gateway disabled until credentials are entered). |
| M9 | ✅ done | Sales orders (DP/installment payments, manual coverage check, prospect parking) → work orders (technicians, schedule, material with stock-out, NOC data, activation). |
| M10 | ✅ done | Two money books (operational + owner), recurring bills with WhatsApp reminders, injection as the atomic bridge, monthly charts. Migration `0015_finance`. |
| R1 | ⏳ planned | Seven pre-M11 changes (see §13): submissions open to all staff with approval kept to HR/Owner, SO registration marker + optional payments, multi-technician work orders, timestamps + newest-first ordering, pagination everywhere. |
| M11 | 🔄 in progress | **Dashboard on real data ✅** (`internal/web/dashboard_data.go`: KPIs, 30-day cash-flow chart, activity from the audit trail, open tickets, low bills, low stock, today's attendance, computed greeting/date — no more `demoDashboard`). **Reports ✅** (`/reports`: SO→WO funnel with conversion rate, ticket performance per technician with average handling time, outstanding kasbon, inventory value, customers per package, plus `tickets.csv` and `sales-orders.csv`; stock-card and opname-variance CSVs live on their own pages). **Three carried gaps ✅**: inactive packages no longer offered on new orders, the work-order asset panel now separates "this job" from "the customer's other devices", and a job that consumed a device as material prompts for the asset. **Single period control ✅** (client: "the date filter already exists in the navbar, I don't need buttons
for changing the date in the KPI card"). The *Arus Kas Operasional* card no longer carries mode buttons —
it states its window and points at the navbar control. For that to work, the navbar menu had to change the
period **on the page you are on**: it was hard-coded to `/dashboard`, which would have re-created the same
"control jumps me elsewhere" problem. It now rebuilds the current page's own path and filters (dropping the
page number, which belongs to the period being replaced), verified by switching the period from
`/finance?ref_type=so_payment` and staying there with the filter intact.

The finance pages (`/finance`, `/finance/owner`) keep their inline switcher; if a single control is
preferred everywhere, removing those two is a small follow-up.

**Period switcher fixes ✅** (client report: clicking "Siklus 25–24" moved the window backwards, same as
"Bulan kalender"; and the date chip navigated away). Two real bugs and one decision:

- **Mode switching rewound the window.** The switcher carried only a month anchor, so
  "25 Sep – 24 Okt" became "1 – 30 September" when you asked for the calendar month. Links now carry the
  **midpoint date** of the range being viewed, so cycle → calendar re-expresses the same days
  ("25 Sep – 24 Okt" → "1 – 31 Oktober") and back again, and a round-trip test pins it. Prev/next carry
  the range's *canonical* date (the 25th for the cycle, the 1st for a month) so stepping is exactly one
  period and `ref` accepts both `yyyy-mm-dd` and the older `yyyy-mm` (old bookmarks keep working).
- **The chip no longer jumps pages.** It opens an in-place menu: the two modes (ticked to show which is
  active), ‹ › period stepping, and — only for roles that may open it — "Buka Kas Operasional untuk
  periode ini".
- **The table-density ("stripes") button is removed** at the client's request, along with its Alpine store
  and CSS. The design spec's density control (§6.2) is therefore knowingly not implemented — noted here so
  it is a decision, not an oversight.

**Topbar controls ✅** (client: the date chip and the "stripes" button did nothing). All three problems in
the topbar are fixed:

| Control | Was | Now |
| :-- | :-- | :-- |
| Date chip | a `<button>` with no handler; it also showed a **hard-coded calendar month** ("1 – 31 Oktober 2026") | a link to the cash book **for the period it displays** — it now shows the financial period ("25 Sep – 24 Okt 2026"), and renders as plain text for roles that cannot open the cash book rather than linking into a 403 |
| Density ("stripes") button | worked, but the effect (14px → 8px padding) was too subtle to see, and nothing indicated the state | clearly visible now (row padding 0.3rem, 13px type, tighter cards), with a highlighted active state and a tooltip that says what clicking does. It had also been inert for anyone whose browser still had the previous JS bundle cached |
| Notification bell | **invented items with fake timestamps** ("2 menit lalu") and a stale note "Notifikasi nyata menyusul di milestone tiket (M8)" | real counts from one query — open tickets, requests awaiting approval, bills due within 7 days — each gated by the permission needed to act on it, with a count badge and "Tidak ada tugas yang menunggu." when the list is empty |

**Global search ✅** (client: "check search bar on dashboard pages"). The topbar search box was
decoration: a plain `<input>` with a fake `⌘K` badge, no form, no handler — typing did nothing. It is now
an Alpine component (`globalSearch`) that debounce-queries `/api/customers/search` after 2 characters and
shows matches (name, code, phone, package → customer detail) plus permission-gated links to carry the same
term into Tiket / Sales Order / Work Order; Enter jumps to the customer list filtered by the term, Esc
closes, and ⌘K / Ctrl-K focuses the box.

One real bug found while verifying it in the browser: the component ran but never attached. `Alpine.data()`
had been appended **after** `Alpine.start()`, and Alpine only scans the DOM at `start()` — so `x-data="globalSearch"`
resolved to nothing and the dropdown stayed empty while the input still accepted typing (hence it looked
plausible). Registration now precedes the start call, and the built bundle was checked to confirm the order
survives minification. Verified in the browser: typing "dedi" renders "Dedi Kurniawan · CUST-000001 ·
Home 20 Mbps" plus the three module links, and clicking the result opens `/customers/1`. The Enter target
was checked server-side too — `/customers?q=dedi` returns 1 row instead of 15, and the search box echoes the term.

*Note on the bundle check:* grepping the built `app.js` for `Alpine.data('globalSearch'` fails even when the
component is present, because Vite minifies the Alpine import to `He` and the quotes to `"`. Match on
`globalSearch` alone, or on behaviour, rather than on the source formatting.

**Read-only inventory & assets for the field crew ✅** (client: "technician still have rights for edit
'Inventaris & Assets' pages, how about just to see Inventaris & Assets"). The technician lost
`inv.stock.write` (migration `0020`), so the stock in/out form and endpoint are gone; they keep
`inv.item.view` and `ast.asset.view`. Recording materials on a job is unaffected — that posts through
`wo.material.write`, verified by adding a unit as the technician and watching `stock_qty` drop 2 → 1.

Investigating it uncovered a **wider defect: a read-only role was handed working write forms.**

- The item and asset detail screens rendered a *fully usable* edit form — no disabled inputs, a real
  "Simpan Barang" / "Simpan Aset" button — for anyone who could merely view them. The POST returned 403,
  so nothing was ever saved, but the UI promised an action that could not work. Both forms are now inside
  a `<fieldset disabled>` for readers, with the save button rendered only for writers: the record stays
  readable, the action disappears. Verified by contrast — technician gets `fieldset[disabled]` and no save
  buttons; owner gets the same page with `Simpan Barang, Simpan Transaksi, Arsipkan`.
- **Create and management screens sat behind the *view* permission.** `/inventory/new`,
  `/inventory/master`, `/assets/new`, `/assets/master`, `/customers/new`, `/customers/packages`,
  `/customers/prospects` and `/customers/import` were reachable by anyone who could view the module, which
  is how a technician could open the item master, the package master and the CSV importer. Each screen now
  moved into the route group of the permission that saves it, so it 403s instead of offering a form that
  fails on submit.
- Same sweep, other modules: Prospect and package management moved behind `crm.customer.write`, customer
  import behind `crm.customer.import`, asset create/master behind `ast.asset.manage`, item create/master
  behind `inv.item.write`. The technician's remaining pages (Pelanggan, Tiket, Absensi, Pengajuan, Profil,
  work orders) were re-checked and now render **no** submit button except the ones their role owns:
  claims, ticket notes, attendance, requests, own profile, and work-order materials/notes.

Every write endpoint was probed as the technician and answers 403: `/inventory/stock`, `/inventory/{id}`,
`/inventory/opname`, `/assets`, `/assets/{id}`. Owner and Admin/CS were re-checked and are unchanged.

*Open question for the client:* Admin/CS holds `inv.item.view` + `inv.stock.write` but **not**
`inv.item.write`, so they cannot add or edit items in the master — only move stock. That was already true
before this change (their save POST returned 403); the screens now simply do not open for them. If the
office is meant to maintain the item master, `inv.item.write` should be added to that role.

**Technician field screen ✅** (client: "is it possible for Technician to input 'Material Terpakai' only,
so when technician have instalation schedule, technician can input all the material have used on
customer house?"). Yes — and doing it properly surfaced two bugs.

The answer was not "add a feature": a technician already had `wo.order.manage`, one permission covering
*every* work-order action, so they could assign teams, fill NOC data and activate a customer as well as
record materials. The work was to split that permission and give the field role only the field work:

- **Seven specific permissions** replace the single umbrella for the narrow role: `wo.order.schedule`,
  `wo.material.write`, `wo.order.notes`, `wo.order.technical`, `wo.order.activate`, `wo.order.asset`,
  `wo.order.cancel`. They are **additive** — `wo.order.manage` still satisfies all of them, so owner and
  Admin/CS are unchanged and no existing grant breaks. Migration `0019_wo_field_permissions`.
- The technician role now holds `wo.order.view` + `wo.material.write` + `wo.order.notes`: they record
  materials used and write the field notes/photo, and that is all. Scheduling, NOC data, activation,
  asset linking and cancellation are office actions.
- Every POST route carries its own guard, so the restriction is enforced, not just hidden: a technician
  attempting `technical`, `activate`, `schedule` or `cancel` gets **403**, while `materials` and `notes`
  post normally. Verified by adding 2 units of an item as the technician: `stock_qty` went 4 → 2 and the
  job's material list gained the line.
- Cards the technician cannot act on still *display* their values (IP/PPPoE, schedule, existing notes)
  with the inputs disabled and no submit button — read-only, never a way in.
- **The list now defaults to their own jobs.** Anyone without `wo.order.schedule`/`wo.order.manage` opens
  the work-order list filtered to their assignments ("Menampilkan 1–5 dari 5" for the seeded technician),
  and unticking "Hanya tugas saya" submits `scope=all` so "show everything" is stated explicitly rather
  than being the accidental meaning of an absent filter.

**Two bugs found while verifying it:**

1. **Work-order and sales-order list filters did nothing.** `woSelect` and `orderSelect` end with a
   `LEFT JOIN`, and the list query appends its conditions as `... + " AND ($1 = '' OR ...)"`. With no
   `WHERE` in the constant, Postgres parses those conditions as part of the last join's `ON` clause:
   the rows came back unfiltered while the companion `Count` query — which writes its own `WHERE` —
   filtered correctly. The visible symptom is a pager that disagrees with the table ("1–5 dari 5" above
   16 rows); search and status filters on both lists were silently ignored. Fixed by anchoring each list
   query with `WHERE 1 = 1`, and guarded by `internal/platform/db/selects_test.go`, which fails with the
   message "used with an appended AND ... but the constant has no WHERE clause" — confirmed to fail on
   the pre-fix code and pass after.
2. **The activation form was gated by the wrong flag** during the split (it would have shown to a
   technician with NOC rights but no activation right). Caught by reviewing every gate against its card
   heading; the fallback message is already "Menunggu aktivasi oleh NOC/Admin."

**Printing ✅** (client: "on Laporan pages there is a Cetak button, when I click it just
screenshot a whole page"). The print rules did hide the shell, but the browser was still running
the stylesheet from before they existed — the same stale-bundle problem described below. Fixing the
asset caching made them apply, and the printed sheet was then reviewed properly (`@media print`
rules re-applied on screen) and improved:

- The shell is hidden through **both** `no-print` classes and the element selectors, and `.btn` is
  hidden throughout — a button does nothing on paper, and every list row carries one.
- The filter bar is `no-print` on all 14 list pages, and the action column is dropped. The column
  rule is guarded by `@supports selector(:has())` and keyed off the marked header
  (`table:has(th.aksi-col) tbody > tr > td:last-child`); an earlier draft keyed off "the cell holds
  nothing but a button", which also matched data columns like Lokasi and left the header a column
  wider than the rows. Verified aligned at 7 headers / 7 cells.
- **Paper is always light.** A dark-theme session would otherwise print dark cards with black text on
  them. The print block re-declares the light tokens, and `app.js` rebuilds each chart on
  `beforeprint` so the chart colours follow the sheet instead of staying tuned for the dark canvas.
- A print-only header line names the company (from settings, cached briefly) and stamps
  "Dicetak <waktu>" — the sidebar that normally carries the brand is hidden on paper.
- `@page { size: A4; margin: 14mm }`, rows and cards avoid breaking across pages, and `thead`
  repeats on continuation pages.

**M11 tail ✅ — exports, skeletons, and two real bugs.** The milestone's last line item was
"every report reconciles with its source ledger; CSV/print exports". What was missing and is now
in place:

| Report | Screen | CSV |
| :-- | :-- | :-- |
| SO → WO funnel | ✅ | **new** `/reports/funnel.csv` |
| Ticket performance per technician | ✅ | **new** `/reports/technicians.csv` |
| Kasbon outstanding | ✅ | **new** `/reports/kasbon.csv` (every loan, not the screen's top 10) |
| Stock valuation | ✅ | **new** `/reports/inventory.csv` |
| Customers per package | ✅ | **new** `/reports/packages.csv` |
| **Payroll per period** | **new panel** | **new** `/reports/payroll.csv` |
| Customer directory | list | **new** `/customers/export.csv`, filter-aware |
| Ticket register, sales orders | — | already shipped |

The clean-up behind them matters more than the buttons:

- **One predicate per filtered list.** The customer directory's filter used to be written three times
  (list, count, and now export) and had already drifted once — that is how the registration filters
  went missing from the count. It is now a single `customerFilterWhere` const plus
  `customerFilterArgs`, used by all three. The three report aggregates that back both a panel and an
  export are likewise single consts (`funnelQuery`, `technicianQuery`, `payrollPeriodQuery`), so a
  figure on screen and its CSV cannot disagree.
- **A CSV that fails now fails loudly.** Found while testing: `kasbons` has no `start_date` column, so
  `/reports/kasbon.csv` ran a query that errored *after* the header had been written — the operator
  downloaded a header-only file with **HTTP 200**, which reads as "there were no outstanding loans"
  rather than as a bug. New `reportCSV`/`writeCSV` helpers load the rows *first* and only then start
  the response, so the same mistake is a 500 and an error page. Verified by deliberately
  reintroducing the bad column: 500 with `Gagal membuat berkas laporan` on the page and the SQL error
  in the log, then reverted.
- **A schema guard for hand-written SQL.** `internal/web/report_sql_test.go` parses the migrations
  into table → columns and checks every `alias.column` reference in the handler layer's raw SQL. It
  was confirmed to fail on the very column that caused the bug above (`k refers to k.start_date, but
  table kasbons has no column "start_date"`), and to pass once fixed. This is the same idea as
  `TestFormListsMatchMigrations`: the check exists because the mistake is silent.
- **Chart skeletons.** The ApexCharts containers rendered at zero height until the library painted,
  so the card collapsed and then jumped. Each slot now reserves its own chart height
  (`chart-slot min-h-[300px]` etc.) with a shimmer that is cleared (`data-ready`) once the draw
  animation ends, and the shimmer is suppressed under `prefers-reduced-motion`.
- **A stale-bundle bug that has now bitten twice.** Investigating why the skeleton did not appear at
  first showed the browser was still running the *previous* `app.js`/`app.css`. The asset filenames
  are stable, and the session store adds `Cache-Control: no-cache="Set-Cookie"`, which permits
  reuse *without* revalidation — the same reason the density button once appeared "inert". The layout
  now links fingerprinted URLs (`/static/assets/app.js?v=<hash of the build>`), and `staticHandler`
  adds an unqualified `no-cache` beside the store's value so assets must revalidate. Verified: an
  ordinary reload (no manual cache bypass) picks up a new build, and the version changes when the
  bundle does.
- **`gofmt` clean.** Seven hand-written files were not gofmt-formatted (including `web/views/payroll.go`
  with unsorted imports); all are now formatted, so `gofmt -l` is empty across the tree.

RBAC on the new routes was checked the way the others are: `/reports/*` is behind `dash.report.view`
(403 for teknisi/staff/freelance, 200 for owner/hr/cs — exactly who holds it) and
`/customers/export.csv` sits behind `crm.customer.view`, so a technician can export the customer list
but nobody without the permission can.

**Financial period engine ✅** (client: "financial record keeping is 25 → 25, sometimes 1–30 if my
accountant makes a mistake"). `internal/platform/period` is now the single rule for what a financial
period means: **Siklus 25–24** — the company's own books, where the 25th opens a new period so the
24th still belongs to the previous one — or **Bulan kalender** (1st → last day) as the accountant's
fallback. Both modes are switchable on the page, carried in the URL (`period`, `ref`) so a view can
be linked or bookmarked, with previous/next stepping by anchor month. Boundary arithmetic is
unit-tested (9 cases: the 25th/24th edge, early-month dates belonging to the previous period, the
December→January rollover, and February including a leap year).

Applied to **Kas Operasional**, **Keuangan Owner** and the **dashboard cash card** (which had been a
rolling 30 days — now the same period, with the mode toggle and a "Buka kas" link to the matching
cash book). Verified against SQL for both modes on both books: cycle 25 Sep – 24 Okt shows
Rp 2.179.000 in / Rp 3.595.000 out, calendar September shows Rp 18.629.000 / Rp 5.600.000, and the
owner wallet resolves to the same window. **Not applied** to *Tagihan Rutin* (its periods come from
each bill's own billing cycle) or *Laporan* (its figures are point-in-time or all-time) — say the
word if bills should also be listable by financial period.

**Dashboard literal sweep ✅** (client spotted "Pemasukan Rp 142,3 jt / Pengeluaran Rp 98,1 jt" on the
Arus Kas card — seed figures still hard-coded in the template). Those two are now the real 30-day
totals from the cash ledger, verified against SQL (Rp 18,6 jt in, Rp 5,6 jt out); the card's subtitle
and the Absensi panel date are computed instead of naming a fixed day/month, as is the topbar
date-range chip (which had been advertising "1 – 30 Sep 2026" since the demo). A sweep of the
rendered dashboard confirms no seed figure remains. **This corrects an earlier claim in this
document that the dashboard had no fake numbers left — two of them survived that pass.**

**Dashboard layout fix ✅** (client report: two boxes left a blank gap). The KPI row was a 4-column
grid holding six cards, so the second row had two empty slots; it is now three per row (2×3). Also
found and fixed while looking: the *Pemasangan per Bulan* bar chart was still the hard-coded demo
series — it now reads real monthly activations (8 zero bars + one 13 for the demo month, verified
from the rendered SVG) with Indonesian month abbreviations, and the payload gained an
`installValues`/`installLabels` pair alongside the cash-flow series.

**Density switcher ✅** (comfortable/compact, remembered per browser, trims table and card padding — verified live: row padding 14px → 8px). **Stock-card CSV ✅** per item and **opname-variance CSV ✅** per stock take, linked from those pages. **Print pass ✅** (a `@media print` stylesheet hides the sidebar, topbar and `.no-print` controls, forces a white background and avoids breaking cards across pages; *Cetak* buttons on Laporan and Rekap Absensi). **Empty states ✅** (dashboard activity/tickets/bills/low-stock panels and the customer-import history now say so when empty instead of showing blank space). **Mobile pass ✅** (checked at 390×844 on dashboard, work order and attendance: no horizontal overflow outside the intended table scroll wrappers, cards stack, the sidebar collapses to the drawer, and the clock station is usable). **Still to do:** payroll-per-period and funnel report exports beyond the shipped CSVs, and optional skeleton loading. |
| M12 | ⏳ pending | Hardening & go-live. |

**Money rules now in force (M10):**
- **Sales order payments** (DP/cicilan/pelunasan) are booked as cash-in on the operational book in the same transaction, linked to the payment (`ref_type = so_payment`); deleting the payment voids that entry.
- **Salary payments** post to the book the money came from: **Keuangan Owner** by default (`funding_source = owner`), or operational cash when explicitly funded from there. Reversing a payment voids the expense.
- **Bill payments** create one linked cash-out per period; the `(bill, period)` unique key makes a double click harmless, and voiding the cash row releases the period again.
- **Injections** write both sides in one transaction (owner down, company cash up) and link them; voiding either side voids both.
- **Freelance/ticket fees** are settled through the payroll run (as in M5), so they are *not* booked again as operational cash — that would double count. Claims reimbursed through payroll likewise land in Keuangan Owner; if reimbursements should instead come out of Kas Operasional, that is a one-line change in the payroll data source.
- Finance pages are owner-only by default (`fin.cash.*`, `fin.bill.*`, `fin.owner.*` are granted to the owner role; grantable via Peran & Hak Akses).

**Prospect revival (requested after M9):** a parked prospect is no longer a dead end. Re-checking a `prospek` order as **Tercover** returns it to the installation queue and closes the matching lead as `deal` (migration `0014_prospect_deal`), so the order converts without re-typing anything; the audit entry records the revival and the prospect note explains why it closed.

**Other known gaps (not blocking M10):**
- Deactivating a package does not yet hide it from the sales order / work order pickers (`ListPackages` returns every package).
- The **Aset Terpasang** panel on a work order lists devices assigned to the *customer*, not to that job, so a repeat installation also shows the older device.
- Recording material does not offer to register/assign an asset, so a modem/ONT must be attached in a second manual step.
- Coverage is a manual decision. A work order converted from an order inherits the customer's technical record, so an existing customer's upgrade job can already show "Data NOC lengkap" before NOC re-enters anything.
- WhatsApp message bodies live in `cmd/seed/tickets.go` as the single source of truth, guarded by `cmd/seed/templates_test.go` (every `{{placeholder}}` must be documented in `internal/modules/notify` and must render clean).

**Phase 2 backlog (post-go-live, in suggested order):**
1. Customer billing module (§5.11) — 6–8 d
2. Platform-admin tenant management UI + subdomain routing — 5–7 d
3. Object storage driver (S3/R2) for uploads — 2–3 d
4. TOTP 2FA for owner/superadmin — 2–3 d
5. Automated coverage check (Mikrotik/RADIUS `CoverageChecker` implementation) — 3–5 d
6. Payslip WA delivery (template + toggle) — 1 d

### M0 — Foundation (6–9 d)
Repo skeleton (§4); docker-compose Postgres 16; `.env.example` + validated config; golang-migrate wired into `make`; sqlc config + sample queries; chi server with request-ID/logging/recovery + `/healthz`; **`tenants` table, `erp_app` DB role, RLS pattern established on the first tables, `tenant.WithTenant` helper, and the CI check that every tenant table has RLS**; templ layout (sidebar, topbar, content), Tailwind tokens, dark/light toggle, flash/toast, pagination helper, 404/500/403 pages; Vite + `go:embed` manifest helper + dev HMR; `make dev/test/build`; GitHub Actions.
**Acceptance:** `make dev` shows the styled shell with working theme toggle; a placeholder page renders through the real layout; RLS check passes; CI green.

### M1 — Identity, RBAC & Settings (8–10 d)
Login/logout, sessions + CSRF, Argon2id, lockout; users CRUD; roles & permissions matrix; **per-user permission overrides** (the freelance mechanism); authz middleware + nav filtering; audit service + viewer; settings pages (company, numbering, geofence, approval chains, payroll rules `hr.payroll.settings` for owner/admin/HR, attendance rules, WA config); tenant provisioning + seed with the six roles and default permissions; profile + password change.
**Acceptance:** each seeded role sees exactly its permitted menu/routes (matrix test); a roleless user with granted pages (freelance case) works; 403 (not 500) on unauthorized access; critical writes appear in the audit log with before/after; cross-tenant reads return nothing (RLS test).

### M2 — HR core (5–7 d)
Employees CRUD (optional user link), positions/departments, shifts + assignment, employee profile, self-service shell, status lifecycle, export.
**Acceptance:** HR creates an employee with shift and salary; an employee login sees only their own self-service data.

### M3 — Attendance (9–12 d)
Clock-in/out with **mandatory selfie** (camera + compression) and geolocation; geofence evaluation (stored distance/accuracy, reject-or-flag per settings); late calculation from shift + grace; **offline PWA** for technician/freelance roles (service worker + IndexedDB queue, sync on reconnect, captured_at vs received_at, anomaly flags, HR review queue); attendance history (self) + HR recap (daily matrix, monthly per employee); corrections with approval + audit; export.
**Acceptance:** selfie required before submit; inside/outside radius behaves per settings; a queued offline clock-in syncs correctly after reconnect and is visibly flagged; HR correction is audited.

### M4 — Requests & approvals (7–9 d)
Approval engine (flows, snapshots, callbacks, notifications); leave with balance; claims with receipt upload; kasbon with installment schedule generation; approver inbox; requester history; WA/in-app notifications on submit/decision.
**Acceptance:** kasbon submitted by staff routes HR → Owner; approval generates the exact schedule; rejection requires a note; every transition visible in timeline + audit.

### M5 — Payroll (10–12 d)
Payroll component builder seeded with Gaji Pokok, PPh (%), BPJS (%), Tunj. Jabatan, Tunj. Luar Kota, Tunj. Transport, Tunj. Prestasi, Tunj. Asuransi, Tunj. Pendidikan — types, percentage bases, and rates editable; per-employee assignment; payroll run wizard (month → preview with warnings → finalize); flat late fine + absence divisor (22/26) settings; due kasbon installments; approved claims; freelance fees; manual adjustments; payslip view/print/download as printable HTML **and PDF** (batch for HR, self-service for staff); payroll summary export; optional auto-post of payroll total to cash.
**Acceptance:** recomputing a finalized month is blocked; kasbon installments flip to `deducted` exactly once; flat fine applied per late occurrence; percentage components compute from their configured base; THP math unit-tested (zero attendance, mid-period join, multiple kasbons); PDF matches the HTML template; only owner/admin/HR can edit payroll settings.

### M6 — Customers & packages (6–8 d)
Customer CRUD (admin + technical sections), shareloc with **"Open in Google Maps" link**, house photo + full-screen preview, status badges, search + autocomplete endpoint, packages master, CSV import with dry-run preview and per-row errors, prospects list, **manual coverage flag + note + who/when**.
**Acceptance:** 500-row CSV imports cleanly with an error report and no partial garbage; autocomplete < 200 ms on seed data; coverage decision recorded with user + timestamp; technical fields respect the permission (granted to all roles by default).

### M7 — Inventory & assets (8–10 d)
Items/categories/units CRUD; stock in/out with references; stock card report; stock opname with variance + approval-driven adjustment; low-stock alert; assets registry (photos, condition aktif/rusak/hilang), assignment to customer/WO, return flow, full movement history.
**Acceptance:** stock quantity always equals sum of movements (consistency test); concurrent stock-out cannot go below zero; an asset shows every customer it has been installed at.

### M8 — Ticketing & WhatsApp / Evolution API v2 (8–10 d)
Ticket CRUD with customer autocomplete; timeline; technician claim → in_progress → done (mobile-friendly, photos); **Evolution API v2 client** (sendText/sendMedia, group + personal targets, per-template `target_mode`, connection-state check, delivery logging, apikey header); template editor with placeholders, live preview, target selection; outbox worker with retry + logs page; events wired: ticket created → technician group, claimed → requester/group, done → completion message; optional per-ticket fee (feeds freelance payout).
**Acceptance:** the PRD §7.1 flow works end-to-end on a phone; messages arrive in the configured groups and/or personal numbers per template setting; a failed send retries and is visible in the log; queued notifications survive a network drop.

### M9 — Sales orders → work orders (8–10 d)
SO for new/existing customers (autocomplete), payment types (DP/tunai/tempo/installment) with payment records + proof; manual coverage decision (Google Maps check) → prospek branch or conversion to customer + WO; WO with technician assignment, install notes, materials used (stock out + asset assignment), photos; NOC fields (IP, PPPoE, router) + test/activation; WA notifications; statuses per PRD.
**Acceptance:** the PRD §7.4 flow runs start to finish including the not-covered branch; conversion is idempotent (no duplicate customer/WO); activation sets customer `aktif` and records who/when.

### M10 — Finance (8–10 d)
Operational cash book (daily in/out, categories, proof upload, void-with-audit); balances (today, month, running); recurring bills + reminders (dashboard + WA at H-3 and due date); bill payment linked to a cash transaction; owner finance (private): income/expense, injection with **atomic** petty-cash/cash-in sync, owner balance; monthly ApexCharts on both pages; category breakdown.
**Acceptance:** injection creates exactly one linked cash-in in the same transaction; voiding either side voids both; charts reconcile with ledger sums; only `fin.owner.*` holders open owner pages.

### M11 — Dashboard, reports & polish (8–10 d)
KPI dashboard per design doc (cards above the fold, main cash-flow chart, secondary panel: recent activity, upcoming bills, low stock, open tickets; role-aware landing: HR → attendance, technician → their tickets); reports: cash flow, payroll per period, attendance recap, stock card, opname variance, ticket stats (per technician, response/finish times), SO/WO funnel, kasbon outstanding, customer export; CSV/print exports; density switcher; skeletons; responsive pass; empty/error states everywhere.
**Acceptance:** every report reconciles with its source ledger on seed data; dashboard < 1.5 s on seed data; no horizontal scroll at 1440px; all lists paginate.

### M12 — Hardening & go-live (6–8 d)
Security pass (authz on every route, upload validation, rate limits, sensitive masking); **RLS + tenant isolation test suite** (cross-tenant access must fail everywhere; RLS coverage check green); permission matrix tests; load smoke test; index review; nightly `pg_dump` + **tested restore drill**; production Dockerfile (incl. Chromium for PDF) + reverse proxy/TLS on the company server; deployment runbook; client data import (customers, assets, employees); UAT; admin handbook + handover.
**Acceptance:** restore verified on a clean machine; tenant isolation suite green; the owner can operate the system unaided after one training session.

**Definition of Done (every milestone):** migration + seed + RLS policy updated; RBAC enforced on new routes; audit entries for critical writes; unit tests for business math; responsive + dark/light checked; pagination + empty states; docs updated.

---

## 9. Testing & QA

- **Unit tests:** payroll math (flat fines, absence, percentage components, kasbon, THP), approval transitions, geofence distance, offline-anomaly detection, numbering, bill recurrence, IDR/date formatting, permission resolver (roles + grants − denies).
- **Integration tests** (throwaway Postgres via testcontainers, CI): handler → service → DB for each module's critical path; CSV import fixtures; SO → WO idempotency; injection atomicity (rollback test); stock consistency query.
- **RLS / tenant isolation suite (critical for the SaaS path):** a CI check that every tenant-scoped table has RLS enabled with a policy; app-level probes where tenant A requests tenant B's IDs on every list/show/update endpoint (expect 404/403/empty); a raw-query test proving the `erp_app` role cannot read rows without `app.tenant_id` set.
- **Fake Evolution API v2 server** implementing the provider contract (plus recorded real responses) so outbox/retry/template rendering are tested without a live instance.
- **Offline PWA test:** queue entries while "offline", reconnect, assert exact-once sync and correct flags.
- **E2E smoke (optional, Playwright):** login → clock-in (selfie) → ticket lifecycle → SO/WO activation → payroll run + PDF → injection.
- **Manual QA per milestone:** role-by-role walkthrough (six seeded roles + a freelance user with custom pages), mobile viewport for attendance/tickets, dark/light, print + PDF output.

---

## 10. Deployment & operations (own server)

- **Dev:** `docker compose up -d db` + `make dev` (templ watch, Vite dev server, `air`).
- **Prod (company server):** Docker Compose stack — `app` (distroless Go binary, assets embedded, **Chromium layer for PDF generation**), `postgres` 16, `caddy`/`nginx` (TLS + reverse proxy), Evolution API v2 (existing instance or composed here — configured via env: base URL, instance name, API key). DB roles: owner for migrations, `erp_app` (RLS-constrained) for the application. Nightly `pg_dump --format=custom` to a second disk + weekly offsite copy; uploads backed up with the same cadence. `/healthz` for uptime checks. Single instance (the in-process worker/cron assumes it).
- **WhatsApp:** pairing/re-pairing happens in Evolution's own manager; the ERP shows connection state and links there. The Admin/NOC sender number must stay active; group IDs are configured in Settings.
- **Observability:** structured JSON logs with request IDs, slow-query logging, Settings health panel (last outbox run, Evolution connection state, last backup, disk usage). Optional Sentry hook for panics.
- **Server hardening:** firewall (only 80/443 public), SSH keys only, automatic security updates, Postgres not exposed, restart policies, UPS note for a single on-prem box.

---

## 11. Risks

| Risk | Impact | Mitigation |
| :-- | :-- | :-- |
| RLS gaps (a table without a policy, or the app connecting as owner and bypassing it) | Severe (cross-tenant leak) | `FORCE ROW LEVEL SECURITY` + non-owner `erp_app` role + CI check over `pg_class`/`pg_policies` + isolation test suite; single tenant in production initially so blast radius is zero |
| Evolution API is an unofficial WhatsApp integration (Baileys) — number-ban risk | High (notifications are core) | Client already operates it on v2; dedicated Admin/NOC number; `notif.Provider` keeps it swappable; delivery logging to detect degradation |
| Offline attendance trust (device clock manipulation, stale selfie, spoofed GPS) | Trust in HR data | Selfie required, captured_at vs received_at recorded, anomaly flags + HR review queue, geolocation accuracy stored, corrections audited |
| Payroll rates (PPh/BPJS percentages and bases) wrong or changing | Payroll errors | Everything is configuration (rate + base + earning/deduction type) editable by owner/admin/HR; unit tests cover the computation; rates confirmed with HR before first live run |
| Scope is large for a small team | Delivery | Strict milestone order, vertical slices, DoD per milestone, billing/Phase-2 items explicitly deferred |
| On-prem single server = single point of failure | Availability | Tested restore drill, offsite copy, documented rebuild runbook; single-container app is fast to recover |
| PDF generation needs Chromium in the container | Ops complexity | Small image layer/`chrome-headless-shell`; printable HTML always works as fallback |
| Local disk image growth (selfies, photos, proofs, PDFs) | Ops | Downscale + thumbnails from day one; storage interface ready for R2/S3 (Phase 2); disk monitoring in the health panel |

---

## 12. Details still needed (not blocking M0–M2; needed by the noted milestone)

1. **Evolution API instance details** (M8): base URL, instance name, API key, the technician group ID(s), and the Admin/NOC personal number.
2. **Payroll rates** (M5): PPh and BPJS percentages, their percentage base (% of Gaji Pokok or of gross), and whether they are earnings or deductions on the payslip; the flat late-fine amount; the absence divisor choice (22 or 26).
3. **Payslip archive** (M5): keep generated PDFs in storage for HR archive, or generate on demand only?
4. **SaaS rollout model** (later): shared database + shared schema with `tenant_id` + RLS (planned) — confirmed direction; revisit only if separate databases per tenant are ever required.

---

## 13. Revision R1 — change request before M11 (30 Sep 2026)

Seven changes requested after M10, before starting M11. Two of them are behavioural,
one is a UI capability, three are timestamp/ordering fixes, and the last one
(pagination) touches nearly every list in the app, so it is treated as its own
track and rolled out in batches.

### R1.1 — Every user may submit; approval stays with HR, Superadmin and Owner — ✅ done 30 Sep 2026

**Built:** permission `hr.request.submit` added and granted to **every** role by a
baseline grant in the seed (`grantBaselinePermissions`, applied on each run so it also
reaches roles configured earlier); the requests routes accept submit *or* the older
`hr.request.view` via a new `RequireAny` middleware, and the sidebar uses the new key.
`requireEmployee` now auto-creates a minimal employee record on first submission
(`hr.EnsureEmployeeForUser`, flagged "Dibuat otomatis … mohon dilengkapi HR"), and the
requests page always renders the three submission forms — with an informational card
when there is no record yet and an "incomplete record" card when it was auto-created.
`requests.ApproverRoles()` (hr_admin, owner) plus `ValidateFlows` now refuse a chain that
names any other role or has no level, surfaced in Settings (templates_test-style unit
tests in `internal/modules/requests/flows_test.go`).

**Verified:** all six seeded roles open `/requests` and its forms; Admin/CS, technician
and freelance get 403 on `/requests/approvals` while HR sees the inbox; a brand-new
account (created through the UI, so no employee record) submitted leave successfully and
HR saw it in the approval queue; a chain naming `technician` was refused with the role
named in the message.

**Today:** all six demo users happen to have an employee record, so submissions
work, but two things block the request as stated. The permission `hr.request.view`
is granted to `hr_admin`, `staff` only — a technician, freelance, or Admin/CS user
never sees the Pengajuan menu. And `LeaveCreate/ClaimCreate/KasbonCreate` all call
`requireEmployee`, so a user without an employee record is turned away with "Akun
Anda belum terhubung ke data karyawan".

**Change:**
1. Split the intent into two permissions so the wording matches the rule:
   `hr.request.submit` (create + view own) and `hr.request.manage` (approve, unchanged).
   Grant `hr.request.submit` to **every** role in the seed (owner, hr_admin,
   admin_cs, technician, staff, freelance) and keep it grantable per user as today.
   `hr.request.view` stays as the alias used by existing grants so nothing breaks.
2. Auto-provision: a user with no employee record who submits gets a minimal
   employee row created on the spot (employee number from the sequence, name from
   their account, no position/shift, flagged `incomplete` in the profile) and HR sees
   it in the employee list to complete. Submitting never dead-ends.
3. Approvals unchanged in behaviour and now guarded: only `hr_admin` and `owner`
   may appear in an approval chain (`levels` validation on save in Settings, plus the
   existing `eligible()` check at decision time). Owner keeps the documented
   override at any level. A request can never be routed to admin_cs/staff/technician.

**Verification:** each seeded role can open `/requests` and submit all three types;
a user without an employee record can still submit (record appears for HR); a chain
containing a non-approver role is rejected on save; Admin/CS still cannot decide.

#### R1.1a — follow-up: proof on claims, and the two-step kasbon chain — ✅ done 30 Sep 2026

- **Claim submissions require proof** (foto/PDF): the form marks the field required and
  `ClaimCreate` refuses a submission whose attachment is missing ("Bukti pengeluaran wajib
  dilampirkan"), so HR never receives an unverifiable claim.
- **Cash loans close with Superadmin/Owner**: `requests.FinalApprover(TypeKasbon) = "owner"`
  is now enforced by `ValidateFlows`, so a kasbon chain that stops at HR is refused when
  saved in Settings. Defaults stay HR → Owner (a claim still needs only HR).
- Approval chains are **snapshotted onto each request at submission** (existing design), so
  the rule applies to new requests; requests created earlier keep the chain they were
  submitted under.

**Verified:** a claim without a receipt was refused and nothing was created, while the same
claim with a JPEG attached was accepted; a chain of `{hr_admin}` for kasbon was refused with
"persetujuan akhir" in the message; Oscar's cash loan (Rp 2.000.000, 4 bulan) was approved by
HR at level 1 (stayed `pending`, level 2), then approved by the owner — `approval_actions`
shows `submitted → HR approve → owner approve` and the kasbon became `active`.

#### R1.1b — final approval routing (decided 30 Sep 2026) — ✅ done

**Decision (confirmed with the client):** every submission — cuti, klaim, kasbon — must end
with a **Superadmin/Owner approval**; nothing is closed on HR's word alone. HR is the first
step by default (HR → Owner), a type may be configured as **Owner-only** so HR is skipped
entirely, and the **Owner may approve directly at the first step** without waiting for HR.

**Enforced in code:** `FinalApprover(type)` returns `owner` for all three types and
`ValidateFlows` refuses a chain that ends at HR; a chain placing the owner anywhere but last
is refused as unreachable; `eligible()` keeps accepting the owner at any level, and an owner
approval is now **final** — it closes the request and runs its side effects (leave marking,
kasbon activation) instead of advancing to another level. The approval trail records the
shortcut explicitly ("Disetujui langsung oleh Owner (melewati tahap HR)"). Default chains in
`DefaultFlows()` and the seed are HR → Owner for all three types.

**Bug caught by this change:** before it, an owner approving at step 1 merely pushed the
request to step 2, so a claim sat pending waiting for a *second* owner approval. Fixed in
`engine.Approve` (`final = … || isOwner(...)`).

**Verified:** a chain ending at HR was refused, an Owner-only chain was accepted, and a chain
with the owner before HR was refused. Owner approving a claim at step 1 closed it as
`approved` (level 1). Owner approving Nina's kasbon (Rp 1.200.000, 4 bulan) at step 1 closed
the request and activated the loan with 4 installments generated. HR approving a leave moved
it to level 2 and left it `pending` for the owner.

### R1.2 — Sales order: payments optional + registration marker — ✅ done 30 Sep 2026

**Built (migration `0016_so_registration`, additive):** `sales_orders.payment_type` gains
`none` ("Tanpa pembayaran di muka", default for new orders) so an order declares no payment
arrangement at all; `sales_orders.with_registration` + `registration_fee` carry the signup
marker and its fee; `customers.with_registration` puts the marker on the client, set from the
order at conversion and editable on the customer form. The order form has a registration
switch with a fee field, "Tanpa pembayaran di muka" is a real choice in the payment type, and
the payments panel on the order detail is titled "(opsional)". The client list shows the
marker as a badge and filters on it (`/customers?registration=yes|no`), and the order list
shows the marker summary ("Registrasi Rp 150.000" / "Tanpa registrasi").

**Carry rule** (`sales.RegistrationCarry`, unit-tested): the client's marker is a one-way OR —
once a client has registered, a later order without a signup fee never erases it. Clearing it
is a deliberate edit on the customer form.

**Bug caught while verifying:** `orderInputFromForm` validated `payment_type` against a
hard-coded list that still held only the four old values, so choosing "Tanpa pembayaran di
muka" silently fell back to `tunai` — the order looked paid-by-cash when the user had chosen
no payment. Fixed, and the fallback is now `none` so a missing field can never invent a
payment type.

**Verified:** an order with registration + fee + no payment type saved as
`payment_type = none, with_registration = t, registration_fee = 175000` and showed the badge
"Registrasi Rp 175.000"; converting it created client `CUST-000015` with the marker set; a
registered client's later order without registration (`CV Berkah Jaya`) converted while the
client stayed registered; a previously unregistered client (`Dedi Kurniawan`) ordering with
registration flipped to registered; a plain client stayed unregistered; and
`/customers?registration=yes|no` lists exactly the right clients.

**Today:** `sales_orders.payment_type` must be one of `dp|tunai|tempo|installment`,
so every order is forced to declare a payment arrangement even when the client pays
nothing up front.

**Change (migration `0016_so_registration`):**
- `payment_type` gains `none` ("Tanpa pembayaran di muka"), and the column becomes
  nullable-tolerant (default `none` for new orders). Payment stays optional at both
  ends: no payment type and no DP is a valid order; the payment panel on the detail
  page becomes "Pembayaran (opsional)".
- `sales_orders.with_registration boolean NOT NULL DEFAULT false` plus
  `registration_fee numeric(14,2) NOT NULL DEFAULT 0` — the client either pays a
  registration fee up front or does not.
- `customers.with_registration boolean NOT NULL DEFAULT false`, carried from the
  order at conversion the same way the coverage decision is; visible as a badge on
  the customer list/detail and filterable ("Registrasi" / "Tanpa registrasi").
- UI: a "Registrasi" toggle with the fee field beside the payment block; a badge on
  the order list, order detail, customer list and customer detail; the DP/registration
  payment is then recorded as an ordinary payment line when money actually arrives.

**Verification:** an order with no payment type and no DP saves and converts; an
order with registration + fee shows the marker on order and customer; the customer
filter finds both groups.

#### R1.2a — "has the registration been paid?" indicator (30 Sep 2026) — ✅ done

**Requested:** an indicator for clients who have paid their registration.

**Built (migration `0017_registration_payment`):** the signup fee gets its own payment kind,
`so_payments.kind = 'registration'` (the payment form offers "Registrasi" beside DP/Cicilan/
Pelunasan). The indicator is **derived from those payments, never stored**: three states —
*Tanpa registrasi*, *Registrasi belum dibayar* (warning), *Registrasi lunas* (success, with the
amount and date). The rule lives in one place, `sales.RegistrationState` (order level) and
`sales.CustomerRegistrationState` (client level, which keeps the client unpaid while any of
their orders still carries an unsettled fee). Both the order list/detail and the customer
list/detail use it, so they cannot disagree, and the customer list gained a
*Pembayaran registrasi* filter (`/customers?registration_paid=yes|no`, combinable with the
existing registration filter).

**Two bugs of the same class, both caught by verification:** `orderInputFromForm` and
`SalesOrderPayment` each validated the submitted value against a hard-coded list that did not
include the new value (`none` for payment type, `registration` for payment kind), so the value
was **silently replaced by the handler's fallback** — an order with no payment recorded as
`tunai`, and a registration payment stored as `dp`. Both lists now come from
`sales.PaymentTypes()` / `sales.PaymentKinds()`, which the views also loop over, and
`TestFormListsMatchMigrations` parses the migration SQL to prove the form lists and the
database CHECK constraints contain exactly the same values.

**Verified:** an order with a Rp 175.000 fee read *belum dibayar*; a Rp 100.000 payment left it
*belum dibayar*; topping it up to the fee flipped order and client to *lunas* with the date;
deleting a payment flipped both back to *belum dibayar* (proving the indicator is derived — no
`registration_paid` column exists); and the filters partition the clients correctly.

#### R1.2b — paying the registration from the work order page (30 Sep 2026) — ✅ done

**Asked:** "if SO is already converted to WO, how can I pay the registration payment?
Because registration payment is usually made after installation is done."

**Answer then:** the payment panel on the sales order detail stays open after conversion, so it
was possible — but the operator is standing on the work order when the job finishes.

**Built (no migration):** the work order detail page gained a **Pembayaran Instalasi** card for
every job that has a linked sales order. It shows the order's total / paid / remaining, warns
when a registration fee is still open, and posts to the same `/sales-orders/{id}/payments`
endpoint, so the cash book, the ledger link and the registration indicator all behave exactly as
they do from the order page. The form defaults to the *Registrasi* kind with the fee
pre-filled, and the payment list for that order is shown inline. Posting from the job returns to
the job: a hidden `redirect` field is honoured only when it points at `/work-orders/…`
(otherwise the sales order), which keeps a crafted form from redirecting off-site. Recording
money stays behind `sls.order.manage`, not the job permission, so a technician still cannot
book payments.

**Consistency fix found while verifying:** the client's registration marker was only copied at
conversion, so an order marked as a registration *afterwards* left the client record saying
"no registration" while its order (and now a payment) said the opposite — the client indicator
reads the client record, so the two disagreed. Migration `0018_backfill_registration` heals that
once for existing data (`with_registration = true` where any non-cancelled order says so), and
the seed now keeps its own demo data in step.

**Verified:** from the job page the panel shows the totals, warns about the open Rp 150.000 fee,
pre-fills the amount, takes the payment, returns to the job, and the panel then reads
*Registrasi lunas* with the payment in the job's list; the client flipped to
"registered + paid" and left the unpaid filter; an off-site `redirect` value was ignored.

### R1.3 — Work order: assign several technicians at once — ✅ done 30 Sep 2026

**Built (no migration — `wo_technicians` was already many-to-many):** the "Jadwal & Teknisi"
card on a job now has a checkbox list of technicians and one **Simpan Tim** button that sets the
whole crew in a single save (`sales.SyncTechnicians`), so a two-person installation is one
action instead of two. The crew is listed as chips, each with a small ✕ that releases that one
person, and the timeline records the change in words ("Tim teknisi diperbarui — ditambah: … ·
dilepas: …") from a single log entry. An unchanged save writes no log entry and no audit row.
Technician ids are loaded for the tick state (the display list of names is not guaranteed to
share an order with the id list, so chips are built from the user list instead of pairing two
arrays).

**Verified:** two technicians saved in one submit; adding a third kept the existing two;
unticking one released exactly that one; an unchanged save added no timeline entry; the crew
renders as chips with working ✕ shortcuts; 15 `<form>` open tags balance 15 closes and the chip
forms are separate from the editor; and every other card on the page still renders.

**Process note:** reordering two blocks in this template with a line-based script mangled the
file (a duplicated nested form, an empty card, a lost closing tag), and two successive
`templ generate | tail` runs hid the failure so a stale binary reported success. Recovered by
rebuilding both regions from scratch and checking structure explicitly; the lesson is to run
templ without piping through `tail` so its exit status is not masked.



**Today:** the data model is already many-to-many (`wo_technicians`), but the form
takes one technician per click, so putting a two-person crew on a job means two
round-trips and the assigned set is not visible as a set.

**Change (no migration):** replace the single select with a checkbox list of
technicians (active users, searchable when the list is long) showing who is already
assigned, and one **Simpan Tim** submit that syncs the whole set — add the missing,
remove the unchecked, keep the rest — in a single store call
`SyncTechnicians(ctx, tenantID, woID, userIDs, actor)`. Keep per-technician
"Lepas" as a one-click shortcut, render the crew as chips at the top of the job, and
keep the existing `Hanya tugas saya` filter and the WhatsApp message listing every
name.

**Verification:** assign two technicians in one submit; remove one; the job timeline
records both actions; the `wo_created` message lists both names.

#### R1.7a — login landing page (30 Sep 2026) — ✅ done

**Found by the full regression sweep:** the freelance role has no `dash.dashboard.view`, but login
(and the `/` route, and the post-password-change redirect) sent everybody to `/dashboard`, so a
freelance user hit a 403 the moment they signed in. They could still reach their pages from the
sidebar, but the first screen after login was an error.

**Built:** `landingPath(authz.Set)` walks the sidebar order and returns the first destination the
user's permissions allow (falling back to `/profile`); login, `/`, and the password-change redirect
use it.

**Verified:** owner/hr/cs/teknisi/staff still land on `/dashboard`; **freelance lands on
`/attendance`** instead of a 403.

#### R1.3a — crew picker limited to field roles (30 Sep 2026) — ✅ done

**Asked:** "there is too many list on Penugasan Teknisi, I want only Teknisi that appear on that."

**Built:** the crew picker now lists only users holding a **field role** (`technician` or
`freelance`, the two roles that do installation and repair work per the PRD) — HR, Admin/CS,
office staff and the owner no longer appear. The card says so in a caption ("Hanya teknisi dan
freelance yang bisa ditugaskan"), and the picker also gained a safety net: any assignee whose
role changed *after* they were put on the job is preserved through a hidden field when the team
is saved, and called out in the card ("Tetap ditugaskan (di luar daftar teknisi): …"), because
`SyncTechnicians` replaces the whole set and would otherwise silently drop them.

**Verified:** the picker offers exactly `Andi Saputra (@teknisi)` and `Joko Susilo (@freelance)`;
the owner, HR, Admin/CS and staff are absent; the caption renders; and after assigning the owner
(off-list) to a job, saving the visible team kept him on the job
(`Andi, Budi, Rizky → Andi, Budi, Joko, Rizky`).

### R1.4 — Operational cash: timestamp column, newest first — ✅ done 30 Sep 2026

**Today:** the ledger stores `trx_date` (a date) and `created_at` (a timestamp) but
only shows the date and orders by `trx_date DESC, id DESC`, so a batch of same-day
entries is ordered by id — effectively insertion order, not "newest timestamp".

**Change (no migration — `created_at` already exists and is immutable):** add a
**Dicatat** column showing the entry timestamp (`30 Sep 2026 15:04`) next to the
business date, and order the table by `created_at DESC, id DESC`. `trx_date` keeps
its meaning for reporting, filters and the CSV export.

*Alternative available on request:* an editable `trx_at` (date + time the money
actually moved) instead of the entry timestamp. Default is the entry timestamp
because it cannot be back-dated by accident; say the word and I will switch it.

### R1.5 — Recurring bills: payment history newest first by timestamp — ✅ done 30 Sep 2026

**Change (no migration):** the history table shows the payment timestamp
(`created_at`, which is when it was recorded — `paid_at` remains the business date)
and orders by `created_at DESC, id DESC`. Today it orders by `paid_at DESC, id DESC`,
which only looks wrong for several payments entered on the same day.

### R1.6 — Owner wallet: newest first by timestamp — ✅ done 30 Sep 2026

**Change (no migration):** the owner table shows the recording timestamp and orders
by `created_at DESC, id DESC`, same rule as R1.4/R1.5. The injection keeps its
linked-cash row visible with the timestamp beside it.

**Built (no migration — `created_at` already existed on all three tables):** the operational
cash book, the bill payment history and the owner wallet each gained a **Dicatat** column showing
the recording timestamp (`30 Sep 2026 13:07`) beside the business date, and each list is now
ordered `created_at DESC, id DESC` instead of by the business date. That means a back-dated entry
appears at the top — the table reads as a journal of what was recorded, which is what the request
asked for, while `trx_date` / `paid_at` keep their meaning for reporting, the balance cards,
filters and the CSV export.

**Verified:** a cash entry dated today then a *back-dated* entry recorded after it — the back-dated
one renders first (the old ordering would have shown the opposite), and the timestamp includes the
time; the bill payment history lists the newest recorded payment first with non-increasing
timestamps; the owner wallet behaves the same; all three tables show the Dicatat column. Test rows
were removed afterwards.

**Follow-up (same day):** the separate *Tanggal* column was dropped from all three tables at the
client's request, because the recorded timestamp already carries a date. The business date is no
longer a column but is still surfaced where it matters: an entry whose transaction date differs
from the day it was recorded shows a small note next to its description ("tanggal transaksi
02 Sep 2026" in the cash book and the owner wallet, "dibayar 05 Jul 2026" in the bill history), so
a back-dated entry cannot be mistaken for one made that day. The bill history keeps its *Periode*
column, so the billed month is still visible.

**Verified:** the *Tanggal* header is gone and *Dicatat* present on all three pages; a back-dated
cash entry shows the note while a same-day entry does not; a bill payment made on another day
shows "dibayar 05 Jul 2026". Test rows removed afterwards.

To keep the cash table readable after the column was removed, Masuk/Keluar were merged into a
single signed **Nominal** column (green `+`, red `−`, matching the owner wallet) and the source
badge uses a compact label ("Sales Order" instead of "Pembayaran Sales Order"), so the table fits
its card without horizontal scrolling and the description stays on one line.

### R1.7 — Pagination on every table — 🔄 in progress (batch 1 of 3 done, 30 Sep 2026)

**Batch 1 (operations) — ✅ done:** `internal/platform/pagination` (page model with clamped
`page`/`per_page`, `Offset/Limit`, `Pages/From/To`, a windowed page list, and link builders that
copy the live query so filters survive paging — unit-tested) plus a shared `Pager` component
("Menampilkan 1–25 dari 137", page-size selector 25/50/100, prev/next, windowed numbers with
ellipses). Wired into **sales orders, work orders, tickets and customers**, each with a companion
`Count…` query that mirrors its list filter exactly.

This also fixed two latent bugs found while wiring it: the customer list's hand-rolled pager
rebuilt links from only four of its six filters (so the registration filters were dropped when
paging), and `CountCustomers` ignored the registration filters entirely, so the pager advertised
the wrong number of pages under a filter.

**Verified:** for sales orders, work orders and tickets — the pager renders, page 2 shows
different rows than page 1, a `per_page=100` request shows everything, the filtered total is
smaller than the unfiltered one, and the navigable links keep the filter. For customers: page
1/2/3 partition 18 rows, a page past the end clamps to the last page (`page=99` still shows rows),
`per_page=100` lists all 18, and a page link keeps `registration=yes` plus the page size; the
registration filters narrow the count (4 registered+paid, 6 registered-unpaid, 10 plain).

**Requested follow-up (same day):** page sizes changed to **15 / 30 / 50** (default 15) across every
paginated list, and pagination applied to the three finance tables — **Kas Operasional**,
**Riwayat Pembayaran** on Tagihan Rutin, and **Keuangan Owner** — each with a mirroring count
(`CountCash`, `CountBillPayments`, `CountOwner`) and a `Pager` footer. The fixed `Limit: 300`
those lists used to carry was removed, since the pager now supplies the limit.

**Verified:** on the cash book the default page is 1–15 of 20 and page 2 is 16–20, the pager offers
exactly 15/30/50, a `ref_type=so_payment` filter survives a page change and narrows the count
(11 of 20); the owner wallet and the bill payment history render the pager with the same sizes;
and every paginated list (customers, sales orders, work orders, tickets, cash, bills, owner)
defaults to 15 rows with the 15/30/50 selector.

**Batch 2 (HR & stock) — ✅ done:** employees, attendance recap, inventory items, stock movements,
stock opname and assets all page now, each with a mirroring count (`CountEmployees`, `CountRecap`,
`CountItems`, `CountMovements`, `CountOpnames`, `CountAssets`). The attendance recap's hard-coded
`LIMIT 500` and the item list's unbounded query are gone.

One hazard had to be closed while doing this: several of these lists are also used by *unpaged*
callers — the employee CSV export, the item pickers on the work-order and inventory forms, the
asset dropdown, the material dropdown — and `LIMIT 0` would have silently returned nothing. An
unset limit now means "no limit" (`LIMIT CASE WHEN $n > 0 THEN $n ELSE NULL END`), so those callers
keep working; verified by exporting the employee CSV and loading the pickers after the change.

**Batch 3 (system) — ❌ DROPPED BY THE CLIENT (30 Sep 2026). Not planned.** The remaining six
pages (payroll runs, self-service payslips, users, WhatsApp log, customer imports, audit log) do not
get pagination. Their stores keep `limit, offset` and their `Count…` helpers if it is ever revisited.

**Resolved 30 Sep 2026 — the template damage is repaired.** The three truncated files were rebuilt
from the last-good generated Go and generate, build and render again:

| File | State now |
| :-- | :-- |
| `web/views/payroll.templ` | ✅ restored (635 lines) — runs list, run detail, components and assignments, self-service payslips, payslip document, batch document, payslip sheet |
| `web/views/wa_panel.templ` | ✅ restored (137 lines) — tabs, gateway, templates, delivery log |
| `web/views/customer_import.templ` | ✅ restored (88 lines) — upload form and import history, preview |
| `web/views/users.templ` | ✅ verified — the hand-written `UserDetailPage` renders and the list pager works |

**How the rebuild works (reuse this method).** The generated Go is a faithful record of the
template: literal text goes through `templruntime.WriteString`, expressions through
`templ.JoinStringErrs` / `templ.ResolveAttributeValue` / `templ.JoinURLErrs`, components through
`.Render`. A converter walks the component bodies and re-emits templ source, recovering the
interpolations, `@component` calls, `if`/`for` structure, attribute values (the quotes templ emits
around an interpolated attribute are dropped again), `{ attrs... }` spreads and `templ.CSSClasses`.
It regenerates each file whole — no line-range rewriting — and the result is formatted afterwards.
The tool is kept at `tools/templrecover/` (`recover.py` rebuilds, `compare.py` proves the markup
stream is unchanged), with the details in its README.
Two details matter: templ needs a line break after an `@component` (otherwise the parser swallows the
following word into the expression), and a newline inside a text node renders as one space, so a line
break at a control-flow boundary must drop one space from the preceding text.

**Equivalence is proven, not assumed.** The rebuilt sources were regenerated and the ordered markup
stream — every literal, interpolation, component render and control-flow condition — was diffed
against the last-good generated Go: **identical — payroll 553 items, WhatsApp 184, imports 112.**
The restored pages therefore render exactly what the last working build rendered.

**Verification (30 Sep 2026):** `templ generate` reports **0 errors**; `go build ./...`, `go vet ./...`
and `go test ./...` are clean; logged in as owner, `/payroll`, `/payroll/runs/2026-10`,
`/payroll/components`, `/payslips`, `/payslips/47`, `/payroll/runs/2026-10/payslips`,
`/settings/whatsapp`, `/settings/whatsapp/templates`, `/settings/whatsapp/log`, `/customers/import`,
`/customers/import/{id}` and `/users` all answer **200** with the content each is supposed to show.

**Still the rule:** never rewrite a `.templ` with a script that replaces a line range — that is what
caused all of this, and it produced damage that was invisible on reading. Rewrite whole files, format,
and check `wc -l` after each write.

**Pagination consistency fixed alongside the restoration.** With batch 3 dropped, a handler must not
slice a list whose page renders no pager, or rows past the page size would simply be invisible. Four
call sites now pass "no limit" — payroll runs, self-service payslips, the WhatsApp delivery log and
customer imports — and the two leftover clamps that defeated that convention (`ListImports` 0 → 10,
`ListLog` 0 → 50) were removed, so an unset limit means "no limit" everywhere, as documented above.
Verified by seeding 18 import batches: the page renders 18 rows (it previously rendered 10); the test
rows were deleted afterwards. `/users` keeps its pager, which was already wired and renders correctly
against a mirroring count.



**Today:** lists cap themselves with hard-coded limits (customers 200, movements,
tickets, sales orders 200, finance 300, payroll, audit log, …) and simply stop. No
pager anywhere.

**Change — one shared mechanism, rolled out in batches:**
- `internal/platform/pagination`: `Params{Page, PerPage, Total}`, `Pages()`,
  `Offset()`, parsing from the query string with clamping, and `Next/Prev/around`
  link building that preserves the active filters.
- `views.Pager(pagination.Params, baseURL, query)` templ component: "Menampilkan
  1–25 dari 137" with prev/next, numbered window, and a page-size selector
  (25 / 50 / 100, default 25) that rewrites the query.
- Each list query gains `LIMIT $n OFFSET $m` plus a companion `Count…` query for the
  total. Filter structs already exist for most modules, so this is additive.
- Rollout batches, each batch applying R1.4–R1.6 style ordering at the same time so
  a query is only rewritten once:
  - **Batch 1 (operations):** sales orders, work orders, tickets, customers, prospects, requests (mine + approvals inbox).
  - **Batch 2 (HR & stock):** employees, attendance records, inventory items, stock movements, stock opname, assets, payslips.
  - **Batch 3 (finance & system):** operational cash, bill payments, owner transactions, payroll runs, audit log, users, WhatsApp delivery log, customer imports.
- Out of scope by design: embeds inside a card that are inherently short (the
  work-order material list, a ticket's timeline, a payslip's components) and
  autocomplete endpoints (`/api/customers/search`).

**Verification:** for each list — page 2 shows different rows than page 1 and the
totals match `count(*)` for the same filter; filters survive page changes and page
size changes; deleting/creating rows on page 1 does not break page 2 (OFFSET safety
is acceptable here because these lists are ordered by a timestamp/id, not by a
mutable sort key).

### Sequencing and risk

| Step | Scope | Why this order |
| :- | :-- | :-- |
| S1 | R1.1 submissions + approval guard | Independent, small, unblocks the staff-facing workflow |
| S2 | R1.2 registration marker + optional payments | One migration, touches SO form/list/detail + customer carry |
| S3 | R1.3 multi-technician sync | UI + one store method, no schema change |
| S4 | R1.4–R1.6 timestamps and ordering | Three small query/view changes, done together and verified as one pass |
| S5 | R1.7 pagination, batches 1 → 2 → 3 | Largest track; each batch verified before the next starts |
| S6 | Regression + seed/demo data + status update | Re-run the M9/M10 acceptance paths after the bulk query rewrites |

**Risks:** pagination rewrites every list query, so the main danger is a filter that
stops being applied after paging — mitigated by verifying totals per filter in each
batch. The SO registration marker changes the meaning of an existing column default
(`payment_type`), so migration 0016 is written to be additive and to leave existing
orders exactly as they are.

**Tests to add:** approval-chain validation (non-approver role refused),
`SyncTechnicians` (add two, remove one, idempotent re-save), pagination helper
(clamping, page-size parsing, link building preserves filters), and ordering
assertions for the three finance tables.

## 14. Master Finance — Balance Sheet, Profit & Loss, Cash Flow (requested 2 Oct 2026)

Client request: a new sidebar category **Master Finance** containing (1) Balance Sheet with Assets /
Liability / Equity, (2) Profit & Loss with Income / Expenses, (3) Cash Flow.

### 14.1 Why this is bigger than three pages

Every one of the three requested statements is an output of a **general ledger**. The system does not
have one. What exists today is a *cash book*: `cash_transactions` with a free-text category
(`cash_categories` is a label list — "Tagihan Rutin", "Fee Teknisi & Sales" — not accounts), a separate
owner book, bills with payments, payroll with payments, and so-payments. That is enough for a cash-flow
view and a rough month summary, which is what §M10 built. It is not enough for a Balance Sheet: nothing
records what the company *owns*, *owes*, or *is worth*; only what moved through the till.

The second gap is bigger than the first: **there is no subscription billing.** `customers.package_id →
packages.monthly_price` exists, and 16 active customers imply **Rp 5.050.000/month** of recurring
revenue, but no invoice or receivable is ever created. Only installation money (`so_payments`:
registration, DP, settlement) is recorded. So today "Income" would mean "installation fees collected",
and an ISP's main income line would be missing from its own P&L. A Balance Sheet would also be missing
its largest current asset (accounts receivable).

Three further gaps a Balance Sheet exposes: **no depreciation** (assets sit at purchase cost forever),
**no opening balances** (there is no cut-over date, so the sheet cannot balance on day one), and **no
period close** (a period's books can be changed after it is reported).

### 14.2 What the data supports today

| Statement line | Source that exists now | Usable? |
| :-- | :-- | :-- |
| Cash / bank | `cash_transactions` (operational), `owner_transactions.cash_transaction_id` | ✅ cash flow only |
| Inventory | `items.stock_qty × cost` — already computed on `/reports` | ✅ |
| Fixed assets | `assets.cost` (6 items, Rp 3.035.000) | ⚠️ no depreciation |
| Accounts receivable (customers) | — nothing — | ❌ missing billing |
| Employee receivables (kasbon) | `kasbons.remaining_amount` | ✅ |
| Accounts payable (vendors) | `bills` + `bill_payments` (4 active, Rp 9.100.000/mo) | ⚠️ template, not a dated liability |
| Unpaid salaries | `payroll_items` without `payroll_payments` (18 items today) | ✅ |
| Unearned income (DP / registration in advance) | `so_payments` | ⚠️ needs reclassification |
| Equity / owner capital | `owner_transactions` injection (already bucketed as a separate book) | ⚠️ needs a policy: capital vs shareholder loan |
| Revenue — installation | `so_payments`, `wo_items` | ✅ |
| Revenue — subscription | — nothing — | ❌ missing billing |
| Cost of goods sold | `wo_items` (material consumed, already posts a stock movement) | ✅ |
| Operating expenses | `cash_transactions` by category, `bill_payments` | ⚠️ categories ≠ accounts |
| Depreciation expense | — nothing — | ❌ |

### 14.3 Recommended architecture: a ledger, posted automatically

Two ways to get three statements:

**A. Derived statements (no ledger).** Each page is a bespoke query over the tables above, plus a small
table for opening balances and manual adjustments. Cheap (~10–14 days) and it can be demoed quickly. The
problem is that a Balance Sheet built this way does not *balance by construction* — it balances only if a
"selisih" plug line is added, and every future feature (a new payment type, a discount, a write-off) is
another query to fix in three places. For a client whose accountant reviews these numbers, a statement
that needs a plug is a liability, not an asset.

**B. General ledger with automatic posting (recommended).** Add `accounts` (chart of accounts),
`journals` + `journal_lines` (double-entry), a mapping from existing events to journal entries, and
opening balances. Existing modules post their entries automatically in the same transaction they already
use for the cash book, so nothing new appears in the operator's workflow. All three statements then become
views over one journal: they tie out by definition, every figure drills down to its entries, and the
accountant can post adjustments without a developer.

Recommendation: **B, phased**, with the P&L switchable between cash and accrual basis while billing is
being built. The two books already modelled (operational vs owner) map cleanly onto the company's books
plus owner's equity/loan — owner-private spending stays out of the company statements.

### 14.4 Proposed schema (phase 1)

- `accounts` — code, name, type (`asset|liability|equity|income|expense`), normal side, parent, is_postable, active.
- `journals` — date, period key (reuses `internal/platform/period`), memo, source (`manual|so_payment|bill_payment|payroll|wo_material|asset|injection|depreciation|invoice`), source_id, posted/voided, created_by.
- `journal_lines` — journal_id, account_id, debit, credit, note. Constraint: debits = credits per journal; no posting to non-postable accounts.
- `posting_rules` — event type → debit account / credit account / amount expression (so the accountant can re-map without a deploy).
- `opening_balances` — account_id + amount + as-of date (the cut-over).
- `accounting_periods` — period key + status (`open|closed`), closing locks posting.
- `invoices` + `invoice_lines` + `invoice_payments` (phase 2, billing) — customer, period, package, amount, due date, status; payments allocate to invoices, so AR is real.

Posting rules (the automatic part):

| Event | Debit | Credit |
| :-- | :-- | :-- |
| Installation payment received | Kas | Pendapatan Instalasi (or Unearned if work not finished) |
| Monthly invoice issued | Piutang Usaha | Pendapatan Bulanan |
| Monthly payment received | Kas | Piutang Usaha |
| Material consumed on a work order | Beban Pokok (HPP) | Persediaan |
| Vendor bill paid | Utang Usaha | Kas |
| Payroll finalized | Beban Gaji | Utang Gaji |
| Payroll paid (owner-funded) | Utang Gaji | Utang Pemilik / Modal |
| Asset purchased | Aset Tetap | Kas |
| Depreciation (monthly) | Beban Penyusutan | Akumulasi Penyusutan |
| Owner injection | Kas | Modal Pemilik (or Utang Pemilik) |
| Kasbon issued / repaid | Piutang Karyawan ↔ Kas | |
| Manual journal | as entered | as entered |

### 14.5 Pages and navigation

New sidebar category **Master Finance** (below KEUANGAN), each page a normal report page with the
existing period switcher, print stylesheet and CSV export:

1. **Neraca (Balance Sheet)** — Assets / Liabilities / Equity sections, as-of-date, with a comparative
   column (previous period or same period last year) and a "Periksa keseimbangan" indicator showing
   Assets = Liabilities + Equity (and surfacing the difference rather than hiding it).
2. **Laba Rugi (Profit & Loss)** — Income and Expenses by account, subtotals (gross profit, operating
   profit, net profit), period + comparative, with a cash/accrual toggle while billing is being built.
3. **Arus Kas (Cash Flow)** — by activity: **Operating / Investing / Financing** (see the open question
   below), reconciling opening cash → closing cash, with the indirect method (net profit + non-cash
   adjustments + working-capital changes) shown beside the direct method if wanted.
4. Supporting screens: **Daftar Akun** (chart of accounts), **Jurnal Umum** (journal list + manual entry),
   **Saldo Awal** (opening balances), **Tutup Buku** (period close) — these are what make the three
   reports maintainable by the accountant rather than by a developer.

Permissions: `fin.report.balance`, `fin.report.pl`, `fin.report.cashflow`, `fin.coa.manage`,
`fin.journal.post`, `fin.period.close` — granted to Owner by default, adjustable in Peran & Hak Akses.

### 14.6 Complexity and effort

| # | Phase | Scope | Complexity | Solo dev-days |
| :- | :-- | :-- | :-- | :-- |
| 0 | Ledger foundation | accounts, journals, journal_lines, posting rules, opening balances, period close, COA + journal screens, validation (debits = credits) | **XL** | 10–12 |
| 1 | Subscription billing + AR | invoices, lines, payment allocation, monthly generation from active packages, AR aging, WA reminder reuse from M10 bills | **XL** | 9–11 |
| 2 | Automatic posting + backfill | wire so_payments, wo_items, bill_payments, payroll, assets, injections; backfill history or cut over at a date | **L** | 6–8 |
| 3 | Balance Sheet page | as-of-date, sections, comparatives, balance check, drill-down, CSV/print | **M** | 4–5 |
| 4 | Profit & Loss page | account roll-up, subtotals, cash/accrual toggle, comparatives, CSV/print | **M** | 4–5 |
| 5 | Cash Flow page | operating/investing/financing classification, cash reconciliation, CSV/print | **M** | 3–4 |
| 6 | Depreciation | asset useful life + method, monthly posting, disposal gain/loss | **M** | 3–4 |
| 7 | Reconciliation & UAT | trial balance vs existing cash book, accountant review, corrections, docs | **M** | 4–5 |
| | **Total (recommended path)** | | **High** | **43–54 dev-days** |

That is roughly **9–11 weeks solo**, or **5–6 weeks with two developers** (phases 3/4/5 are parallel once
phase 0 lands; phase 1 can run alongside phase 0 by a second developer since billing is mostly
independent of the ledger).

**Shortcut (option A, derived statements, no ledger):** ~10–14 days for all three pages, no billing, no
depreciation, no drill-down, Balance Sheet carries a plug line for the difference. It answers "what do the
numbers roughly look like" and not "what will my accountant sign".

**Overall complexity rating: High.** For calibration: M8 (ticketing + WhatsApp) was 8–10 days; M10
(finance) was 8–10 days and was the largest module so far. This is roughly **four to five times M10**,
because it adds a ledger and a billing subsystem before the reports themselves can be trusted.

### 14.7 Decisions needed from the client

1. **Cash Flow sections.** The request lists "Neraca, Liability, Equity, Income, Expenses" under Cash
   Flow, which repeats the other two statements ("Neraca" is the Indonesian term for the Balance Sheet
   itself). A cash-flow statement normally splits into **Operating, Investing, Financing**. Confirm.
2. **Accrual or cash basis.** Accrual (recognise revenue when invoiced) needs phase 1 and is what an
   accountant expects; cash basis matches what the system records today and is simpler but understates a
   month with unpaid invoices.
3. **History: backfill or cut over?** Either reconstruct journals for past months from existing
   transactions, or start clean at a cut-over date with opening balances entered from the accountant's
   books. Backfill makes history comparable; a cut-over is safer and faster.
4. **Owner injections: capital or loan?** They are currently a separate "owner" book. If treated as a
   loan they are a liability; if as capital they are equity. This changes the Balance Sheet's shape.
5. **Asset depreciation policy.** Straight-line over how many months, and which asset categories
   depreciate (network equipment vs tools).

### 14.8 Acceptance criteria

- The Balance Sheet balances (Assets = Liabilities + Equity, difference 0) for every closed period, and
  the check is visible on the page rather than silently plugged.
- The P&L's income reconciles with invoices (accrual) or with `so_payments` + subscription receipts (cash);
  the chosen basis is printed on the report.
- The Cash Flow report reconciles opening cash + net movement = closing cash, using the same period engine
  as the cash book (cycle 25→24 or calendar month).
- Every figure drills down to the journal lines that produced it.
- A closed period cannot be posted into; reopening is permission-gated and audited.
- The accountant can add an account, change a posting rule, post a manual journal and close a period
  without a developer.
- The existing cash book, bills, payroll and owner pages are unchanged for the operator (posting is
  automatic), and the tenant isolation / RLS coverage check stays green for every new table.

## 15. Bonus & Fee pages (requested 3 Oct 2026)

Client request: two pages for staff and sales —
1. **Bonus** — annual bonus, THR and similar; visible on the payslip when a bonus applies.
2. **Fee** — commission/fee ledger, all data stored there, staff may take **partial disbursement**, and it
   must **not** feed the payslip.

### 15.1 What already exists

Most of the machinery is present, which is what keeps this cheaper than §14:

| Piece | Today | Reuse |
| :-- | :-- | :-- |
| One-off earning/deduction lines on a run | `payroll_adjustments` (label, kind, amount) → shown in Penyesuaian Manual, flows into the payslip as an *earning* | ✅ the payslip already knows how to show an extra line |
| Fee accrual | `freelance_fees` (employee, source_type/id, period, amount, description, status) written when a ticket with a fee is completed; 1 row today (Rp 50.000) | ✅ extend it rather than invent a parallel table |
| Fee → payslip | `GenerateRun` pulls fees with status `scheduled` for the period as an earning line "Fee Pekerjaan", then marks them `paid` | ⚠️ **this is exactly what has to stop** |
| Partial-payment ledger | `bill_payments` and `kasbon_installments` already model "pay a document in parts, linked to a cash transaction" | ✅ the pattern for `fee_disbursements` |
| Approvals | `approval_requests` / flows + the request inbox from R1.1 | ✅ for staff-initiated disbursement |
| Cash-out with void | `PostSoPaymentInTx` / bill payment posting, void voids both sides | ✅ disbursement posts the same way |
| Cash category for it | `cash_categories` already has `operational / out / Fee Teknisi & Sales` | ✅ nothing to add |

Two things genuinely do **not** exist: any commission for **sales** (nothing in `sales` writes a fee — only
the ticket flow does), and any notion of a fee **balance** (a fee is either `scheduled` or `paid`; there is
no partial state).

### 15.2 Bonus page

A bonus is a dated grant that becomes an earning line on the payslip of the period it belongs to.

- New table `bonuses`: employee, kind (`thr | annual | ad_hoc | other`), label, **period** (the payroll
  period it is paid with), amount, note, status (`scheduled | paid | cancelled`), created_by/at.
- Grant screen: choose employees (all / by department / multi-select, reusing the technician picker from
  R1.3), the kind, the label and the **amount typed by the Owner**. Client decision: no formula and no
  pro-rating — THR and annual bonuses are entered by hand, so there is no calculation engine to build and
  nothing to get wrong at year end. A batch can still grant the same amount to several people at once.
- List per period with a total, per-employee history, CSV and print. A cancelled bonus keeps its row and
  its audit trail; the payslip simply never sees it.
- `GenerateRun` reads `bonuses` for the period exactly the way it reads `scheduledFees` today, adding an
  earning line labelled by kind ("THR 2026", "Bonus Tahunan 2026"), then marks them `paid`. The payslip
  needs no new rendering — the line appears in Penerimaan and in the take-home.
- Guards copied from the payroll rules already in force: a bonus cannot be added to a **final** run, and a
  bonus is never counted twice (the `scheduled → paid` transition is what prevents it).

### 15.3 Fee page

A fee is money the company owes a person for work done. It accumulates, and is drawn down in parts.

- Extend `freelance_fees` into an entitlement ledger: add `disbursed_amount` (default 0) and widen `status`
  to `open | partial | settled | void`. Existing rows migrate: `scheduled → open`, `paid → settled` with
  `disbursed_amount = amount`.
- New `fee_disbursements`: employee, amount, paid_at, method (`transfer | cash`), `cash_transaction_id`,
  note, status (`pending | approved | paid | rejected | cancelled`), requested_by, approved_by. One fee can
  be drawn down any number of times; the invariant is `sum(disbursements) ≤ entitlement`.
- **Sources of a fee:** the ticket flow (already writes one, keeps working), a **manual sales commission**
  entered by the Owner — the amount is typed, there is no percentage rule — and any other manual entry by
  HR/Owner. Client decision: "whoever gets the client receives the fee", so the commission form takes the
  **employee who brought the client** plus the amount, with an optional link to the sales order or customer
  for traceability. *(Optional follow-on: recording a "sales PIC" on the sales order would let that field
  prefill instead of being chosen each time — small addition, worth doing if the owner wants the link to be
  automatic later.)*
- **Page A — staff self-service** ("Fee Saya"): my balance, my entitlements with their source (ticket
  number / order number / manual), my disbursement history, and a **"Ajukan pencairan sebagian"** action
  limited to the outstanding balance. This is the "staff can partial disbursement" requirement.
- **Page B — HR/Owner** ("Fee & Komisi"): every person's balance, entitlement and disbursement history,
  the approval queue for requests, the ability to record a disbursement directly (transfer or cash), add a
  manual fee, and void a disbursement (which voids the linked cash-out and restores the balance).
- **Approval:** a disbursement request goes through the existing approval engine as a new request type, so
  it appears in the same "Pengajuan" inbox the client already uses rather than in a second queue. Client
  decision: **Admin/CS approves first, the Owner approves last** — the same shape as kasbon in R1.1, where
  the Owner's approval is what finally releases the money. On that final approval the cash-out is posted
  **in the same transaction**, from **operational cash** under the existing `Fee Teknisi & Sales` category
  (client decision), with `ref_type = 'fee_disbursement'` so voiding is symmetric.
- **Payslip:** fees stop appearing — client decision: the slip shows **salary, allowances and bonuses
  only**, because a commission is "another paycheck", paid through the Fee page rather than through
  payroll. `scheduledFees` is removed from `GenerateRun` (or gated behind a payroll setting, off by
  default). Payslips of runs that are already final are history and are left untouched.
- The outstanding fee balance is a **liability** ("Utang Fee") — it lines up with §14's balance sheet when
  that lands, and it is why fees must be a real ledger rather than a payroll line.

### 15.4 Behaviour change to call out explicitly

Today a fee is paid *through payroll* and therefore lands in the **owner** book (salary funding source).
Moving fees to their own ledger moves that money to the **operational** cash book under "Fee Teknisi &
Sales", which is where the category already exists. **Confirmed by the client (decision 2)**, so fee
disbursements are operational cash from now on; past payroll runs that paid a fee in the owner book are
history and are not rewritten.

### 15.4b Claims leave payroll too

The payslip decision covers **both** kinds of payout, and claims currently flow through payroll exactly
like fees do: `approvedClaims()` pulls every approved claim whose `paid_period` is null into the run as an
earning line, and finalising the run stamps `paid_period` — so a claim is paid weeks late and shows up on
the slip. There is **no other payout path today** (verified: nothing in `finance` or the request handlers
posts cash for a claim; 7 claims are sitting unpaid).

Client decision: a claim is reimbursed **the same day it is approved**. So the approved claim stops being a
payroll line and becomes a payout, using the same shape as a fee disbursement:

- on the **final** approval of a claim (the flow already exists from R1.1 — HR first, Owner last), post a
  cash-out in **operational** cash under the existing `Reimbursement` category, in the same transaction as
  the approval, with `ref_type = 'claim'` and the linked transaction id stored on the claim;
- `approvedClaims()` and the `paid_period` stamping are removed from `GenerateRun`; the reimbursement
  earning line disappears from the payslip;
- the claim row keeps a `paid_at` + `cash_transaction_id`, so the Pengajuan page can show "sudah dibayar
  <tanggal>" instead of waiting for a payroll period, and voiding is symmetric.

Consequence to accept: net pay on those months changes, because the reimbursement is no longer added to
gross. That is correct — the money is paid at approval instead — and runs that are already final are
history and are not rewritten.

### 15.5 Pages, navigation, permissions

New sidebar category **Insentif**, directly under KEUANGAN:

| Page | Route | Who |
| :-- | :-- | :-- |
| Bonus | `/bonuses`, `/bonuses/report` | `hr.bonus.view` / `hr.bonus.manage` — HR, Owner, Superadmin, Admin/CS see all; a staff member sees only their own bonuses |
| Fee (HR/Owner) | `/fees`, `/fees/{employeeID}` | `hr.fee.view` / `hr.fee.manage`, `hr.fee.approve` |
| Fee Saya (self-service) | `/my-fees` | every signed-in user, **own data only** — decided in §15.7 row 7 |

Both list pages get pagination (R1.7 pattern), CSV export and print (M11 pattern), and the period switcher
where a period applies.

### 15.6 Complexity and effort

| Item | Scope | Complexity | Solo dev-days |
| :-- | :-- | :-- | :-- |
| Bonus: schema + grant screen + list/report + payroll integration + payslip line + permissions | `bonuses` table, GenerateRun, view, CSV/print | **M** | 5–7 |
| Fee: schema + entitlement migration + balance | extend `freelance_fees`, add `fee_disbursements`, migrate existing rows | **M** | 3–4 |
| Fee: disbursement with approval + cash posting + void | request type, approval hook, cash-out in the same transaction, symmetric void | **L** | 4–5 |
| Fee: two pages (self-service + HR) + sales commission source + manual entry | staff and admin screens, commission rule, per-person history | **L** | 4–5 |
| Claims leave payroll: payout on approval + operational cash-out + void | remove `approvedClaims` from the run, post cash on final approval, show paid date in Pengajuan | **L** | 4–5 |
| Payroll decoupling + regression on M5 (payslip, funding source, closed runs) | remove `scheduledFees` and `approvedClaims`, verify final runs unaffected | **M** | 3–4 |
| **Total** | | **Medium–High** | **22–29 dev-days** |

≈ **5 weeks solo, about 2.5 weeks with two developers** (bonus, fee and claims-payout are independent
tracks that share only the nav category and permission seeds). The claims change is the same machinery as
the fee disbursement, so it is mostly a second application of one pattern rather than new design.

**Why this is less complex than §14:** the hard primitives already exist and are proven in this codebase —
a one-off earning line that reaches the payslip, a partial-payment ledger linked to a cash transaction with
symmetric void, and an approval inbox. Nothing here needs a general ledger. The risk is concentrated in one
place: **removing fees from payroll is a behaviour change on an existing module**, so it needs the closed-run
regression checks rather than just new-page testing.

### 15.6b Build status — foundation landed (3 Oct 2026)

| Piece | State |
| :-- | :-- |
| `bonuses`, `fee_payouts`, `fee_payout_lines`, claim payout columns, permissions (migrations `0021`–`0023`) | ✅ applied, RLS coverage green |
| Payroll decoupled: bonuses in, claims and fees out | ✅ `GenerateRun` reads bonuses and stamps them `paid` on finalise; the claim/fee readers are gone; the payslip test now asserts the rule instead of the old behaviour |
| Claim reimbursed the same day it is approved | ✅ verified end to end — approving a Rp 95.000 claim posted `Reimbursement klaim — Oscar Pratama` out of operational cash and linked it to the claim. A first attempt failed and rolled back cleanly |
| Claims approved *before* the change | ✅ `0023` backfills the two that were owed (Rp 25.000 and Rp 75.000), dated at their approval. The one claim already paid through the September payroll was left alone — checked for double payment |
| Fee no longer rides payroll | ✅ the existing Rp 50.000 fee moved to `open` and is waiting for the Fee page (nothing lost) |
| Bonus → payslip | ✅ verified: a THR grant for 2026-07 produced one earnings line `bonus · THR 2026 · 1.500.000` on the slip and flipped to `paid` when the run was finalised |
| Bonus page (`/bonuses`) | ✅ grant to one or many, list per period, cancel before it is paid; a grant to a **closed** run is refused |
| Fee page (`/fees`) | ✅ balances per person, payout queue with approve / pay / reject / void, manual commission entry |
| Fee Saya (`/my-fees`) | ✅ own balance, own entitlements, own payouts, request a partial withdrawal, cancel a pending one, own bonuses |
| Two-step approval | ✅ Admin/CS approves, Owner releases; verified end to end with a Rp 20.000 partial withdrawal — CS approval returned 403 on the pay route, the Owner's payment posted `Pencairan fee — Andi Saputra` to operational cash and left Rp 30.000 outstanding |
| Nav | ✅ new **Insentif** category: Bonus & THR · Fee & Komisi · Fee Saya |

**UI review of the three pages (client request, 3 Oct 2026)** — each page opened in the
browser at 1500×900 and measured, not just eyeballed. Four things were wrong and are fixed:

1. **Three KPI cards sat in a four-column grid**, leaving a dead slot on the right of all three
   pages — the same gap the client spotted on the dashboard in M11. The grid now reserves exactly
   three columns (verified: 3 columns, 3 cards, no leftover space).
2. **"Jumlah Penerima" counted cancelled grants**, so the period's headcount disagreed with the rows
   the operator could see were cancelled. The count now excludes them, like the total already did.
3. **"Maksimal Rp 0"** was printed above "Belum ada saldo fee yang bisa dicairkan" on the self-service
   page — a caption contradicting the message under it. It is now only shown when there is a balance.
4. **The employee picker showed a half-cut row** (`size="6"` rendered 6.2 rows); it is now 8 full rows.

Also confirmed on screen: the **Insentif** nav group appears for the owner, the payout queue shows
`Sudah dibayar` with the requester and the approver for both test withdrawals, and the print stylesheet
drops the action column (the `aksi-col` marker is on both new tables). One limitation worth stating: the
in-app browser exposes no viewport resize, so the **mobile layout of these three pages was not
re-verified** — they use the same `min-w-[…]` + card pattern as every existing list, which the M11
mobile pass accepted, but that is an argument by consistency, not a check.

**Known gaps, deliberately left:**

- **The approval queue is on the Fee page, not in the Pengajuan inbox.** The plan promised the
  existing inbox, but the approval engine's approver list is global (`ApproverRoles()` returns
  hr_admin + owner for *every* type), so adding Admin/CS to it would also let CS approve leave and
  claims. Making it per-type means changing the engine's `eligible()` check, which is the code that
  authorises every request in the system — worth doing on its own, not as a side effect of this. The
  client's actual rule (Admin/CS then Owner) is enforced either way.
- **No CSV export and no pagination** on the three new lists yet; the tables are short and print
  styles already apply. `hr.fee.view`/`hr.bonus.view` pages follow the R1.7 pattern when they grow.
- **No "sales PIC" on the sales order**, so a commission's link to the client is typed in the
  description rather than chosen from the order. The owner decided the amount is manual, so this is
  only about traceability.

**Two bugs found while building this:**

1. **`cash_transactions.ref_type` is a closed list** and did not contain `claim`, so the first reimbursement failed with a check-constraint violation — the approval rolled back and did nothing. Migration `0022` widens the list (`claim`, `fee_payout`) and `internal/modules/finance/reftype_test.go` now checks every `RefType:` literal in the finance package against the list in the migrations; it was confirmed to fail on the bad value and pass once fixed. This is the third time a hard-coded allowed-value list has caused a silent failure in this project, so the check is mechanical now.
2. **Two approved claims would never have been paid.** They were approved under the old rule and were waiting for a payroll run that no longer picks claims up, so the reimbursement would have been lost silently. `0023` pays them; the alternative was flagging it and leaving staff out of pocket.

### 15.7 Decisions — resolved by the client (3 Oct 2026)

| # | Question | Decision | Effect on the build |
| :- | :-- | :-- | :-- |
| 1 | Sales commission rule | **Amount fixed by the Owner, entered manually**; "whoever gets the client receives the fee" | No percentage/formula engine. Commission is a manual entry: employee + amount + optional order/customer link. |
| 2 | Which book pays a fee | **Operational cash** | Posts under the existing `Fee Teknisi & Sales` category. No `funding_source` field needed. |
| 3 | THR formula | **Entered manually by the Owner** | No pro-rating or base-salary calculation; the batch form just saves the amount typed. |
| 4 | Who approves a partial disbursement | **Admin/CS first, then Owner** | Two-level approval, same shape as kasbon: the Owner's step is what releases the money and posts the cash-out. |
| 5 | Tax on fees | **Untaxed** | No PPh 21 / BPJS on commission, consistent with the project-wide 0% defaults. |
| 6 | Payslip contents | **Salary, allowances and bonuses only** — neither fees nor claims | Confirms the payroll decoupling for both payouts; see §15.4b. |
| 7 | Who may see bonus and fee data | **Every staff member sees their own** bonuses and fees; **Owner, Superadmin, HR and Admin/CS see everyone's** | Self-service pages stay (a person must see their balance to request a partial disbursement), with a role-scoped read. No per-person grant needed. |
| 8 | Claim payout | **Disbursed the same day it is approved**, so it never appears on a payslip | Claims get their own payout path out of payroll — see §15.4b. This is a change to an existing flow, not just a new page. |

### 15.8 Acceptance criteria

- A bonus granted for a period appears as its own line in that period's Penerimaan and increases the take
  home pay; a final run cannot receive one; a cancelled bonus never appears.
- A fee balance equals entitlements minus disbursements, and can be drawn down in parts until settled;
  each disbursement has a linked cash-out, and voiding it restores the balance and voids the cash side.
- Payslips generated after the change contain **no** fee and **no** claim lines — salary, allowances and
  bonuses only — and payslips from runs that were already final are byte-for-byte unchanged.
- An approved claim is reimbursed the same day: a cash-out appears in operational cash under
  `Reimbursement` at the moment of final approval, its date is visible on the Pengajuan page, and voiding
  it reverses both sides.
- A staff member sees only their own bonuses and fees and can request at most their outstanding balance;
  Owner, Superadmin, HR and Admin/CS see everyone; every grant, disbursement and approval is audited.
- Both pages paginate, export CSV and print cleanly, and every new table passes the RLS coverage check.

## 16. M12 — hardening & go-live (started 3 Oct 2026)

### 16.1 Tenant-isolation test suite ✅ (first M12 item)

Until now tenant isolation was proven by hand, twice, during audits. It is now an automated
suite that runs against a throwaway database — `make test-isolation`:

| Test | What it proves |
| :-- | :-- |
| `TestRLSCoverage` | Every table carrying a `tenant_id` has RLS **enabled** and at least one policy. The table list comes from the catalogue, so a new table is covered the moment it is migrated — **64 tables** today. |
| `TestNoTenantContextSeesNothing` | With no `app.tenant_id` set at all, all 64 tables return 0 rows: a missing tenant fails closed. |
| `TestCrossTenantReadsAreBlocked` | For every table: tenant A sees exactly as many rows as it owns (parity, so a policy that hid everything would not pass), and **0 rows belonging to tenant B**. The fixture creates a second tenant *with a customer row*, so there is something real to hide. |
| `TestCrossTenantWritesAreBlocked` | `UPDATE`/`DELETE` aimed at the other tenant's rows affect 0 rows, on every table. |

**It was proven to have teeth**: with `ALTER TABLE customers DISABLE ROW LEVEL SECURITY` the
suite reports both *"customers has a tenant_id column but RLS is not enabled"* and the concrete
leak *"tenant 1 can read 1 rows belonging to tenant 2"*, then passes once RLS is restored. Without
the `TEST_OWNER_URL`/`TEST_APP_URL` variables it skips, so `go test ./...` stays green on a machine
with no database.

`db/setup_test.sql` bootstraps `axerp_test` with the same two-role split as dev, so `erp_app` is not
the table owner and its own policies actually apply.

### 16.1b Permission matrix ✅ (second M12 item)

`internal/web/permissions_test.go` boots the **real application** against `axerp_test` (httptest +
seeded roles) and asks each of the six roles for pages and actions. It is a table of expectations,
not a script, so a guard that is missing, misnamed or attached to the wrong permission fails here:

| Role | Must open | Must be refused | Actions |
| :-- | :-- | :-- | :-- |
| owner | dashboard, reports, bonuses, fees, my-fees, inventory + its master screens, assets + master, work orders | — | — |
| technician | dashboard, work orders, my-fees, tickets, inventory **view**, assets view | bonuses, fees, reports, all four master/create screens, sales orders, employees, roles | may post materials + notes; refused schedule, activate, NOC, cancel, asset linking, stock, asset edit |
| admin_cs | customer create/packages/import, sales orders, work orders, bonuses, fees | item master, asset master, roles | may approve a payout; refused pay and void |
| hr_admin | employees, payroll, bonuses, fees, reports | customers, inventory, assets, roles, users | refused fee approve **and** pay |
| staff | dashboard, attendance, requests, my-fees, profile | everything else sampled | refused stock, bonuses, entitlements |
| freelance | work orders, tickets, my-fees, attendance | bonuses, fees, reports, inventory, assets, customers, sales orders | refused materials and notes |

Two implementation notes worth keeping: the HTTP client must **not follow redirects** (the login
reply *is* the assertion, and following it hides a 303 that should have been a 403), and CSRF tokens
are session-bound, so each role signs in and scrapes its own.

**It found a real permission bug on its first run.** `hr.fee.approve` had been granted to the HR role
by migration `0021`, so **HR could approve its own fee-disbursement queue** — the client's rule is
Admin/CS first, then the Owner to pay. Migration `0025` removes the grant (HR keeps `hr.fee.view` and
`hr.fee.manage`: it records commissions and raises payouts, it does not approve them), and the seed's
role baseline was corrected so fresh installs never get it either.

### 16.2 Fresh-install bug found while building it 🐞 fixed

`db/setup_local.sql` never created `pg_trgm`, but migration `0009` runs `CREATE EXTENSION pg_trgm`
as `erp_owner`, which is **not** a superuser. Creating the throwaway database reproduced exactly what
a new machine would hit: `permission denied to create extension "pg_trgm"` at migration 9, with a
half-built schema behind it. The dev database only worked because the extension had been created by
hand at some point. `db/setup_local.sql` now sets `public` ownership and creates the extension as the
superuser, so `make db-setup && make migrate && make seed` works on a clean machine.

### 16.2b Backups with a tested restore ✅ (third M12 item)

`scripts/backup.sh` dumps with the **owner** role (`pg_dump --format=custom --compress=9`), validates
the file with `pg_restore --list`, records a row-count snapshot beside it, archives the uploads
directory that lives outside the database, and prunes dumps older than `RETAIN_DAYS` (14 by default).

`scripts/restore_drill.sh` is the half that matters: it takes the newest dump, rebuilds a scratch
database, restores into it, and then proves the result is usable —

1. every table's row count matches the snapshot taken at dump time;
2. **every tenant table came back with RLS still enabled** (a restore that quietly loses its policies
   would leak between tenants);
3. the runtime role can connect and reads **0 rows** with no tenant set, i.e. isolation survived;
4. the scratch database is dropped on exit, pass or fail.

Run as `make backup` and `make restore-drill`. **The drill has been run and passes** on the real
database.

Two things it taught, both worth keeping in the runbook:

- **Restore as the administrative role, not as `erp_owner`.** A dump carries
  `COMMENT ON EXTENSION pg_trgm`, and only an extension's owner may comment on it — as `erp_owner`
  the very first statement fails and `--exit-on-error` aborts before a single table is created. A real
  recovery restores as the admin and re-grants afterwards; the drill verifies the data and the policies
  rather than the ownership.
- `CREATE EXTENSION` can never be run by `erp_owner`, so the scratch database has the extension
  created by the admin before the restore, exactly as `db/setup_test.sql` does.

### 16.2c Deployment path ✅ (fourth M12 item, containers unverified)

Written and, where the host allows, **run**:

- **`make build` → `bin/ax-erp` (25 MB)** — templ generate, Vite bundle, static Go binary. Executed.
- **The production binary was started** (`APP_ENV=production PORT=8099`): `/healthz` and `/login` both 200,
  and the versioned assets resolve (`app.css?v=2217d78a2cc8`, 39 KB). So the build/deploy path works
  end to end without Docker.
- **`Dockerfile`** — three stages (node → golang → debian-slim with Chromium for payslip PDFs), runs as a
  non-root user, health-checks `/healthz`. **[not yet run]** — no Docker on this host.
- **`docker-compose.prod.yml`** — app + Postgres (not published) + Caddy, named volumes for the database,
  uploads and dumps. **[not yet run]**
- **`deploy/Caddyfile`** — automatic TLS, gzip, body-size cap, HSTS and the usual security headers.
- **`deploy/axerp.service`** — the no-Docker alternative, with the hardening flags that matter
  (`ProtectSystem=strict`, `ReadWritePaths` for storage and backups).
- **`deploy/env.production.example`** — every variable, including `DB_URL` for the backup script.
- **`docs/RUNBOOK.md`** — install (both paths), migrations, backup/restore, upgrade, rollback, logs and a
  table of the traps that have actually bitten this project.

One bug caught in my own Dockerfile before it shipped: the health check called
`/app/axerp -healthcheck`, a flag the binary does not have — it would have started a second server and
reported unhealthy forever. It uses `curl -fsS /healthz` now.

### 16.2d Index review and load smoke ✅ (fifth M12 item)

**Index review — no changes needed.** 140 foreign keys have no supporting child-side index, which is
normal for a schema this age and harmless at these volumes; what matters is that every hot path *is*
indexed: attendance by `(tenant, employee, date)`, `stock_movements.item_id`, `cash_transactions.trx_date`,
`so_payments.so_id`, status indexes on tickets/sales-orders/work-orders, and `audit_logs (tenant,
created_at)`. The outbox worker's poll has a purpose-built partial index on
`(status, next_attempt_at) WHERE status = 'queued'`. The largest `seq_scan` counts are `role_permissions`
(127 rows) and `cash_transactions` (41 rows), where a sequential scan is the *correct* plan — the planner
is not making a mistake.

**Load smoke** (10 concurrent, 40 requests per page, dev build, seed data):

| Page | avg | max | non-200 |
| :-- | --: | --: | --: |
| /dashboard | 22 ms | 61 ms | 0 |
| /work-orders | 16 ms | 27 ms | 0 |
| /finance | 10 ms | 14 ms | 0 |
| /customers | 7 ms | 14 ms | 0 |
| /reports | 6 ms | 13 ms | 0 |
| /bonuses, /fees | 5–6 ms | 8–12 ms | 0 |

This is seed-data volume on a laptop, so it is a smoke test, not a capacity claim. The dashboard's
1.5 s acceptance target has ample headroom.

### 16.2e UI styling pass ✅ (sixth M12 item — interim report F2 resolved)

The 167 figure in the interim report was my own overcount: most `!` occurrences in the templates are Go
expressions (`disabledAttr(!canWrite)`, `x-show="!open"`), not classes. The real number is **149 utility
classes across 24 files**, and they were inert because Tailwind v4 writes the important marker *after* the
utility (`py-1!`) while the templates used the v3 form (`!py-1`).

Converted with a pattern that only touches a class-looking token at the start of a class attribute, so no
Go expression or template comment could be mangled. Verified:

- `py-1!`, `py-1.5!`, `px-2!`, `p-2.5!` now each produce a CSS rule — the count was **0 before, 1 after**;
- `go build`, `go test ./...` and `gofmt` clean; every page still 200;
- visually confirmed on `/work-orders`: the row actions ("Buka") are now the compact size they were always
  meant to be, table alignment intact, no horizontal overflow.

The inert classes are gone rather than left for someone to trip over later. `finance.templ` (30),
`payroll.templ` (11), `requests.templ` (11) and `inventory.templ` (10) had the most.

### 16.2f WhatsApp provider contract ✅ (part of the blocked item, now provable)

Live delivery still needs the client's credentials, but the half that does not is now tested:
`internal/platform/notif/evolution_test.go` runs the client against a **stub Evolution API v2 server**
and pins the contract that would otherwise only be discovered in production —

- `SendText` posts to `/message/sendText/{instance}` with `number` and `text`, and reads the message id
  back out of v2's `{"key":{"id":…}}` reply;
- `SendMedia` posts `mediatype`, `mimetype`, `media`, `fileName` and `caption` to
  `/message/sendMedia/{instance}`;
- the `apikey` header is sent on every call, and a wrong key is **not** treated as success;
- a non-2xx answer becomes an error carrying the provider's own words ("400 … number not on WhatsApp"),
  which is what the outbox stores as `last_error` and what the operator reads on the delivery page;
- `ConnectionState` reads `/instance/connectionState/{instance}`;
- an unconfigured client, or an empty recipient, fails loudly instead of silently dropping a
  customer-facing notification.

This narrows the go-live risk on the blocked item to exactly one thing: whether the company's Evolution
instance accepts and delivers. Everything up to the wire is verified.

### 16.2g Operator handbook ✅ (seventh M12 item)

`docs/HANDBOOK.md` — written for the people who use the system, not for a developer. It is in
Indonesian with every menu name quoted exactly as it appears on screen, because that is what makes it
followable: a map of what lives where, who may do what, the daily routines per role, the monthly payroll
and opname cycles, a "how do I…" table for the twenty tasks that come up (give THR, record a commission,
a staff member drawing part of their fee, a claim, a leave request, a kasbon, printing reports, changing
the financial period), and a troubleshooting section for the answers that would otherwise become support
calls — why a technician cannot fill in NOC data, why HR cannot approve fee payouts, why claims and fees
are not on the payslip, and where to look when stock does not match a physical count.

### 16.3 Remaining M12 work

1. **WhatsApp proof — deferred to post-deployment** (client decision, 3 Oct 2026). The request/retry
   contract is now covered by `internal/platform/notif/evolution_test.go` (§16.2f), so the only unproven
   part is delivery itself, which is verified on the server once the app is live.
2. **Permission-matrix tests** — promote the manual route × role probe into the suite (the same shape as
   the isolation tests, booting the app against `axerp_test`).
3. **Backups + a tested restore** — nightly `pg_dump --format=custom`, a restore drill on a clean
   database, documented.
4. **Deployment** — production build, reverse proxy + TLS, the `web/dist` layout (report F11), health
   check, restart policy, runbook.
5. **Load smoke + index review** on realistic data volumes.
6. **UI decisions** — the `!`-utility styling pass (F2) and whether fee approvals move into the
   Pengajuan inbox (F4).
7. **Reset to clean seed data → UAT → handbook + handover.**

## Appendix A — Confirmed decisions

| # | Question | Decision | Plan impact |
| :- | :-- | :-- | :-- |
| 1 | Tenancy | SaaS later, single company now | Tenant-ready schema + middleware from M0 (§6.1) |
| 2 | Customer monthly billing | Optional; **disabled for now** | Designed in §5.11, built in Phase 2 backlog |
| 3 | Coverage check | Manual check via Google Maps, input by admin | Coverage flag + Maps link; `CoverageChecker` interface for future automation (§5.6, M6/M9) |
| 4 | WhatsApp | Existing **Evolution API v2**; Admin/NOC number; groups and/or personal, selectable per template | Evolution v2 client behind `notif.Provider`; `target_mode` per template (§6.6, M8) |
| 5 | Payroll | Owner-configurable; flat late fine editable by owner/admin/HR; absence divisor 22 or 26; specific earnings list | Component builder seeded with Gaji Pokok, PPh (%), BPJS (%), Tunj. Jabatan, Luar Kota, Transport, Prestasi, Asuransi, Pendidikan (§5.5, M5) |
| 6 | Payslips | Printable HTML **and** PDF; staff print/download; **no WA delivery for now** | Chromium PDF from the same template; self-service download (§5.5, M5) |
| 7 | Attendance | Selfie required; offline tolerance for field staff only | Camera capture + PWA offline queue for technician/freelance (§5.3, M3) |
| 8 | PPPoE/IP visibility | Visible per role (all roles by default) | Permission-gated technical section seeded granted to all roles (§5.6) |
| 9 | Freelance | Can log in; only pages the admin sets | Per-user permission overrides in addition to roles (§5.1, M1) |
| 10 | Hosting | Company's own server | Docker Compose on-prem deployment, backups + restore drill (§10, M12) |
| 11 | Evolution version | v2 | Endpoints/auth per v2 in the notif client (§6.6, M8) |
| 12 | Payroll settings editors | Owner, admin, HR (role-based) | `hr.payroll.settings` permission granted to those roles (§6.3, M5) |
| 13 | Payslip delivery | Print + download; WA off | No payslip WA template in v1 (§5.5, M5) |
| 14 | SaaS isolation | `tenant_id` + PostgreSQL **RLS** | Two-layer isolation + CI policy check + isolation tests (§6.1, §9) |

## Appendix B — Suggested navigation

Dashboard · Attendance (clock-in, recap) · Employees · Requests (leave/claims/kasbon + approvals) · Payroll · Customers (list, import, prospects, packages) · Tickets · Sales Orders · Work Orders · Inventory (items, movements, opname) · Assets · Finance (cash, bills, reports) · Owner Finance · Reports · Settings (users, roles, approval chains, WA, geofence, payroll rules, numbering) · Audit Log. Items appear per resolved permissions (§6.3). Billing joins the menu only when its Phase-2 module ships.

---

*Next step: start M0 using §8's checklist; the §12 details are needed no earlier than their milestones.*
