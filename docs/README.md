# AXERP — documentation

Four documents, three audiences. Read the row that matches you.

| Document | Audience | What it answers |
| :-- | :-- | :-- |
| **HANDBOOK.md** | **End users** (Owner, Admin/CS, HR, technicians) — *not* DevOps | "How do I give THR?", "Where do I record a payment?", "Why can't this person open that page?" |
| **RUNBOOK.md** | **Junior DevOps** can follow it top to bottom; seniors use §1, §6–§8 | "How do I install this?", "It is down — what now?", "How do I deploy a change and undo it?" |
| **ARCHITECTURE.md** | **Senior DevOps** (junior: read §1–§3) | "What are the moving parts?", "Where does state live?", "What breaks if I scale this?" |
| **../interim_report.md** | Whoever owns the risk | The last full audit: what was verified, what failed, what is still open |

**New to this system?** Read ARCHITECTURE.md §1–§3 (fifteen minutes), then RUNBOOK.md §1–§5.
**On call at 3am?** RUNBOOK.md §8 is the incident playbook, then §6 for health and logs.
**Deploying?** RUNBOOK.md §2 (install), §6 (upgrade), and the review checklist in §10.

Three rules that apply to everything below:

1. **Never connect the application as `erp_owner`.** It is the migration/backup role. The app must use
   `erp_app`; RLS does not apply to the table owner, so pointing the app at the owner silently disables
   tenant isolation.
2. **Never edit a migration that has already run.** The runner records it in `schema_migrations` and will
   not re-run it. Add a new file.
3. **Take a dump before anything risky** (`make backup`); the restore path is proven, the reverse is not.
