package web

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"
	"github.com/alexedwards/scs/postgresstore"
	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver for the session store

	"axerp/internal/modules/attendance"
	"axerp/internal/modules/customers"
	"axerp/internal/modules/fees"
	"axerp/internal/modules/finance"
	"axerp/internal/modules/hr"
	"axerp/internal/modules/identity"
	"axerp/internal/modules/inventory"
	"axerp/internal/modules/notify"
	"axerp/internal/modules/payroll"
	"axerp/internal/modules/requests"
	"axerp/internal/modules/sales"
	"axerp/internal/modules/settings"
	"axerp/internal/modules/tickets"
	"axerp/internal/platform/audit"
	"axerp/internal/platform/authn"
	"axerp/internal/platform/authz"
	"axerp/internal/platform/config"
	"axerp/internal/platform/db"
	"axerp/internal/platform/period"
	"axerp/internal/platform/storage"
	"axerp/web/views"
)

const (
	sessionUserID   = "uid"
	sessionTenantID = "tid"
)

// App wires configuration, stores, sessions and routes.
type App struct {
	Cfg        config.Config
	DB         *db.DB
	Sessions   *scs.SessionManager
	Identity   *identity.Store
	Settings   *settings.Store
	HR         *hr.Store
	Attendance *attendance.Store
	Requests   *requests.Store
	Payroll    *payroll.Store
	Customers  *customers.Store
	Inventory  *inventory.Store
	Notify     *notify.Service
	Tickets    *tickets.Store
	Sales      *sales.Store
	Finance    *finance.Store
	Fees       *fees.Store
	Files      storage.Storage
	Router     chi.Router

	sqlDB *sql.DB

	companyMu    sync.Mutex
	companyCache map[int64]companyCacheEntry
}

// companyCacheEntry avoids a settings read on every page render; the company
// branding changes rarely, and SettingsSave invalidates this cache immediately.
type companyCacheEntry struct {
	company   settings.Company
	fetchedAt time.Time
}

func NewApp(cfg config.Config, database *db.DB) (*App, error) {
	sqlDB, err := sql.Open("pgx", cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(4)

	sessions := scs.New()
	sessions.Store = postgresstore.New(sqlDB)
	sessions.Lifetime = 8 * time.Hour
	sessions.IdleTimeout = 8 * time.Hour
	sessions.Cookie.Name = "ax_session"
	sessions.Cookie.Path = "/"
	sessions.Cookie.HttpOnly = true
	sessions.Cookie.SameSite = http.SameSiteLaxMode
	sessions.Cookie.Secure = !cfg.IsDev()

	notifyService := &notify.Service{DB: database, Settings: &settings.Store{DB: database}}

	app := &App{
		Cfg:        cfg,
		DB:         database,
		Sessions:   sessions,
		Identity:   &identity.Store{DB: database},
		Settings:   &settings.Store{DB: database},
		HR:         &hr.Store{DB: database},
		Attendance: &attendance.Store{DB: database},
		Requests:   &requests.Store{DB: database, Notify: notifyService},
		Payroll:    &payroll.Store{DB: database},
		Customers:  &customers.Store{DB: database},
		Inventory:  &inventory.Store{DB: database},
		Notify:     notifyService,
		Tickets:    &tickets.Store{DB: database, Notify: notifyService},
		Sales:      &sales.Store{DB: database, Notify: notifyService},
		Finance:    &finance.Store{DB: database, Notify: notifyService},
		Fees:       &fees.Store{DB: database},
		Files:      storage.NewLocal(cfg.StorageRoot),
		sqlDB:      sqlDB,
	}
	// Approved leave is stamped into attendance inside the approval transaction.
	app.Requests.MarkLeaveInTx = app.Attendance.MarkLeaveInTx
	// An approved claim is reimbursed from operational cash in the same transaction,
	// rather than waiting for the next payroll run (client decision).
	app.Requests.PayClaimInTx = func(ctx context.Context, q db.Querier, tenantID int64,
		p requests.ClaimPayment, actor requests.ActorInfo) (int64, error) {
		if err := app.Finance.PostClaimPayoutInTx(ctx, q, tenantID, p.ClaimID, p.Amount,
			p.PaidAt, p.EmployeeName, p.Description,
			finance.Actor{ID: actor.ID, Name: actor.Name}); err != nil {
			return 0, err
		}
		return app.Finance.CashTransactionIDForRef(ctx, q, tenantID, "claim", p.ClaimID)
	}
	// Consuming material on a work order posts the stock ledger entry in the same
	// transaction, so the job and the warehouse never disagree.
	app.Sales.Inventory = app.Inventory
	// Customer payments and salary payments are booked into the money books in the
	// same transaction that records them, so the ledger is never behind.
	app.Sales.Ledger = app.Finance
	app.Payroll.Ledger = app.Finance
	// A fee payout leaves the operational cash book (client decision).
	app.Fees.Ledger = app.Finance

	// Fingerprint the built bundle so the layout links versioned asset URLs.
	views.VersionAssets()

	app.Router = app.routes()
	return app, nil
}

// staticHandler serves the built frontend. "no-cache" (not "no-store") means the
// browser must revalidate but usually gets a cheap 304, and a rebuilt bundle is always
// picked up on the next load.
func staticHandler(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	}))
}

func (a *App) Close() {
	if a.sqlDB != nil {
		_ = a.sqlDB.Close()
	}
}

func (a *App) routes() chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(requestLogger)
	r.Use(middleware.Recoverer)
	// Sessions wrap CSRF: the token lives in the session, so the session must be
	// loaded first (and the CSRF failure page renders inside the normal shell).
	r.Use(a.Sessions.LoadAndSave)
	r.Use(a.csrfProtect)

	// The session store adds `Cache-Control: no-cache="Set-Cookie"`, which on its own
	// permits reuse without revalidation — that is what let a browser keep serving the
	// previous bundle after a rebuild. staticHandler adds the unqualified `no-cache`
	// beside it, and the layout links fingerprinted URLs, so a new build is picked up.
	// The backup script reports its outcome here. It stays inside the middleware stack —
	// chi requires all middlewares to be registered before any route — and the CSRF layer
	// lets it through on the shared bearer secret instead of a session token.
	r.Post("/internal/backup-alert", a.BackupAlert)

	r.Handle("/static/*", staticHandler(views.StaticDir()))
	r.Get("/branding/favicon", a.BrandingFavicon)
	r.Get("/favicon.ico", a.BrandingFavicon)
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	r.Get("/login", a.LoginPage)
	r.Post("/login", a.LoginSubmit)
	r.Post("/logout", a.Logout)
	r.Get("/forgot-password", a.ForgotPassword)

	r.Group(func(r chi.Router) {
		r.Use(a.authenticate)

		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, landingPath(a.principal(r).Permissions), http.StatusSeeOther)
		})

		r.With(a.Require("dash.dashboard.view")).Get("/dashboard", a.Dashboard)
		r.Group(func(r chi.Router) {
			r.Use(a.Require("dash.report.view"))
			r.Get("/reports", a.Reports)
			r.Get("/reports/tickets.csv", a.ReportsTicketsCSV)
			r.Get("/reports/sales-orders.csv", a.ReportsSalesCSV)
			r.Get("/reports/funnel.csv", a.ReportsFunnelCSV)
			r.Get("/reports/technicians.csv", a.ReportsTechniciansCSV)
			r.Get("/reports/kasbon.csv", a.ReportsKasbonCSV)
			r.Get("/reports/inventory.csv", a.ReportsInventoryCSV)
			r.Get("/reports/packages.csv", a.ReportsPackagesCSV)
			r.Get("/reports/payroll.csv", a.ReportsPayrollCSV)
		})

		// Profile & password are always reachable (also when a password change
		// is forced) so the user is never locked out of the shell.
		r.Get("/profile", a.Profile)
		r.Post("/profile", a.ProfileUpdate)
		r.Get("/profile/password", a.PasswordForm)
		r.Post("/profile/password", a.PasswordChange)

		r.Group(func(r chi.Router) {
			r.Use(a.Require("sys.user.view"))
			r.Get("/users", a.UsersList)
			r.Get("/users/{id}", a.UserDetail)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("sys.user.manage"))
			r.Post("/users", a.UserCreate)
			r.Post("/users/{id}", a.UserUpdate)
			r.Post("/users/{id}/password", a.UserResetPassword)
			r.Post("/users/{id}/permissions", a.UserPermissionsSave)
		})

		r.Group(func(r chi.Router) {
			r.Use(a.Require("sys.role.view"))
			r.Get("/roles", a.RolesList)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("sys.role.manage"))
			r.Post("/roles", a.RoleCreate)
			r.Post("/roles/{id}", a.RoleUpdate)
			r.Post("/roles/{id}/permissions", a.RolePermissionsSave)
			r.Post("/roles/{id}/delete", a.RoleDelete)
		})

		r.Group(func(r chi.Router) {
			r.Use(a.Require("sys.settings.view"))
			r.Get("/settings", a.SettingsPage)
		})
		r.With(a.Require("sys.settings.write")).Post("/settings/{section}", a.SettingsSave)

		r.With(a.Require("sys.audit.view")).Get("/audit-log", a.AuditLog)

		// HR core (M2): employees, departments, positions, shifts.
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.employee.view"))
			r.Get("/employees", a.EmployeesList)
			r.Get("/employees/export.csv", a.EmployeesExport)
			r.Get("/employees/{id}", a.EmployeeDetail)
		})
		r.With(a.Require("hr.employee.manage")).Get("/employees/new", a.EmployeeNew)
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.employee.manage"))
			r.Post("/employees", a.EmployeeCreate)
			r.Post("/employees/{id}", a.EmployeeUpdate)
			r.Post("/employees/{id}/shift", a.EmployeeShiftSave)
			r.Post("/employees/{id}/archive", a.EmployeeArchive)
		})
		r.With(a.Require("hr.shift.manage")).Get("/hr/master", a.HRMaster)
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.shift.manage"))
			r.Post("/hr/departments", a.DepartmentSave)
			r.Post("/hr/departments/{id}/delete", a.DepartmentDelete)
			r.Post("/hr/positions", a.PositionSave)
			r.Post("/hr/positions/{id}/delete", a.PositionDelete)
			r.Post("/hr/shifts", a.ShiftSave)
			r.Post("/hr/shifts/{id}/delete", a.ShiftDelete)
		})

		// Attendance (M3): self-service clock station + offline sync + files.
		// Uploaded files are reachable by anyone signed in: FileServe applies the
		// real check (uploader, HR, or the employee the record belongs to). Gating
		// the route itself would lock out roles that legitimately own uploads.
		r.Get("/files/{id}", a.FileServe)

		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.attendance.view"))
			r.Get("/attendance", a.AttendanceMine)
			r.Post("/attendance/clock", a.AttendanceClock)
			r.Post("/attendance/corrections", a.AttendanceCorrectionRequest)
		})
		r.With(a.Require("hr.attendance.offline")).Post("/attendance/sync", a.AttendanceSync)

		// Requests & approvals (M4): leave, claims, kasbon + the approval engine.
		r.Group(func(r chi.Router) {
			// Any signed-in user may submit; hr.request.view is accepted as well so
			// tenants granted the older key are not locked out.
			r.Use(a.RequireAny("hr.request.submit", "hr.request.view"))
			r.Get("/requests", a.RequestsMine)
			r.Post("/requests/leave", a.LeaveCreate)
			r.Post("/requests/claim", a.ClaimCreate)
			r.Post("/requests/kasbon", a.KasbonCreate)
			r.Post("/requests/{id}/cancel", a.RequestCancel)
			r.Get("/requests/{id}", a.RequestDetail)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.request.manage"))
			r.Get("/requests/approvals", a.ApprovalsInbox)
			r.Post("/requests/{id}/decide", a.RequestDecide)
		})

		// Payroll (M5): runs, payslips (HTML + PDF), components.
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.payroll.view"))
			r.Get("/payroll", a.PayrollRuns)
			r.Get("/payroll/runs/{period}", a.PayrollRunDetail)
			r.Get("/payslips", a.MyPayslips)
			r.Get("/payslips/{id}", a.PayslipView)
			r.Get("/payslips/{id}/pdf", a.PayslipPDF)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.payroll.run"))
			r.Post("/payroll/runs", a.PayrollGenerate)
			r.Post("/payroll/runs/{period}/finalize", a.PayrollFinalize)
			r.Post("/payroll/runs/{period}/adjustments", a.PayrollAdjustmentAdd)
			r.Post("/payroll/adjustments/{period}/{id}/delete", a.PayrollAdjustmentDelete)
			r.Get("/payroll/runs/{period}/export.csv", a.PayrollExport)
			r.Get("/payroll/runs/{period}/payslips", a.PayrollBatchPayslips)
			r.Get("/payroll/runs/{period}/bank.csv", a.PayrollBankExport)
		})
		// Declaring that salaries were paid moves real money out of the owner's
		// wallet, so it is owner-only (fin.payroll.pay), not part of hr.payroll.run.
		r.Group(func(r chi.Router) {
			r.Use(a.Require("fin.payroll.pay"))
			r.Post("/payroll/runs/{period}/payments", a.PayrollPaymentRecord)
			r.Post("/payroll/payments/{period}/{id}/delete", a.PayrollPaymentDelete)
		})
		// Incentives: bonuses reach the payslip, commissions deliberately do not.
		r.With(a.Require("hr.bonus.view")).Get("/bonuses", a.BonusesPage)
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.bonus.manage"))
			r.Post("/bonuses", a.BonusGrant)
			r.Post("/bonuses/{id}/cancel", a.BonusCancel)
		})
		r.With(a.Require("hr.fee.view")).Get("/fees", a.FeesPage)
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.fee.manage"))
			r.Post("/fees/entitlements", a.FeeEntitlementAdd)
			r.Post("/fees/payouts", a.FeePayoutRequest)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.fee.approve"))
			r.Post("/fees/payouts/{id}/approve", a.FeePayoutApprove)
			r.Post("/fees/payouts/{id}/reject", a.FeePayoutReject)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.fee.pay"))
			r.Post("/fees/payouts/{id}/pay", a.FeePayoutPay)
			r.Post("/fees/payouts/{id}/void", a.FeePayoutVoid)
		})
		// Self-service: a person sees and requests only their own fees.
		r.Get("/my-fees", a.MyFeesPage)
		r.Post("/my-fees/payouts", a.MyFeePayoutRequest)
		r.Post("/my-fees/payouts/{id}/cancel", a.MyFeePayoutCancel)

		// Customers (M6): directory, packages, prospects, CSV import, autocomplete.
		r.Group(func(r chi.Router) {
			r.Use(a.Require("crm.customer.view"))
			r.Get("/customers", a.CustomersList)
			r.Get("/customers/export.csv", a.CustomersExport)
			r.Get("/customers/{id}", a.CustomerDetail)
			r.Get("/api/customers/search", a.CustomersSearch)
		})
		// Inventory (M7): items, stock ledger, stock opname.
		// Ticketing (M8) and the WhatsApp gateway panel.
		r.Group(func(r chi.Router) {
			r.Use(a.Require("tkt.ticket.view"))
			r.Get("/tickets", a.TicketsList)
			r.Get("/tickets/new", a.TicketNew)
			r.Get("/tickets/{id}", a.TicketDetail)
			r.Post("/tickets/{id}/claim", a.TicketClaim)
			r.Post("/tickets/{id}/comment", a.TicketComment)
		})
		r.With(a.Require("tkt.ticket.manage")).Post("/tickets", a.TicketCreate)
		r.Group(func(r chi.Router) {
			r.Use(a.Require("tkt.ticket.claim"))
			r.Post("/tickets/{id}/done", a.TicketDone)
		})
		r.With(a.Require("tkt.ticket.manage")).Post("/tickets/{id}/cancel", a.TicketCancel)

		r.Group(func(r chi.Router) {
			r.Use(a.Require("sys.settings.view"))
			r.Get("/settings/whatsapp", a.WhatsAppPanel)
			r.Get("/settings/whatsapp/templates", a.WhatsAppTemplatesPage)
			r.Get("/settings/whatsapp/log", a.WhatsAppLogPage)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("sys.settings.write"))
			r.Post("/settings/whatsapp/config", a.WhatsAppConfigSave)
			r.Post("/settings/whatsapp/templates", a.WhatsAppTemplateSave)
			r.Post("/settings/whatsapp/test", a.WhatsAppTest)
			r.Post("/settings/whatsapp/process", a.WhatsAppProcess)
		})

		r.Group(func(r chi.Router) {
			r.Use(a.Require("inv.item.view"))
			r.Get("/inventory", a.InventoryList)
			r.Get("/inventory/movements", a.MovementsList)
			r.Get("/inventory/opname", a.OpnameList)
			r.Get("/inventory/opname/{id}", a.OpnameDetail)
			r.Get("/inventory/opname/{id}/variance.csv", a.OpnameVarianceCSV)
			r.Get("/inventory/{id}", a.ItemDetail)
			r.Get("/inventory/{id}/card", a.ItemCard)
			r.Get("/inventory/{id}/card.csv", a.ItemCardCSV)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("inv.item.write"))
			r.Get("/inventory/new", a.ItemNew)
			r.Get("/inventory/master", a.InventoryMaster)
			r.Post("/inventory", a.ItemCreate)
			r.Post("/inventory/{id}", a.ItemUpdate)
			r.Post("/inventory/{id}/archive", a.ItemArchive)
			r.Post("/inventory/categories", a.CategorySave)
			r.Post("/inventory/categories/{id}/delete", a.CategoryDelete)
			r.Post("/inventory/units", a.UnitSave)
			r.Post("/inventory/units/{id}/delete", a.UnitDelete)
		})
		r.With(a.Require("inv.stock.write")).Post("/inventory/stock", a.StockPost)
		r.Group(func(r chi.Router) {
			r.Use(a.Require("inv.opname.manage"))
			r.Post("/inventory/opname", a.OpnameCreate)
			r.Post("/inventory/opname/{id}/counts", a.OpnameSaveCounts)
			r.Post("/inventory/opname/{id}/approve", a.OpnameApprove)
			r.Post("/inventory/opname/{id}/cancel", a.OpnameCancel)
		})

		// Company assets (M7).
		r.Group(func(r chi.Router) {
			r.Use(a.Require("ast.asset.view"))
			r.Get("/assets", a.AssetsList)
			r.Get("/assets/{id}", a.AssetDetail)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("ast.asset.manage"))
			r.Get("/assets/new", a.AssetNew)
			r.Get("/assets/master", a.AssetMaster)
			r.Post("/assets", a.AssetCreate)
			r.Post("/assets/{id}", a.AssetUpdate)
			r.Post("/assets/{id}/archive", a.AssetArchive)
			r.Post("/assets/{id}/assign", a.AssetAssign)
			r.Post("/assets/{id}/return", a.AssetReturn)
			r.Post("/assets/categories", a.AssetCategorySave)
			r.Post("/assets/categories/{id}/delete", a.AssetCategoryDelete)
		})

		r.Group(func(r chi.Router) {
			r.Use(a.Require("crm.customer.write"))
			r.Get("/customers/new", a.CustomerNew)
			r.Get("/customers/packages", a.CustomerPackages)
			r.Get("/customers/prospects", a.CustomerProspects)
			r.Post("/customers", a.CustomerCreate)
			r.Post("/customers/{id}", a.CustomerUpdate)
			r.Post("/customers/{id}/archive", a.CustomerArchive)
			r.Post("/customers/packages", a.PackageSave)
			r.Post("/customers/packages/{id}/delete", a.PackageDelete)
			r.Post("/customers/prospects", a.ProspectSave)
			r.Post("/customers/prospects/{id}/delete", a.ProspectDelete)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("crm.customer.import"))
			r.Get("/customers/import", a.CustomerImportForm)
			r.Get("/customers/import/{id}", a.CustomerImportPreview)
			r.Post("/customers/import", a.CustomerImportUpload)
			r.Post("/customers/import/{id}/apply", a.CustomerImportApply)
			r.Post("/customers/import/{id}/cancel", a.CustomerImportCancel)
		})

		// Sales orders (M9): new-customer pipeline, manual coverage check, then
		// conversion into a work order.
		r.Group(func(r chi.Router) {
			r.Use(a.Require("sls.order.view"))
			r.Get("/sales-orders", a.SalesOrders)
			r.Get("/sales-orders/new", a.SalesOrderNew)
			r.Get("/sales-orders/{id}", a.SalesOrderDetail)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("sls.order.manage"))
			r.Post("/sales-orders", a.SalesOrderCreate)
			r.Post("/sales-orders/{id}", a.SalesOrderUpdate)
			r.Post("/sales-orders/{id}/coverage", a.SalesOrderCoverage)
			r.Post("/sales-orders/{id}/convert", a.SalesOrderConvert)
			r.Post("/sales-orders/{id}/prospect", a.SalesOrderProspect)
			r.Post("/sales-orders/{id}/cancel", a.SalesOrderCancel)
			r.Post("/sales-orders/{soID}/payments/{id}/delete", a.SalesOrderPaymentDelete)
			r.Post("/sales-orders/{id}/payments", a.SalesOrderPayment)
		})

		// Finance (M10): the operational cash book.
		r.Group(func(r chi.Router) {
			r.Use(a.Require("fin.cash.view"))
			r.Get("/finance", a.FinanceCash)
			r.Get("/finance/export.csv", a.FinanceCashExport)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("fin.cash.write"))
			r.Post("/finance", a.FinanceCashCreate)
			r.Post("/finance/categories", a.FinanceCategorySave)
			r.Post("/finance/categories/{id}/delete", a.FinanceCategoryDelete)
			r.Post("/finance/{id}/void", a.FinanceCashVoid)
		})

		// Recurring bills + reminders.
		r.With(a.Require("fin.bill.view")).Get("/finance/bills", a.FinanceBills)
		r.Group(func(r chi.Router) {
			r.Use(a.Require("fin.bill.manage"))
			r.Post("/finance/bills", a.FinanceBillSave)
			r.Post("/finance/bills/{id}/pay", a.FinanceBillPay)
			r.Post("/finance/bills/{id}/delete", a.FinanceBillDelete)
			r.Post("/finance/bills/{id}/remind", a.FinanceBillRemind)
		})

		// The owner's private book, including the injection bridge.
		r.With(a.Require("fin.owner.view")).Get("/finance/owner", a.FinanceOwner)
		r.Group(func(r chi.Router) {
			r.Use(a.Require("fin.owner.write"))
			r.Post("/finance/owner", a.FinanceOwnerCreate)
			r.Post("/finance/owner/inject", a.FinanceOwnerInject)
			r.Post("/finance/owner/{id}/void", a.FinanceOwnerVoid)
		})

		// Work orders (M9): schedule, technicians, materials, NOC data, activation.
		r.Group(func(r chi.Router) {
			r.Use(a.Require("wo.order.view"))
			r.Get("/work-orders", a.WorkOrders)
			r.Get("/work-orders/{id}", a.WorkOrderDetail)
		})
		// Each work-order action has its own permission. `wo.order.manage` still
		// satisfies all of them, so admin and owner keep the full set while a
		// technician can be limited to the field work (materials, notes, photo).
		r.Group(func(r chi.Router) {
			r.Use(a.RequireAny("wo.order.manage", "wo.order.schedule"))
			r.Post("/work-orders/{id}/technicians", a.WorkOrderAssign)
			r.Post("/work-orders/{id}/schedule", a.WorkOrderSchedule)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.RequireAny("wo.order.manage", "wo.material.write"))
			r.Post("/work-orders/{id}/materials", a.WorkOrderMaterial)
			r.Post("/work-orders/{id}/materials/{lineID}/delete", a.WorkOrderMaterialDelete)
		})
		r.With(a.RequireAny("wo.order.manage", "wo.order.notes")).
			Post("/work-orders/{id}/notes", a.WorkOrderNotes)
		r.With(a.RequireAny("wo.order.manage", "wo.order.technical")).
			Post("/work-orders/{id}/technical", a.WorkOrderTechnical)
		r.With(a.RequireAny("wo.order.manage", "wo.order.activate")).
			Post("/work-orders/{id}/activate", a.WorkOrderActivate)
		r.With(a.RequireAny("wo.order.manage", "wo.order.asset")).
			Post("/work-orders/{id}/assets", a.WorkOrderAsset)
		r.With(a.RequireAny("wo.order.manage", "wo.order.cancel")).
			Post("/work-orders/{id}/cancel", a.WorkOrderCancel)

		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.payroll.settings"))
			r.Get("/payroll/components", a.PayrollComponents)
			r.Post("/payroll/components", a.PayrollComponentSave)
			r.Post("/payroll/components/{id}/delete", a.PayrollComponentDelete)
			r.Post("/payroll/assignments", a.PayrollAssignmentAdd)
			r.Post("/payroll/assignments/{id}/delete", a.PayrollAssignmentDelete)
		})
		r.Group(func(r chi.Router) {
			r.Use(a.Require("hr.attendance.manage"))
			r.Get("/attendance/recap", a.AttendanceRecap)
			r.Get("/attendance/export.csv", a.AttendanceExport)
			r.Get("/attendance/records/{id}", a.AttendanceRecordEdit)
			r.Post("/attendance/records/{id}", a.AttendanceRecordUpdate)
			r.Post("/attendance/corrections/{id}/decide", a.AttendanceCorrectionDecide)
		})

		// Remaining sidebar routes render the "coming soon" placeholder behind
		// their permission, so navigation never dead-ends or over-exposes.
		// Routes marked Real are already registered above and are skipped.
		for _, section := range views.Nav {
			for _, item := range section.Items {
				if item.Real {
					continue
				}
				r.With(a.Require(item.Perm)).Get(item.Href, a.Placeholder(item.Label))
			}
		}
	})

	return r
}

// ---------------------------------------------------------------- middleware

// authenticate resolves the session into an authn.Principal in the request
// context, enforcing active state and forced password rotation.
func (a *App) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID := a.Sessions.GetInt64(r.Context(), sessionUserID)
		tenantID := a.Sessions.GetInt64(r.Context(), sessionTenantID)
		if userID == 0 || tenantID == 0 {
			a.redirectToLogin(w, r)
			return
		}

		user, err := a.Identity.GetUser(r.Context(), tenantID, userID)
		if err != nil || !user.IsActive {
			_ = a.Sessions.Destroy(r.Context())
			a.redirectToLogin(w, r)
			return
		}

		perms, err := a.Identity.EffectivePermissions(r.Context(), tenantID, userID)
		if err != nil {
			slog.Error("resolve permissions", "user", userID, "err", err)
			a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat hak akses.")
			return
		}

		principal := authn.Principal{
			UserID:             user.ID,
			TenantID:           user.TenantID,
			Username:           user.Username,
			Name:               user.Name,
			Initials:           user.Initials,
			RoleLabel:          strings.Join(user.RoleNames, ", "),
			RoleCodes:          user.RoleCodes,
			MustChangePassword: user.MustChangePassword,
			Permissions:        perms,
		}

		if principal.MustChangePassword {
			switch r.URL.Path {
			case "/profile/password", "/logout":
			default:
				a.flash(r, "warning", "Silakan ganti password Anda terlebih dahulu.")
				http.Redirect(w, r, "/profile/password", http.StatusSeeOther)
				return
			}
		}

		next.ServeHTTP(w, r.WithContext(authn.WithPrincipal(r.Context(), principal)))
	})
}

// RequireAny guards a route with any one of several permissions. It exists for
// permissions that were split after tenants had already been granted the old key,
// so an existing grant keeps working instead of silently locking somebody out.
func (a *App) RequireAny(perms ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, ok := authn.FromContext(r.Context()); ok {
				for _, perm := range perms {
					if p.Permissions.Has(perm) {
						next.ServeHTTP(w, r)
						return
					}
				}
			}
			a.renderError(w, r, http.StatusForbidden,
				"Akses ditolak",
				"Anda tidak memiliki izin untuk membuka halaman ini. Hubungi administrator bila ini keliru.")
		})
	}
}

// landingPath returns the first sidebar destination the permission set can open.
//
// Sending everybody to /dashboard looked fine until a role without
// dash.dashboard.view signed in: freelance landed on a 403. The sidebar order is the
// right order here because it is already the curated "what matters first" order.
func landingPath(perms authz.Set) string {
	for _, section := range views.Nav {
		for _, item := range section.Items {
			if item.Perm == "" || perms.Has(item.Perm) {
				return item.Href
			}
		}
	}
	return "/profile"
}

// Require guards a route with a single permission.
func (a *App) Require(perm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := authn.FromContext(r.Context())
			if !ok || !p.Permissions.Has(perm) {
				a.renderError(w, r, http.StatusForbidden,
					"Akses ditolak",
					"Anda tidak memiliki izin untuk membuka halaman ini. Hubungi administrator bila ini keliru.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ---------------------------------------------------------------- helpers

func (a *App) render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := c.Render(r.Context(), w); err != nil {
		slog.Error("render failed", "path", r.URL.Path, "err", err)
	}
}

// page builds the shell view model: signed-in user, permissions, CSRF token and
// any flash message left by the previous request.
func (a *App) page(r *http.Request, title, active string) views.Page {
	p := views.Page{
		Title:     title,
		Active:    active,
		CSRFToken: a.csrfToken(r),
		Path:      r.URL.Path,
		Query:     r.URL.Query(),
	}
	// The topbar date chip and the bell report the current page's period and real
	// outstanding work; both are cheap enough to resolve per request.
	loc := jakartaLocation()
	now := time.Now().In(loc)
	p.Period = period.For(period.Parse(r.URL.Query().Get("period")),
		period.ParseKey(r.URL.Query().Get("ref"), loc, now))

	if principal, ok := authn.FromContext(r.Context()); ok {
		p.Notif = a.notifSummary(r, principal)
		p.User = views.User{
			Username: principal.Username,
			Name:     principal.Name,
			Role:     principal.RoleLabel,
			Initials: principal.Initials,
		}
		p.Perm = principal.Permissions
	}
	p.FlashKind, p.FlashMsg = a.popFlash(r)
	if principal, ok := authn.FromContext(r.Context()); ok {
		company := a.companySettings(r.Context(), principal.TenantID)
		p.Company = company.Name
		p.Brand = brandFromCompany(company)
	}
	return p
}

// companySettings resolves the tenant's company settings for the shell header,
// tab title, favicon and print header, caching it briefly so it costs nothing
// per page. A failed read is not cached.
func (a *App) companySettings(ctx context.Context, tenantID int64) settings.Company {
	if tenantID <= 0 {
		return settings.Defaults().Company
	}
	a.companyMu.Lock()
	if entry, ok := a.companyCache[tenantID]; ok && time.Since(entry.fetchedAt) < 10*time.Minute {
		a.companyMu.Unlock()
		return entry.company
	}
	a.companyMu.Unlock()

	all, err := a.Settings.Load(ctx, tenantID)
	if err != nil {
		slog.Error("page: company settings", "err", err)
		return settings.Company{}
	}

	a.companyMu.Lock()
	if a.companyCache == nil {
		a.companyCache = map[int64]companyCacheEntry{}
	}
	a.companyCache[tenantID] = companyCacheEntry{company: all.Company, fetchedAt: time.Now()}
	a.companyMu.Unlock()
	return all.Company
}

func (a *App) invalidateCompanyCache(tenantID int64) {
	a.companyMu.Lock()
	delete(a.companyCache, tenantID)
	a.companyMu.Unlock()
}

func (a *App) defaultTenantID(ctx context.Context) int64 {
	var tenantID int64
	if err := a.DB.Pool.QueryRow(ctx,
		`SELECT id FROM tenants WHERE status = 'active' ORDER BY id LIMIT 1`).Scan(&tenantID); err != nil {
		return 0
	}
	return tenantID
}

func brandFromCompany(c settings.Company) views.Brand {
	b := views.Brand{
		Title:    strings.TrimSpace(c.AppTitle),
		Header:   strings.TrimSpace(c.HeaderTitle),
		Subtitle: strings.TrimSpace(c.HeaderSubtitle),
	}
	if b.Title == "" && strings.TrimSpace(c.Name) != "" {
		b.Title = strings.TrimSpace(c.Name)
	}
	if b.Header == "" && strings.TrimSpace(c.Name) != "" {
		b.Header = strings.TrimSpace(c.Name)
	}
	if strings.TrimSpace(c.FaviconKey) != "" {
		b.FaviconMime = strings.TrimSpace(c.FaviconMime)
		if b.FaviconMime == "" {
			b.FaviconMime = "image/png"
		}
		if v := strings.TrimSpace(c.FaviconVersion); v != "" {
			b.FaviconURL = "/branding/favicon?v=" + v
		} else {
			b.FaviconURL = "/branding/favicon"
		}
	}
	b.Monogram = brandMonogram(b.HeaderText())
	return b
}

func brandMonogram(name string) string {
	words := strings.Fields(name)
	switch len(words) {
	case 0:
		return "Ax"
	case 1:
		runes := []rune(words[0])
		if len(runes) >= 2 {
			return string(runes[:2])
		}
		return string(runes)
	default:
		first := []rune(words[0])[0]
		second := []rune(words[1])[0]
		return strings.ToUpper(string([]rune{first, second}))
	}
}

func (a *App) guestPage(r *http.Request, title string) views.Page {
	kind, msg := a.popFlash(r)
	company := a.companySettings(r.Context(), a.defaultTenantID(r.Context()))
	return views.Page{
		Title:     title,
		CSRFToken: a.csrfToken(r),
		FlashKind: kind,
		FlashMsg:  msg,
		Company:   company.Name,
		Brand:     brandFromCompany(company),
	}
}

// plainPage builds a page model without touching the session — used by error
// paths that may run before the session middleware (e.g. a rejected CSRF token).
func (a *App) plainPage(title string) views.Page {
	p := views.Page{Title: title}
	if a.DB != nil {
		ctx, cancel := contextWithTimeout(context.Background())
		defer cancel()
		company := a.companySettings(ctx, a.defaultTenantID(ctx))
		p.Company = company.Name
		p.Brand = brandFromCompany(company)
	}
	return p
}

func (a *App) flash(r *http.Request, kind, msg string) {
	a.Sessions.Put(r.Context(), "flash_kind", kind)
	a.Sessions.Put(r.Context(), "flash_msg", msg)
}

func (a *App) popFlash(r *http.Request) (string, string) {
	kind := a.Sessions.PopString(r.Context(), "flash_kind")
	msg := a.Sessions.PopString(r.Context(), "flash_msg")
	return kind, msg
}

func (a *App) actor(r *http.Request) identity.ActorInfo {
	principal, ok := authn.FromContext(r.Context())
	info := identity.ActorInfo{Name: "Sistem", IP: audit.ClientIP(r), UserAgent: r.UserAgent()}
	if ok {
		id := principal.UserID
		info.ID = &id
		info.Name = principal.Name
	}
	return info
}

func (a *App) settingsActor(r *http.Request) settings.ActorInfo {
	info := a.actor(r)
	return settings.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}

func (a *App) principal(r *http.Request) authn.Principal {
	p, _ := authn.FromContext(r.Context())
	return p
}

func (a *App) redirectToLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", "/login")
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			slog.Info("request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", ww.Status(),
				"dur_ms", time.Since(start).Milliseconds(),
			)
		}
	})
}

func parseInt64(s string) int64 {
	var n int64
	for _, c := range strings.TrimSpace(s) {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int64(c-'0')
	}
	return n
}

func formInt64List(values []string) []int64 {
	var out []int64
	for _, v := range values {
		if n := parseInt64(v); n > 0 {
			out = append(out, n)
		}
	}
	return out
}

func contextWithTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 10*time.Second)
}

// notifSummary counts the work waiting for this user — open tickets, requests to
// approve, bills falling due — so the bell reports facts instead of the placeholder
// items it used to show. Each count is only computed when the user may act on it.
func (a *App) notifSummary(r *http.Request, principal authn.Principal) views.NotifSummary {
	var out views.NotifSummary
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	seeTickets := principal.Permissions.Has("tkt.ticket.view")
	seeApprovals := principal.Permissions.Has("hr.request.manage")
	seeBills := principal.Permissions.Has("fin.bill.view")
	if !seeTickets && !seeApprovals && !seeBills {
		return out
	}
	out.CanSee = true

	err := a.DB.WithTenant(ctx, principal.TenantID, func(q db.Querier) error {
		var tickets, approvals, bills int
		if err := q.QueryRow(ctx, `
			SELECT CASE WHEN $1 THEN (SELECT count(*) FROM tickets WHERE status IN ('open','in_progress')) ELSE 0 END,
			       CASE WHEN $2 THEN (SELECT count(*) FROM approval_requests WHERE status = 'pending') ELSE 0 END,
			       CASE WHEN $3 THEN (
			           SELECT count(*) FROM bills b
			           WHERE b.active
			             AND b.due_day BETWEEN EXTRACT(day FROM CURRENT_DATE)::int
			                               AND EXTRACT(day FROM CURRENT_DATE)::int + 7
			       ) ELSE 0 END`,
			seeTickets, seeApprovals, seeBills).Scan(&tickets, &approvals, &bills); err != nil {
			return err
		}
		out.OpenTickets, out.PendingApprovals, out.DueBills = tickets, approvals, bills
		return nil
	})
	if err != nil {
		slog.Error("notif summary", "err", err)
	}
	return out
}
