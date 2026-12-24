package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/customers"
	"axerp/internal/modules/identity"
	"axerp/internal/modules/inventory"
	"axerp/internal/modules/sales"
	"axerp/internal/platform/authz"
	"axerp/internal/platform/pagination"
	"axerp/web/views"
)

// SalesOrders is the order queue (GET /sales-orders).
func (a *App) SalesOrders(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	filter := sales.OrderFilter{
		Search:   strings.TrimSpace(r.URL.Query().Get("q")),
		Status:   r.URL.Query().Get("status"),
		Coverage: r.URL.Query().Get("coverage"),
	}

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Sales.CountOrders(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("sales: count", "err", err)
	}
	pager := pagination.New(page, perPage, total)
	filter.Offset = pager.Offset()

	orders, err := a.Sales.ListOrders(r.Context(), principal.TenantID, filter, pager.Limit())
	if err != nil {
		slog.Error("sales: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat sales order.")
		return
	}
	stats, err := a.Sales.OrderStats(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("sales: stats", "err", err)
	}

	a.render(w, r, http.StatusOK, views.SalesOrdersPage(a.page(r, "Sales Order", "/sales-orders"), views.SalesOrdersData{
		Orders:    orders,
		Filter:    filter,
		Stats:     stats,
		Pager:     pager,
		Query:     r.URL.Query(),
		CanManage: principal.Permissions.Has("sls.order.manage"),
	}))
}

// SalesOrderNew renders the create form (GET /sales-orders/new). Query params
// pre-fill the draft, which is how a lead captured on the Prospek page becomes an
// order without being typed in twice.
func (a *App) SalesOrderNew(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if strings.TrimSpace(q.Get("name")) == "" && strings.TrimSpace(q.Get("phone")) == "" {
		a.renderOrderForm(w, r, nil)
		return
	}

	a.renderOrderForm(w, r, &sales.Order{
		CustomerName:    strings.TrimSpace(q.Get("name")),
		CustomerPhone:   strings.TrimSpace(q.Get("phone")),
		CustomerAddress: strings.TrimSpace(q.Get("address")),
		SharelocURL:     strings.TrimSpace(q.Get("shareloc")),
		CoverageNote:    strings.TrimSpace(q.Get("coverage_note")),
	})
}

// SalesOrderCreate stores a new order (POST /sales-orders).
func (a *App) SalesOrderCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	input, msg := orderInputFromForm(r)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, "/sales-orders/new", http.StatusSeeOther)
		return
	}

	id, err := a.Sales.CreateOrder(r.Context(), principal.TenantID, a.salesActor(r), input)
	if err != nil {
		slog.Error("sales: create", "err", err)
		a.flash(r, "danger", "Gagal menyimpan sales order.")
		http.Redirect(w, r, "/sales-orders/new", http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Sales order dibuat. Lakukan cek coverage sebelum konversi ke Work Order.")
	http.Redirect(w, r, "/sales-orders/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// SalesOrderDetail shows one order with its payments (GET /sales-orders/{id}).
func (a *App) SalesOrderDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Sales order tidak ditemukan.")
		return
	}

	order, err := a.Sales.GetOrder(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, sales.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Sales order tidak ditemukan.")
		return
	}
	payments, err := a.Sales.ListPayments(r.Context(), principal.TenantID, id)
	if err != nil {
		slog.Error("sales: payments", "err", err)
	}

	a.renderOrderDetail(w, r, order, payments)
}

// SalesOrderUpdate saves changes (POST /sales-orders/{id}).
func (a *App) SalesOrderUpdate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/sales-orders/" + strconv.FormatInt(id, 10)
	input, msg := orderInputFromForm(r)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	switch err := a.Sales.UpdateOrder(r.Context(), principal.TenantID, id, a.salesActor(r), input); {
	case err == nil:
		a.flash(r, "success", "Sales order diperbarui.")
	case errors.Is(err, sales.ErrNotPending):
		a.flash(r, "warning", "Order yang sudah aktif atau dibatalkan tidak dapat diubah.")
	default:
		slog.Error("sales: update", "err", err)
		a.flash(r, "danger", "Gagal memperbarui sales order.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// SalesOrderCoverage records the manual coverage decision (POST /sales-orders/{id}/coverage).
func (a *App) SalesOrderCoverage(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	covered := r.FormValue("coverage") == "covered"
	revived, err := a.Sales.SetCoverage(r.Context(), principal.TenantID, id, a.salesActor(r), covered,
		strings.TrimSpace(r.FormValue("coverage_note")))
	switch {
	case err == nil && revived:
		a.flash(r, "success", "Jaringan tersedia — order dikembalikan ke antrean pemasangan dan prospeknya ditandai Deal.")
	case err == nil && covered:
		a.flash(r, "success", "Ditandai tercover. Order siap dikonversi ke Work Order.")
	case err == nil:
		a.flash(r, "warning", "Ditandai belum tercover. Gunakan tombol Prospek untuk menyimpan calon pelanggan.")
	default:
		slog.Error("sales: coverage", "err", err)
		a.flash(r, "danger", "Gagal menyimpan hasil cek coverage.")
	}
	http.Redirect(w, r, "/sales-orders/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// SalesOrderPayment records a DP/installment (POST /sales-orders/{id}/payments).
func (a *App) SalesOrderPayment(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := paymentReturnTarget(r, id)
	amount := parseInt64(r.FormValue("amount"))
	if amount <= 0 {
		a.flash(r, "danger", "Nominal pembayaran wajib diisi.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	paidAt := time.Now().In(jakartaLocation())
	if raw := strings.TrimSpace(r.FormValue("paid_at")); raw != "" {
		if parsed, err := time.ParseInLocation("2006-01-02", raw, jakartaLocation()); err == nil {
			paidAt = parsed
		}
	}

	proofID, err := a.saveAttachment(r, principal, "so_payment_proof")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	switch err := a.Sales.AddPayment(r.Context(), principal.TenantID, id, a.salesActor(r), sales.PaymentInput{
		Kind:    normalizeChoice(r.FormValue("kind"), sales.PaymentKinds(), "dp"),
		Amount:  amount,
		PaidAt:  paidAt,
		Method:  normalizeChoice(r.FormValue("method"), []string{"transfer", "cash", "other"}, "transfer"),
		Note:    strings.TrimSpace(r.FormValue("note")),
		ProofID: proofID,
	}); {
	case err == nil:
		a.flash(r, "success", "Pembayaran dicatat.")
	default:
		slog.Error("sales: payment", "err", err)
		a.flash(r, "danger", "Gagal mencatat pembayaran.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// SalesOrderPaymentDelete removes a payment line (POST /sales-orders/payments/{id}/delete).
func (a *App) SalesOrderPaymentDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	orderID := parseInt64(chi.URLParam(r, "soID"))
	target := "/sales-orders/" + strconv.FormatInt(orderID, 10)

	if err := a.Sales.DeletePayment(r.Context(), principal.TenantID, id, a.salesActor(r)); err != nil {
		slog.Error("sales: delete payment", "err", err)
		a.flash(r, "danger", "Gagal menghapus pembayaran.")
	} else {
		a.flash(r, "success", "Pembayaran dihapus.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// SalesOrderConvert turns a covered order into a work order (POST /sales-orders/{id}/convert).
func (a *App) SalesOrderConvert(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	target := "/sales-orders/" + strconv.FormatInt(id, 10)

	woID, err := a.Sales.ConvertToWorkOrder(r.Context(), principal.TenantID, id, a.salesActor(r))
	switch {
	case err == nil:
		a.flash(r, "success", "Work order dibuat. Lanjutkan penugasan teknisi dan pemasangan.")
		http.Redirect(w, r, "/work-orders/"+strconv.FormatInt(woID, 10), http.StatusSeeOther)
	case errors.Is(err, sales.ErrAlreadyConverted):
		a.flash(r, "warning", "Order ini sudah dikonversi menjadi Work Order.")
		http.Redirect(w, r, target, http.StatusSeeOther)
	case errors.Is(err, sales.ErrNotCovered):
		a.flash(r, "danger", "Order belum berstatus tercover. Lakukan cek coverage terlebih dahulu.")
		http.Redirect(w, r, target, http.StatusSeeOther)
	default:
		slog.Error("sales: convert", "err", err)
		a.flash(r, "danger", "Gagal mengonversi sales order.")
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}

// SalesOrderProspect parks an uncovered order as a lead (POST /sales-orders/{id}/prospect).
func (a *App) SalesOrderProspect(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	switch err := a.Sales.MarkProspect(r.Context(), principal.TenantID, id, a.salesActor(r),
		strings.TrimSpace(r.FormValue("reason"))); {
	case err == nil:
		a.flash(r, "success", "Order ditandai prospek dan tercatat di daftar Prospek untuk ekspansi jaringan.")
		http.Redirect(w, r, "/customers/prospects", http.StatusSeeOther)
	case errors.Is(err, sales.ErrAlreadyConverted):
		a.flash(r, "warning", "Order ini sudah dikonversi, tidak bisa jadi prospek.")
		http.Redirect(w, r, "/sales-orders/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	default:
		slog.Error("sales: prospect", "err", err)
		a.flash(r, "danger", "Gagal menandai prospek.")
		http.Redirect(w, r, "/sales-orders/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}

// SalesOrderCancel cancels an order (POST /sales-orders/{id}/cancel).
func (a *App) SalesOrderCancel(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		a.flash(r, "danger", "Alasan pembatalan wajib diisi.")
		http.Redirect(w, r, "/sales-orders/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}

	switch err := a.Sales.CancelOrder(r.Context(), principal.TenantID, id, a.salesActor(r), reason); {
	case err == nil:
		a.flash(r, "warning", "Sales order dibatalkan.")
	case errors.Is(err, sales.ErrAlreadyConverted):
		a.flash(r, "danger", "Order sudah dikonversi; batalkan lewat halaman Work Order.")
	default:
		slog.Error("sales: cancel", "err", err)
		a.flash(r, "danger", "Gagal membatalkan sales order.")
	}
	http.Redirect(w, r, "/sales-orders/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// ---------------------------------------------------------------- work orders

// canWorkOrder reports whether the actor may perform one work-order action. The
// umbrella `wo.order.manage` still covers every action, so splitting the permission
// did not change what an administrator can do.
func canWorkOrder(perms authz.Set, specific string) bool {
	return perms.Has("wo.order.manage") || perms.Has(specific)
}

// woFieldOnly reports an actor whose work is the job itself rather than dispatching it:
// someone without the permission to schedule or run the whole work order.
func woFieldOnly(perms authz.Set) bool {
	return !perms.Has("wo.order.manage") && !perms.Has("wo.order.schedule")
}

// WorkOrders is the installation queue (GET /work-orders).
func (a *App) WorkOrders(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	filter := sales.WOFilter{
		Search: strings.TrimSpace(r.URL.Query().Get("q")),
		Status: r.URL.Query().Get("status"),
	}
	// Field staff open this page to do a job, not to dispatch, so they land on their
	// own assignments. `scope=all` (submitted when they untick the box) shows the queue;
	// `mine=1` is the same filter asked for explicitly.
	switch {
	case r.URL.Query().Get("mine") == "1":
		filter.MineUserID = principal.UserID
		filter.TechnicianID = principal.UserID
	case r.URL.Query().Get("scope") == "all":
		// every work order, as before
	default:
		if woFieldOnly(principal.Permissions) {
			filter.MineUserID = principal.UserID
			filter.TechnicianID = principal.UserID
		}
	}

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Sales.CountWorkOrders(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("wo: count", "err", err)
	}
	pager := pagination.New(page, perPage, total)
	filter.Limit = pager.Limit()
	filter.Offset = pager.Offset()

	orders, err := a.Sales.ListWorkOrders(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("wo: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat work order.")
		return
	}
	stats, err := a.Sales.WOStats(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("wo: stats", "err", err)
	}

	a.render(w, r, http.StatusOK, views.WorkOrdersPage(a.page(r, "Work Order", "/work-orders"), views.WorkOrdersData{
		Orders:    orders,
		Filter:    filter,
		Stats:     stats,
		Pager:     pager,
		Query:     r.URL.Query(),
		CanManage: principal.Permissions.Has("wo.order.manage"),
		MineOnly:  filter.MineUserID > 0,
		FieldOnly: woFieldOnly(principal.Permissions),
	}))
}

// WorkOrderDetail is the installation working screen (GET /work-orders/{id}).
func (a *App) WorkOrderDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Work order tidak ditemukan.")
		return
	}

	order, err := a.Sales.GetWorkOrder(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, sales.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Work order tidak ditemukan.")
		return
	}
	timeline, err := a.Sales.WOTimeline(r.Context(), principal.TenantID, id)
	if err != nil {
		slog.Error("wo: timeline", "err", err)
	}
	users, err := a.Identity.ListUsers(r.Context(), principal.TenantID, "", 0, 0)
	if err != nil {
		slog.Error("wo: users", "err", err)
	}
	// The crew picker lists field staff only: the office roles (HR, CS, staff,
	// owner) have no business being assignable to an installation.
	crew := fieldTeam(users)
	items, err := a.Inventory.ListItems(r.Context(), principal.TenantID, inventory.ItemFilter{ActiveOnly: true})
	if err != nil {
		slog.Error("wo: items", "err", err)
	}
	assets, err := a.Inventory.ListAssets(r.Context(), principal.TenantID, inventory.AssetFilter{})
	if err != nil {
		slog.Error("wo: assets", "err", err)
	}

	// The linked sales order, when there is one: the registration fee and any DP are
	// usually settled at the end of the installation, so the job page has to be able
	// to take that payment without sending the operator to another screen.
	var (
		soOrder    *sales.Order
		soPayments []sales.Payment
	)
	if order.SOID != nil {
		if linked, err := a.Sales.GetOrder(r.Context(), principal.TenantID, *order.SOID); err == nil {
			soOrder = &linked
			if list, err := a.Sales.ListPayments(r.Context(), principal.TenantID, *order.SOID); err == nil {
				soPayments = list
			}
		} else {
			slog.Error("wo: linked sales order", "wo", id, "err", err)
		}
	}

	a.render(w, r, http.StatusOK, views.WorkOrderDetailPage(a.page(r, order.Number, "/work-orders"),
		views.WorkOrderDetailData{
			Order:       order,
			Timeline:    timeline,
			Users:       crew,
			Items:       items,
			Assets:      assets,
			CanManage:   principal.Permissions.Has("wo.order.manage"),
			CanMaterial: canWorkOrder(principal.Permissions, "wo.material.write"),
			CanNotes:    canWorkOrder(principal.Permissions, "wo.order.notes"),
			CanSchedule: canWorkOrder(principal.Permissions, "wo.order.schedule"),
			CanTechnical: canWorkOrder(principal.Permissions,
				"wo.order.technical"),
			CanActivate: canWorkOrder(principal.Permissions, "wo.order.activate"),
			CanAsset:    canWorkOrder(principal.Permissions, "wo.order.asset"),
			CanCancel:   canWorkOrder(principal.Permissions, "wo.order.cancel"),
			SOOrder:     soOrder,
			SOPayments:  soPayments,
			// Recording money against the order is an order permission, not a job one.
			CanPay: principal.Permissions.Has("sls.order.manage"),
			Today:  time.Now().In(jakartaLocation()).Format("2006-01-02T15:04"),
		}))
}

// WorkOrderAssign sets the crew of a job (POST /work-orders/{id}/technicians).
//
// Two shapes share the route: the checkbox list submits `user_ids` (the whole team in
// one save), while the per-technician "Lepas" shortcut submits `user_id` + action.
func (a *App) WorkOrderAssign(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/work-orders/" + strconv.FormatInt(id, 10)

	// Bulk save: the ticked set replaces the current crew.
	if _, bulk := r.Form["user_ids"]; bulk {
		ids := formInt64List(r.Form["user_ids"])
		switch err := a.Sales.SyncTechnicians(r.Context(), principal.TenantID, id, ids, a.salesActor(r)); {
		case err == nil && len(ids) == 0:
			a.flash(r, "warning", "Tim teknisi dikosongkan — belum ada yang ditugaskan.")
		case err == nil:
			a.flash(r, "success", "Tim teknisi disimpan ("+strconv.Itoa(len(ids))+" orang).")
		default:
			slog.Error("wo: sync technicians", "err", err)
			a.flash(r, "danger", "Gagal menyimpan tim teknisi.")
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	userID := parseInt64(r.FormValue("user_id"))
	if userID == 0 {
		a.flash(r, "danger", "Pilih teknisi terlebih dahulu.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.Sales.AssignTechnician(r.Context(), principal.TenantID, id, userID, a.salesActor(r),
		r.FormValue("action") != "remove"); err != nil {
		slog.Error("wo: assign", "err", err)
		a.flash(r, "danger", "Gagal memperbarui penugasan teknisi.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// WorkOrderSchedule sets the installation date (POST /work-orders/{id}/schedule).
func (a *App) WorkOrderSchedule(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/work-orders/" + strconv.FormatInt(id, 10)
	var scheduledAt *time.Time
	if raw := strings.TrimSpace(r.FormValue("scheduled_at")); raw != "" {
		if parsed, err := time.ParseInLocation("2006-01-02T15:04", raw, jakartaLocation()); err == nil {
			scheduledAt = &parsed
		} else {
			a.flash(r, "danger", "Format jadwal tidak valid.")
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
	}

	if err := a.Sales.SaveSchedule(r.Context(), principal.TenantID, id, a.salesActor(r), scheduledAt); err != nil {
		slog.Error("wo: schedule", "err", err)
		a.flash(r, "danger", "Gagal menyimpan jadwal.")
	} else {
		a.flash(r, "success", "Jadwal disimpan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// WorkOrderNotes saves field notes with an optional photo (POST /work-orders/{id}/notes).
func (a *App) WorkOrderNotes(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/work-orders/" + strconv.FormatInt(id, 10)
	fileID, err := a.saveAttachment(r, principal, "wo_photo")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.Sales.SaveInstallNotes(r.Context(), principal.TenantID, id, a.salesActor(r),
		strings.TrimSpace(r.FormValue("install_notes")), fileID); err != nil {
		slog.Error("wo: notes", "err", err)
		a.flash(r, "danger", "Gagal menyimpan catatan.")
	} else {
		a.flash(r, "success", "Catatan lapangan disimpan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// WorkOrderMaterial records material use (POST /work-orders/{id}/materials).
func (a *App) WorkOrderMaterial(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/work-orders/" + strconv.FormatInt(id, 10)
	itemID := parseInt64(r.FormValue("item_id"))
	qty := parseFloatValue(r.FormValue("qty"))
	if itemID == 0 || qty <= 0 {
		a.flash(r, "danger", "Pilih barang dan isi jumlahnya.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	switch err := a.Sales.AddMaterial(r.Context(), principal.TenantID, id, a.salesActor(r), itemID, qty,
		strings.TrimSpace(r.FormValue("note"))); {
	case err == nil:
		a.flash(r, "success", "Material dicatat dan stok berkurang.")
	case errors.Is(err, inventory.ErrInsufficientStock):
		a.flash(r, "danger", err.Error())
	case errors.Is(err, sales.ErrNotPending):
		a.flash(r, "warning", "Work order sudah selesai atau dibatalkan.")
	default:
		slog.Error("wo: material", "err", err)
		a.flash(r, "danger", "Gagal mencatat material.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// WorkOrderMaterialDelete reverses a material line (POST /work-orders/{id}/materials/{lineID}/delete).
func (a *App) WorkOrderMaterialDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	lineID := parseInt64(chi.URLParam(r, "lineID"))
	target := "/work-orders/" + strconv.FormatInt(id, 10)

	if err := a.Sales.RemoveMaterial(r.Context(), principal.TenantID, id, lineID, a.salesActor(r)); err != nil {
		slog.Error("wo: remove material", "err", err)
		a.flash(r, "danger", "Gagal membatalkan material.")
	} else {
		a.flash(r, "success", "Material dibatalkan dan stok dikembalikan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// WorkOrderTechnical is the NOC step (POST /work-orders/{id}/technical).
func (a *App) WorkOrderTechnical(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/work-orders/" + strconv.FormatInt(id, 10)
	if err := a.Sales.SaveTechnical(r.Context(), principal.TenantID, id, a.salesActor(r), sales.TechnicalInput{
		IP:        strings.TrimSpace(r.FormValue("ip_address")),
		PPPoEUser: strings.TrimSpace(r.FormValue("pppoe_user")),
		PPPoEPass: strings.TrimSpace(r.FormValue("pppoe_pass")),
		Router:    strings.TrimSpace(r.FormValue("router")),
		ModemSN:   strings.TrimSpace(r.FormValue("modem_sn")),
	}); err != nil {
		slog.Error("wo: technical", "err", err)
		a.flash(r, "danger", "Gagal menyimpan data NOC.")
	} else {
		a.flash(r, "success", "Data NOC disimpan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// WorkOrderActivate tests and activates the customer (POST /work-orders/{id}/activate).
func (a *App) WorkOrderActivate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/work-orders/" + strconv.FormatInt(id, 10)
	switch err := a.Sales.Activate(r.Context(), principal.TenantID, id, a.salesActor(r),
		strings.TrimSpace(r.FormValue("note"))); {
	case err == nil:
		a.flash(r, "success", "Pelanggan aktif. Notifikasi dikirim ke grup.")
	case errors.Is(err, sales.ErrTechnicalData):
		a.flash(r, "danger", "Isi IP address dan PPPoE user sebelum aktivasi.")
	case errors.Is(err, sales.ErrNotPending):
		a.flash(r, "warning", "Work order ini sudah selesai.")
	default:
		slog.Error("wo: activate", "err", err)
		a.flash(r, "danger", "Gagal mengaktifkan pelanggan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// WorkOrderCancel cancels a job (POST /work-orders/{id}/cancel).
func (a *App) WorkOrderCancel(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/work-orders/" + strconv.FormatInt(id, 10)
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		a.flash(r, "danger", "Alasan pembatalan wajib diisi.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.Sales.CancelWorkOrder(r.Context(), principal.TenantID, id, a.salesActor(r), reason); err != nil {
		a.flash(r, "danger", "Gagal membatalkan work order.")
	} else {
		a.flash(r, "warning", "Work order dibatalkan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// WorkOrderAsset assigns an installed asset to the WO's customer
// (POST /work-orders/{id}/assets).
func (a *App) WorkOrderAsset(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/work-orders/" + strconv.FormatInt(id, 10)
	assetID := parseInt64(r.FormValue("asset_id"))
	if assetID == 0 {
		a.flash(r, "danger", "Pilih aset yang dipasang.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	order, err := a.Sales.GetWorkOrder(r.Context(), principal.TenantID, id)
	if err != nil {
		a.flash(r, "danger", "Work order tidak ditemukan.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	customerID := order.CustomerID
	if err := a.Inventory.AssignAsset(r.Context(), principal.TenantID, assetID, &customerID, &id,
		strings.TrimSpace(r.FormValue("note")), a.inventoryActor(r)); err != nil {
		slog.Error("wo: asset", "err", err)
		a.flash(r, "danger", "Gagal menempatkan aset ke pelanggan.")
	} else {
		a.flash(r, "success", "Aset tercatat terpasang di pelanggan ini.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// ---------------------------------------------------------------- helpers

func (a *App) salesActor(r *http.Request) sales.ActorInfo {
	info := a.actor(r)
	return sales.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}

func orderInputFromForm(r *http.Request) (sales.OrderInput, string) {
	name := strings.TrimSpace(r.FormValue("customer_name"))
	if name == "" {
		return sales.OrderInput{}, "Nama pelanggan wajib diisi."
	}

	input := sales.OrderInput{
		CustomerName:    name,
		CustomerPhone:   strings.TrimSpace(r.FormValue("customer_phone")),
		CustomerAddress: strings.TrimSpace(r.FormValue("customer_address")),
		SharelocURL:     strings.TrimSpace(r.FormValue("shareloc_url")),
		SharelocLat:     parseOptionalFloat(r.FormValue("shareloc_lat")),
		SharelocLng:     parseOptionalFloat(r.FormValue("shareloc_lng")),
		// "none" is a real choice: payments are optional, so an order may declare no
		// arrangement at all. The fallback is "none" so a missing field never invents
		// a payment type the user did not pick.
		PaymentType:    normalizeChoice(r.FormValue("payment_type"), sales.PaymentTypes(), "none"),
		DPAmount:       parseInt64(r.FormValue("dp_amount")),
		TotalAmount:    parseInt64(r.FormValue("total_amount")),
		TechnicianNote: strings.TrimSpace(r.FormValue("technician_note")),
		Notes:          strings.TrimSpace(r.FormValue("notes")),
		CoverageStatus: normalizeChoice(r.FormValue("coverage_status"), []string{"covered", "prospect"}, "prospect"),
		CoverageNote:   strings.TrimSpace(r.FormValue("coverage_note")),
		// Registration is optional, and so is its fee: a client may pay nothing up front.
		WithRegistration: r.FormValue("with_registration") != "",
		RegistrationFee:  parseInt64(r.FormValue("registration_fee")),
	}
	if v := parseInt64(r.FormValue("customer_id")); v > 0 {
		input.CustomerID = &v
	}
	if v := parseInt64(r.FormValue("package_id")); v > 0 {
		input.PackageID = &v
	}
	return input, ""
}

func (a *App) renderOrderForm(w http.ResponseWriter, r *http.Request, order *sales.Order) {
	principal := a.principal(r)

	packages, err := a.Customers.ListPackages(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("order form: packages", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat paket.")
		return
	}
	customerList, err := a.Customers.SearchCustomers(r.Context(), principal.TenantID, "", 25)
	if err != nil {
		slog.Error("order form: customers", "err", err)
	}

	title := "Sales Order Baru"
	if order != nil {
		title = order.Number
	}
	a.render(w, r, http.StatusOK, views.SalesOrderFormPage(
		a.page(r, title, "/sales-orders"), order, packages, customerList))
}

func (a *App) renderOrderDetail(w http.ResponseWriter, r *http.Request, order sales.Order, payments []sales.Payment) {
	principal := a.principal(r)

	packages, err := a.Customers.ListPackages(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("order detail: packages", "err", err)
	}
	customerList, _ := a.Customers.SearchCustomers(r.Context(), principal.TenantID, "", 25)

	a.render(w, r, http.StatusOK, views.SalesOrderDetailPage(
		a.page(r, order.Number, "/sales-orders"), order, payments, packages, customerList,
		principal.Permissions.Has("sls.order.manage")))
}

// customerOptionLabelFor is shared by the order and work-order pickers.
var _ = customers.Customer{}

// paymentReturnTarget keeps the operator on the page they paid from: the work order
// when the payment was taken there, otherwise the sales order. Only our own two
// paths are honoured, so a crafted form cannot redirect somewhere else.
func paymentReturnTarget(r *http.Request, soID int64) string {
	if back := strings.TrimSpace(r.FormValue("redirect")); strings.HasPrefix(back, "/work-orders/") && !strings.Contains(back, "//") {
		return back
	}
	return "/sales-orders/" + strconv.FormatInt(soID, 10)
}

// fieldRoles are the roles that do installation and repair work, and therefore the
// only ones offered when assigning a work order.
var fieldRoles = []string{"technician", "freelance"}

// fieldTeam keeps the users who hold a field role, preserving the incoming order
// (active first, then by name).
func fieldTeam(users []identity.User) []identity.User {
	out := make([]identity.User, 0, len(users))
	for _, u := range users {
		for _, role := range u.RoleCodes {
			matched := false
			for _, field := range fieldRoles {
				if role == field {
					matched = true
					break
				}
			}
			if matched {
				out = append(out, u)
				break
			}
		}
	}
	return out
}
