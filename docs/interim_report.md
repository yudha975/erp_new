# AXERP — Interim Audit Report

**Prepared by:** project lead · **Date:** 3 Oct 2026 · **Scope:** entire system as built through M11
plus the Bonus/Fee work · **Trigger:** client asked for a full cross-check before M12 (Final Milestone)

---

## 1. Verdict

| Area | Verdict | Notes |
| :-- | :-- | :-- |
| Build, tests, formatting | 🟢 Clean | `go build`, `go vet`, 13 test packages, `gofmt`, `templ generate` all pass |
| Database schema & isolation | 🟢 Clean | 24 migrations applied; every tenant table has RLS + policy; wrong/absent tenant returns 0 rows |
| Money integrity | 🟢 Clean | Every payment reconciles to its cash row; no orphans; no double payment; no overdraw |
| Stock integrity | 🟢 Clean | Every item's `stock_qty` equals the sum of its movements |
| Payroll integrity | 🟢 Clean | Run totals equal item sums; `net = gross − deductions` everywhere |
| Permissions / RBAC | 🟢 Clean | 34 mutating routes probed as staff + technician: all refused except the ones their role owns |
| Pages render | 🟢 Clean | 34 pages as owner, all 200, no error pages |
| PDF & print | 🟢 Works | Payslip PDF renders (148 KB, 1 page); print stylesheet verified on three pages |
| WhatsApp delivery | 🟠 **Misleading history** | Gateway disabled; 12 old rows claim "sent" with a fake provider id — see F1 |
| UI consistency | 🟠 **Styling defect** | 167 utility classes that never compile — see F2 |
| Earlier-Milestone gaps | 🟡 Open | Fee approvals, incentive-page exports, sales-PIC traceability — F4–F6 |

No **broken** functionality was found. Everything found is either cosmetic, a documentation/decision
gap, or stale data — except the two 🟠 items above, which are worth fixing before go-live.

---

## 2. How this was checked

| Method | What it covered |
| :-- | :-- |
| Build & static | `go build ./...`, `go vet ./...`, `go test ./...`, `gofmt -l`, `templ generate` |
| Migration runner | `go run ./cmd/migrate` (applies + verifies RLS coverage on every run) |
| 13 labelled SQL cross-checks | Stock ledger vs balance, WO material vs stock-outs, payroll run totals, cash-row ↔ source pairing, orphan detection, claims double-pay, fee overdraw, SO↔WO and activation consistency, injection pairing |
| Tenant isolation probes | `erp_app` with no tenant set and with a wrong tenant id — both must return 0 rows |
| Route × role matrix | 34 resource-scoped POST routes probed as `staff` and `teknisi` with **per-session** CSRF tokens, targeting non-existent ids so nothing could mutate |
| Page smoke | 34 GET pages as owner, checked for non-200 and for error-page markers |
| Browser checks | Bonus/Fee/Fee Saya pages at 1500×900: layout, search, select-all, counts, empty states |
| Artefact checks | Payslip PDF (magic bytes + page count), print stylesheet re-applied on screen |

**Method note.** The first RBAC probe reused one session's CSRF token against another session, which
made every route look like 403. That result was wrong and was thrown away — CSRF is session-bound, so
each role needs its own token. The matrix above uses per-session tokens, and a sanity check confirms
the two roles reach handlers they own (`/requests/{id}/cancel` → 404 for both).

---

## 3. Data integrity results (all clean)

| # | Check | Result |
| :-- | :-- | :-- |
| 1 | `items.stock_qty` vs sum of `stock_movements` | 0 disagreements |
| 2 | Work-order material lines vs stock-outs | 0 missing |
| 3 | Payroll run totals vs sum of items | 0 disagreements |
| 4 | `net = gross − deductions` per payslip | 0 violations |
| 5 | Live cash rows whose source document is gone | 0 orphans |
| 6 | `so_payments` / `bill_payments` without a cash row | 0 / 0 |
| 7 | Claims paid twice (payroll *and* payout) | 0 |
| 8 | Fee entitlements overdrawn | 0 |
| 9 | Sales orders ↔ work orders consistency | 0 violations |
| 10 | Work orders done ↔ activation recorded | 0 violations |
| 11 | Owner injections linked to their cash row | 3 of 3 linked |
| 12 | Tables with `tenant_id` but no RLS | 0 |
| 13 | Tenant isolation (`erp_app`, no tenant / wrong tenant) | 0 rows returned in both cases |

Reference counts for context: 19 customers · 17 sales orders · 17 work orders · 6 tickets ·
41 cash transactions · 8 claims · 3 bonuses · 2 fee payouts · 447 audit entries.

---

## 4. Findings

### F1 — WhatsApp log shows deliveries that never happened 🟠 Medium
The log (`/settings/whatsapp/log`) contains **12 rows marked `sent`, each with provider id
`FAKE-MSG-0001`**, dated 29 Sep 2026. They came from the stub provider used while M8 was being built;
no code produces that id any more (verified by searching the whole tree). The gateway is currently
**disabled** (`enabled: false`, no API key), and the service correctly drops notifications without
queueing them — so nothing new is being recorded.

The problem is the *history*: an operator opening the log sees twelve successful deliveries that never
left the building, which undermines trust in the one screen meant to prove notifications work.
**Action:** clear the outbox before go-live (or mark those rows as test data), and after the real
credentials are entered, send one message per template and confirm the provider id looks real.

### F2 — 167 utility classes that never compile 🟠 Medium (cosmetic, app-wide)
Tailwind v4 puts the important marker **after** the utility (`py-1!`); this project's templates use the
v3 form (`!py-1`). I verified both ways against the built stylesheet: `!py-1` produces no CSS rule,
`py-1!` does. Effect: every intended-to-be-compact button (`!py-1`, `!px-2`, `!py-1.5`) renders at full
size, and forced sizes (`!w-32`, `!text-[24px]`, `!size-14`) are ignored.

Distinct offenders: `!py-1` `!py-1.5` `!px-2` `!px-2.5` `!py-0.5` `!p-2.5` `!text-xs` `!w-24` `!w-28`
`!w-32` `!w-60` `!size-14` `!border-transparent` `!rounded-2xl` `!text-[24px]`.
**Action:** a mechanical `!x` → `x!` conversion, best done as one deliberate visual pass (it will
tighten buttons and tables across the app), not as a side effect of another task. I used the working
`.btn-sm` class for the new incentive pages rather than adding to the pile.

### F3 — Alpine event handlers can silently fail to bind in page bodies 🟠 Medium (unknown cause)
While building the employee picker I hit this repeatedly: as an Alpine component, `@click` and `@input`
did nothing, while on the *same elements* `x-text` and `x-model` worked, `Alpine.evaluate(el, 'all(true)')`
worked, and an identical handler attached to a freshly created button worked. Alpine's own components in
the shell (user-menu dropdown, topbar search) work fine — I re-tested both.

I could not find the cause. I rewrote the picker with plain DOM listeners (`data-` attributes), which is
deterministic and keeps the no-JS fallback. **This is a workaround, not a diagnosis**, and it is a real
risk for any future page-body Alpine interactivity. **Action:** before M12 closes, add one Alpine event
handler to a new page early and confirm it binds; if it does not, schedule a proper investigation
(Alpine version, bundle order, templ output) rather than working around it again.

### F4 — Fee approvals sit on the Fee page, not in the Pengajuan inbox 🟡 Low (design deviation)
The plan (§15.5) promised the existing inbox. The approval engine's approver list is global — one list
for leave, claims and kasbon — so adding Admin/CS there would also let CS approve leave. Implementing
per-type approvers means changing `eligible()`, the function that authorises every request in the
system. The client's actual rule (Admin/CS then Owner) is enforced either way; only the location
differs. **Action:** decide whether a unified inbox is worth the engine change.

### F5 — No CSV export or pagination on the three incentive pages 🟡 Low
`/bonuses`, `/fees` and `/my-fees` render every row. Fine at 19 employees; not at 200.
**Action:** apply the R1.7 pagination + CSV pattern when the lists grow.

### F6 — Commission traceability is free text 🟡 Low
There is no "sales PIC" field on the sales order, so a commission's link to the customer is typed into
the description. Amounts are manual by client decision, so this is only about traceability.
**Action:** add the field if the owner wants the link to be automatic.

### F7 — Uploads: one gap, smaller than it first looked 🟡 Low — M12 item
*Corrected.* My first pass read a truncated search result and concluded attachments were unvalidated.
They are not. Every upload path in the app goes through one of three readers, and here is what each does:

| Path | Size cap | Type check | Notes |
| :-- | :-- | :-- | :-- |
| Attendance selfie | ✅ `maxSelfieBytes` | ✅ MIME-sniffed (`normalizeSelfieMime`) | images only |
| Attachment (claims, SO/DP proof, cash/bill proof, owner, payroll, asset, ticket, work-order) | ✅ 8 MB | ✅ MIME-sniffed, allow-list JPG/PNG/WebP/PDF | 15 file inputs, all named `attachment`, all routed through one helper |
| Customer CSV import | ✅ 8 MB | ✖ parsed as CSV rather than sniffed | the only unstored upload |

Stored files live under `storage/uploads` — **outside** `web/dist`, so they are not statically
reachable, and are served only by `/files/{id}` behind an authenticated route. That is the right shape.

**Action (small):** the CSV import is parsed rather than stored, so the risk is limited to parser
behaviour; a content sniff there is a nicety, not a hole. Worth adding only as part of the general
hardening pass.

### F8 — Demo data contains a large reported liability ℹ️ Info
18 payroll items are unpaid (`final` runs with no payment), totalling **Rp 100.176.000**, and
`/finance/bills` shows Rp 9.100.000 of recurring bills. That is plausible for a demo dataset but would
read as alarming in a report. **Action:** decide before UAT whether to reset to clean seed data.

### F9 — Bill reminders have never fired ℹ️ Info
`bill_reminders` is empty. That may be correct (no bill due inside its reminder window on the days the
worker ran) or the worker may not be exercised. Not evidence either way. **Action:** trigger one bill
due date during UAT and confirm the H-3 and due-date reminders appear.

### F10 — Test artefacts left in the demo database ℹ️ Info
Verification created: 2 fee payouts (Rp 20.000 + Rp 30.000, both paid), 1 bonus (THR 2026 Rp 1.500.000,
paid through a run), and 3 claim reimbursements (1 through the new same-day path, 2 backfilled by
migration `0023`). Plus 2 bonus grants for Nov 2026 and a manual commission for Budi Santoso.
**Action:** these are demo records — reset the database before UAT so the operator starts from clean
seed data, or keep them deliberately as a worked example.

### F11 — Deployment depends on `web/dist` on disk ℹ️ Info — M12 item
Static assets are served with `http.FileServer(http.Dir("web/dist"))`, i.e. relative to the working
directory, and are not embedded in the binary. The versioned asset URLs mean a rebuild is picked up
correctly, but the production image must ship the built assets next to the binary and the working
directory must be right. **Action:** bake this into the deployment runbook (or embed the assets).

---

## 5. Not verified — honest gaps

These are **not** claims of failure; they are areas the audit did not cover, so they cannot be reported
as passing:

- **Mobile layout of the three new incentive pages.** The in-app browser exposes no viewport resize, so
  390 px could not be tested. They use the same table pattern as existing lists.
- **Cross-tenant isolation with a real second tenant.** I verified that a wrong or absent tenant id
  returns nothing, which exercises the RLS plumbing, but no second tenant exists to prove that tenant
  A cannot see tenant B's rows through the application.
- **Backup and restore.** No backup job is configured and no restore drill has been run.
- **Load and performance.** No load test; the dashboard's 1.5 s acceptance target was not measured
  under load.
- **Live WhatsApp delivery.** The gateway is disabled, so no real message has been sent or received.
- **Concurrency.** Stock-out, payroll finalisation and cash posting are transactional, but no
  concurrent-execution test was run (e.g. two technicians consuming the last item at once).
- **UAT and the operator handbook.** Not started.
- **The Master Finance request (Balance Sheet / P&L / Cash Flow).** Deliberately deferred by the client
  (§14 of the plan); nothing in it is built.

---

## 6. What M12 must therefore cover

In the order I would do it, mapped to the plan's M12 scope:

1. **Clear the WhatsApp log**, then enter real credentials and prove one live send per template (F1).
2. **Upload hardening (small)** — sniff the CSV import like the other paths. The attachment paths
   already sniff and allow-list, and uploads sit outside the web root (F7, corrected).
3. **Automated RLS / tenant-isolation suite** — promote today's manual probes into CI tests, including a
   second seeded tenant so cross-tenant access is provable, plus the permission-matrix tests.
4. **Backups with a tested restore** — nightly `pg_dump --format=custom` plus a restore drill on a clean
   database, documented.
5. **Deployment** — production build, reverse proxy + TLS, working-directory/asset layout (F11), health
   check, restart policy, and the runbook.
6. **Load smoke + index review** on the real dataset.
7. **The styling pass** (F2) and a decision on fee approvals (F4) and incentive exports (F5).
8. **Reset to clean seed data, then UAT** with the client, followed by the admin handbook and handover.

---

## 7. Residual risk statement

The system's foundations are in good shape: money, stock and payroll reconcile exactly, permissions hold
at the route level, tenant isolation works at the database level, and every page renders. The open items
are of three kinds — cosmetic (F2), design choices already made deliberately (F4–F6), and operational
readiness that M12 exists to close (F1, backups, deployment, UAT). On first pass I also flagged a
missing upload validation (F7) which turned out to be wrong on closer reading; the correction is in the
report rather than quietly dropped. The one item I would not sign off
as-is is **F3**: an unexplained UI-binding failure that I worked around rather than fixed, because the
next person to add interactivity to a page body may lose an afternoon to it.
