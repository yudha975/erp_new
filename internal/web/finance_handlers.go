package web

import (
	"axerp/internal/platform/period"
	"encoding/csv"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/finance"
	"axerp/internal/modules/notify"
	"axerp/internal/platform/pagination"
	"axerp/web/views"
)

// ---------------------------------------------------------------- cash book

// FinanceCash is the operational cash book (GET /finance).
func (a *App) FinanceCash(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	query := r.URL.Query()

	filter := finance.TrxFilter{
		Direction:   normalizeChoice(query.Get("direction"), []string{"in", "out"}, ""),
		CategoryID:  parseInt64(query.Get("category_id")),
		RefType:     normalizeChoice(query.Get("ref_type"), []string{"manual", "so_payment", "bill", "payroll", "owner_injection", "other"}, ""),
		Search:      strings.TrimSpace(query.Get("q")),
		IncludeVoid: query.Get("voided") == "1",
	}
	// The range comes from the period switcher (company cycle 25–24 by default, or the
	// calendar month); typing explicit dates overrides it.
	rng := periodRange(query, period.Mode(period.Parse(query.Get("period"))))
	from, to := rng.From(), rng.To()
	filter.From, filter.To = &from, &to

	page, perPage := pagination.Request(query)
	total, err := a.Finance.CountCash(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("finance: count cash", "err", err)
	}
	pager := pagination.New(page, perPage, total)
	filter.Limit, filter.Offset = pager.Limit(), pager.Offset()

	entries, err := a.Finance.ListCash(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("finance: list cash", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat kas operasional.")
		return
	}
	balance, err := a.Finance.Balance(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("finance: balance", "err", err)
	}
	window, err := a.Finance.TotalsBetween(r.Context(), principal.TenantID, &from, &to)
	if err != nil {
		slog.Error("finance: window totals", "err", err)
	}
	series, err := a.Finance.Series(r.Context(), principal.TenantID, 6)
	if err != nil {
		slog.Error("finance: series", "err", err)
	}
	byCategory, err := a.Finance.Categories(r.Context(), principal.TenantID, "out", &from, &to)
	if err != nil {
		slog.Error("finance: categories", "err", err)
	}
	categories, err := a.Finance.ListCategories(r.Context(), principal.TenantID, "operational", "")
	if err != nil {
		slog.Error("finance: categories list", "err", err)
	}
	bills, err := a.Finance.Overview(r.Context(), principal.TenantID, time.Now().In(jakartaLocation()))
	if err != nil {
		slog.Error("finance: bills for cash page", "err", err)
	}

	a.render(w, r, http.StatusOK, views.FinanceCashPage(a.page(r, "Kas Operasional", "/finance"), views.FinanceCashData{
		Entries:    entries,
		Filter:     filter,
		From:       from.Format("2006-01-02"),
		To:         to.Format("2006-01-02"),
		Period:     rng,
		Balance:    balance,
		Pager:      pager,
		Query:      query,
		Window:     window,
		Series:     series,
		ByCategory: byCategory,
		Categories: categories,
		Bills:      bills,
		Charts:     views.CashCharts(series, byCategory),
		CanWrite:   principal.Permissions.Has("fin.cash.write"),
		CanVoid:    principal.Permissions.Has("fin.cash.write"),
		Today:      todayJakarta(),
	}))
}

// FinanceCashCreate records a manual entry (POST /finance).
func (a *App) FinanceCashCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	amount := parseInt64(r.FormValue("amount"))
	if amount <= 0 {
		a.flash(r, "danger", "Nominal harus lebih dari nol.")
		http.Redirect(w, r, "/finance", http.StatusSeeOther)
		return
	}

	proofID, err := a.saveAttachment(r, principal, "cash_proof")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, "/finance", http.StatusSeeOther)
		return
	}

	input := finance.TrxInput{
		TrxDate:     parseDateOr(r.FormValue("trx_date"), time.Now()),
		Direction:   normalizeChoice(r.FormValue("direction"), []string{"in", "out"}, "out"),
		Amount:      amount,
		Description: strings.TrimSpace(r.FormValue("description")),
		RefType:     "manual",
		ProofID:     proofID,
	}
	if v := parseInt64(r.FormValue("category_id")); v > 0 {
		input.CategoryID = &v
	}

	if _, err := a.Finance.RecordCash(r.Context(), principal.TenantID, a.financeActor(r), input); err != nil {
		slog.Error("finance: record cash", "err", err)
		a.flash(r, "danger", "Gagal mencatat transaksi kas.")
	} else {
		a.flash(r, "success", "Transaksi kas dicatat.")
	}
	http.Redirect(w, r, "/finance", http.StatusSeeOther)
}

// FinanceCashVoid cancels an entry instead of deleting it (POST /finance/{id}/void).
func (a *App) FinanceCashVoid(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	switch err := a.Finance.VoidCash(r.Context(), principal.TenantID, id, a.financeActor(r),
		strings.TrimSpace(r.FormValue("reason"))); {
	case err == nil:
		a.flash(r, "success", "Transaksi dibatalkan. Baris aslinya tetap terlihat di riwayat.")
	case errors.Is(err, finance.ErrVoided):
		a.flash(r, "warning", "Transaksi ini sudah dibatalkan sebelumnya.")
	default:
		slog.Error("finance: void cash", "err", err)
		a.flash(r, "danger", err.Error())
	}
	http.Redirect(w, r, "/finance", http.StatusSeeOther)
}

// FinanceCashExport streams the filtered ledger as CSV (GET /finance/export.csv).
func (a *App) FinanceCashExport(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	query := r.URL.Query()
	rng := periodRange(query, period.Mode(period.Parse(query.Get("period"))))
	from, to := rng.From(), rng.To()

	entries, err := a.Finance.ListCash(r.Context(), principal.TenantID, finance.TrxFilter{
		From: &from, To: &to,
		Direction:   normalizeChoice(query.Get("direction"), []string{"in", "out"}, ""),
		CategoryID:  parseInt64(query.Get("category_id")),
		Search:      strings.TrimSpace(query.Get("q")),
		IncludeVoid: query.Get("voided") == "1",
		Limit:       500,
	})
	if err != nil {
		slog.Error("finance: export", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal membuat berkas ekspor.")
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="kas-operasional.csv"`)

	writer := csv.NewWriter(w)
	defer writer.Flush()
	_ = writer.Write([]string{"Tanggal", "Arah", "Kategori", "Keterangan", "Sumber", "Masuk", "Keluar", "Dibatalkan"})

	for _, e := range entries {
		in, out := "", ""
		if e.Direction == "in" {
			in = strconv.FormatInt(e.Amount, 10)
		} else {
			out = strconv.FormatInt(e.Amount, 10)
		}
		voided := ""
		if e.VoidedAt != nil {
			voided = "ya"
		}
		_ = writer.Write([]string{
			e.TrxDate.Format("2006-01-02"), finance.DirectionLabel(e.Direction), e.CategoryName,
			e.Description, finance.RefLabel(e.RefType), in, out, voided,
		})
	}
}

// FinanceCategorySave adds or updates a category (POST /finance/categories).
func (a *App) FinanceCategorySave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	back := normalizeChoice(r.FormValue("back"), []string{"/finance/bills", "/finance/owner"}, "/finance")
	category := finance.Category{
		ID:        parseInt64(r.FormValue("id")),
		Scope:     normalizeChoice(r.FormValue("scope"), []string{"operational", "owner"}, "operational"),
		Direction: normalizeChoice(r.FormValue("direction"), []string{"in", "out"}, "out"),
		Name:      strings.TrimSpace(r.FormValue("name")),
		SortOrder: int(parseInt64(r.FormValue("sort_order"))),
		Active:    r.FormValue("active") != "",
	}
	if category.ID == 0 {
		category.Active = true
	}

	switch err := a.Finance.SaveCategory(r.Context(), principal.TenantID, a.financeActor(r), category); {
	case err == nil:
		a.flash(r, "success", "Kategori disimpan.")
	case errors.Is(err, finance.ErrConflict):
		a.flash(r, "danger", "Nama kategori itu sudah ada di kelompok yang sama.")
	default:
		slog.Error("finance: save category", "err", err)
		a.flash(r, "danger", "Gagal menyimpan kategori.")
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// FinanceCategoryDelete removes an unused category (POST /finance/categories/{id}/delete).
func (a *App) FinanceCategoryDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	back := normalizeChoice(r.URL.Query().Get("back"), []string{"/finance/bills", "/finance/owner"}, "/finance")

	switch err := a.Finance.DeleteCategory(r.Context(), principal.TenantID, id, a.financeActor(r)); {
	case err == nil:
		a.flash(r, "success", "Kategori dihapus.")
	case errors.Is(err, finance.ErrInUse):
		a.flash(r, "warning", err.Error()+". Nonaktifkan saja agar tetap tersimpan di riwayat.")
	default:
		slog.Error("finance: delete category", "err", err)
		a.flash(r, "danger", "Gagal menghapus kategori.")
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// ---------------------------------------------------------------- bills

// FinanceBills lists recurring bills with the state of the current cycle
// (GET /finance/bills).
func (a *App) FinanceBills(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	bills, err := a.Finance.Overview(r.Context(), principal.TenantID, time.Now().In(jakartaLocation()))
	if err != nil {
		slog.Error("finance: bills", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat tagihan rutin.")
		return
	}
	page, perPage := pagination.Request(r.URL.Query())
	paymentTotal, err := a.Finance.CountBillPayments(r.Context(), principal.TenantID, 0)
	if err != nil {
		slog.Error("finance: count bill payments", "err", err)
	}
	paymentsPager := pagination.New(page, perPage, paymentTotal)

	payments, err := a.Finance.ListBillPayments(r.Context(), principal.TenantID, 0,
		paymentsPager.Limit(), paymentsPager.Offset())
	if err != nil {
		slog.Error("finance: bill payments", "err", err)
	}
	categories, err := a.Finance.ListCategories(r.Context(), principal.TenantID, "operational", "out")
	if err != nil {
		slog.Error("finance: bill categories", "err", err)
	}

	a.render(w, r, http.StatusOK, views.FinanceBillsPage(a.page(r, "Tagihan Rutin", "/finance/bills"), views.FinanceBillsData{
		Bills:      bills,
		Payments:   payments,
		Pager:      paymentsPager,
		Query:      r.URL.Query(),
		Categories: categories,
		Stats:      views.BillStats(bills),
		CanManage:  principal.Permissions.Has("fin.bill.manage"),
		Today:      todayJakarta(),
	}))
}

// FinanceBillSave stores a bill (POST /finance/bills).
func (a *App) FinanceBillSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	input := finance.BillInput{
		ID:         parseInt64(r.FormValue("id")),
		Name:       strings.TrimSpace(r.FormValue("name")),
		Vendor:     strings.TrimSpace(r.FormValue("vendor")),
		Amount:     parseInt64(r.FormValue("amount")),
		DueDay:     int(parseInt64(r.FormValue("due_day"))),
		Recurrence: normalizeChoice(r.FormValue("recurrence"), []string{"monthly", "quarterly", "yearly"}, "monthly"),
		StartMonth: int(parseInt64(r.FormValue("start_month"))),
		RemindDays: int(parseInt64(r.FormValue("remind_days"))),
		Active:     r.FormValue("active") != "",
		Notes:      strings.TrimSpace(r.FormValue("notes")),
	}
	if input.ID == 0 {
		input.Active = true
	}
	if v := parseInt64(r.FormValue("category_id")); v > 0 {
		input.CategoryID = &v
	}

	switch _, err := a.Finance.SaveBill(r.Context(), principal.TenantID, a.financeActor(r), input); {
	case err == nil:
		a.flash(r, "success", "Tagihan disimpan.")
	case errors.Is(err, finance.ErrConflict):
		a.flash(r, "danger", "Nama tagihan itu sudah dipakai.")
	default:
		slog.Error("finance: save bill", "err", err)
		a.flash(r, "danger", err.Error())
	}
	http.Redirect(w, r, "/finance/bills", http.StatusSeeOther)
}

// FinanceBillDelete removes a bill that has no payments yet (POST /finance/bills/{id}/delete).
func (a *App) FinanceBillDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	switch err := a.Finance.DeleteBill(r.Context(), principal.TenantID, id, a.financeActor(r)); {
	case err == nil:
		a.flash(r, "success", "Tagihan dihapus.")
	case errors.Is(err, finance.ErrInUse):
		a.flash(r, "warning", err.Error()+". Nonaktifkan saja bila tagihan ini sudah tidak dipakai.")
	default:
		slog.Error("finance: delete bill", "err", err)
		a.flash(r, "danger", "Gagal menghapus tagihan.")
	}
	http.Redirect(w, r, "/finance/bills", http.StatusSeeOther)
}

// FinanceBillPay settles one period and books the cash-out (POST /finance/bills/{id}/pay).
func (a *App) FinanceBillPay(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	amount := parseInt64(r.FormValue("amount"))
	if amount <= 0 {
		a.flash(r, "danger", "Nominal pembayaran harus lebih dari nol.")
		http.Redirect(w, r, "/finance/bills", http.StatusSeeOther)
		return
	}

	proofID, err := a.saveAttachment(r, principal, "bill_proof")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, "/finance/bills", http.StatusSeeOther)
		return
	}

	switch _, err := a.Finance.RecordBillPayment(r.Context(), principal.TenantID, a.financeActor(r), finance.BillPaymentInput{
		BillID:  id,
		Period:  parseMonthOr(r.FormValue("period"), time.Now()),
		Amount:  amount,
		PaidAt:  parseDateOr(r.FormValue("paid_at"), time.Now()),
		Method:  normalizeChoice(r.FormValue("method"), []string{"transfer", "cash", "other"}, "transfer"),
		ProofID: proofID,
		Note:    strings.TrimSpace(r.FormValue("note")),
	}); {
	case err == nil:
		a.flash(r, "success", "Pembayaran tagihan dicatat dan langsung masuk kas operasional.")
	case errors.Is(err, finance.ErrConflict):
		a.flash(r, "warning", "Periode itu sudah dibayar. Batalkan transaksinya dulu bila salah.")
	default:
		slog.Error("finance: pay bill", "err", err)
		a.flash(r, "danger", "Gagal mencatat pembayaran tagihan.")
	}
	http.Redirect(w, r, "/finance/bills", http.StatusSeeOther)
}

// FinanceBillRemind sends the reminder for the current cycle right now instead of
// waiting for the daily worker (POST /finance/bills/{id}/remind).
func (a *App) FinanceBillRemind(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	statuses, err := a.Finance.Overview(r.Context(), principal.TenantID, time.Now().In(jakartaLocation()))
	if err != nil {
		slog.Error("finance: remind lookup", "err", err)
		a.flash(r, "danger", "Gagal memuat tagihan.")
		http.Redirect(w, r, "/finance/bills", http.StatusSeeOther)
		return
	}

	var target *finance.BillStatus
	for i := range statuses {
		if statuses[i].ID == id {
			target = &statuses[i]
			break
		}
	}
	if target == nil {
		a.flash(r, "danger", "Tagihan tidak ditemukan.")
		http.Redirect(w, r, "/finance/bills", http.StatusSeeOther)
		return
	}
	if target.Paid {
		a.flash(r, "warning", "Tagihan periode ini sudah lunas.")
		http.Redirect(w, r, "/finance/bills", http.StatusSeeOther)
		return
	}

	kind := "upcoming"
	if target.DaysUntil <= 0 {
		kind = "due"
	}
	templateKey := "bill_upcoming"
	if kind == "due" {
		templateKey = "bill_due"
	}

	vars := map[string]string{
		"bill":      target.Name,
		"vendor":    target.Vendor,
		"amount":    "Rp " + strconv.FormatInt(target.Amount, 10),
		"due_date":  target.DueDate.In(jakartaLocation()).Format("02 Jan 2006"),
		"days_left": strconv.Itoa(target.DaysUntil),
	}
	queued, err := a.Notify.Enqueue(r.Context(), principal.TenantID, templateKey, vars, actorIDOf(principal.UserID))
	if err != nil && !errors.Is(err, notify.ErrNoTemplate) {
		slog.Error("finance: remind enqueue", "err", err)
	}
	if queued == 0 {
		a.flash(r, "warning", "Pengingat tidak terkirim. Pastikan gateway WhatsApp aktif dan nomor/grup tujuan sudah diisi di Pengaturan WhatsApp.")
	} else {
		if err := a.Finance.MarkReminder(r.Context(), principal.TenantID, target.ID, target.PeriodStart, kind); err != nil {
			slog.Error("finance: mark reminder", "err", err)
		}
		a.flash(r, "success", "Pengingat tagihan dikirim ke WhatsApp.")
	}
	http.Redirect(w, r, "/finance/bills", http.StatusSeeOther)
}

// ---------------------------------------------------------------- owner book

// FinanceOwner is the owner's private book (GET /finance/owner).
func (a *App) FinanceOwner(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	query := r.URL.Query()

	filter := finance.OwnerFilter{
		Type:        normalizeChoice(query.Get("type"), []string{"personal_income", "personal_expense", "injection"}, ""),
		Search:      strings.TrimSpace(query.Get("q")),
		IncludeVoid: query.Get("voided") == "1",
	}
	rng := periodRange(query, period.Mode(period.Parse(query.Get("period"))))
	from, to := rng.From(), rng.To()
	filter.From, filter.To = &from, &to

	page, perPage := pagination.Request(query)
	total, err := a.Finance.CountOwner(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("finance: count owner", "err", err)
	}
	pager := pagination.New(page, perPage, total)
	filter.Limit, filter.Offset = pager.Limit(), pager.Offset()

	entries, err := a.Finance.ListOwner(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("finance: owner list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat keuangan owner.")
		return
	}
	totals, err := a.Finance.OwnerTotalsAll(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("finance: owner totals", "err", err)
	}
	series, err := a.Finance.OwnerSeries(r.Context(), principal.TenantID, 6)
	if err != nil {
		slog.Error("finance: owner series", "err", err)
	}
	byCategory, err := a.Finance.OwnerCategories(r.Context(), principal.TenantID, &from, &to)
	if err != nil {
		slog.Error("finance: owner categories", "err", err)
	}
	categories, err := a.Finance.ListCategories(r.Context(), principal.TenantID, "owner", "")
	if err != nil {
		slog.Error("finance: owner categories list", "err", err)
	}

	a.render(w, r, http.StatusOK, views.FinanceOwnerPage(a.page(r, "Keuangan Owner", "/finance/owner"), views.FinanceOwnerData{
		Entries:    entries,
		Filter:     filter,
		From:       from.Format("2006-01-02"),
		To:         to.Format("2006-01-02"),
		Period:     rng,
		Totals:     totals,
		Pager:      pager,
		Query:      query,
		Series:     series,
		ByCategory: byCategory,
		Categories: categories,
		Charts:     views.OwnerCharts(series, byCategory),
		CanWrite:   principal.Permissions.Has("fin.owner.write"),
		Today:      todayJakarta(),
	}))
}

// FinanceOwnerCreate records a personal income or expense (POST /finance/owner).
func (a *App) FinanceOwnerCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	amount := parseInt64(r.FormValue("amount"))
	if amount <= 0 {
		a.flash(r, "danger", "Nominal harus lebih dari nol.")
		http.Redirect(w, r, "/finance/owner", http.StatusSeeOther)
		return
	}

	proofID, err := a.saveAttachment(r, principal, "owner_proof")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, "/finance/owner", http.StatusSeeOther)
		return
	}

	input := finance.OwnerInput{
		TrxDate:     parseDateOr(r.FormValue("trx_date"), time.Now()),
		Type:        normalizeChoice(r.FormValue("type"), []string{"personal_income", "personal_expense"}, "personal_expense"),
		Amount:      amount,
		Description: strings.TrimSpace(r.FormValue("description")),
		ProofID:     proofID,
	}
	if v := parseInt64(r.FormValue("category_id")); v > 0 {
		input.CategoryID = &v
	}

	if _, err := a.Finance.RecordOwner(r.Context(), principal.TenantID, a.financeActor(r), input); err != nil {
		slog.Error("finance: record owner", "err", err)
		a.flash(r, "danger", "Gagal mencatat transaksi owner.")
	} else {
		a.flash(r, "success", "Transaksi owner dicatat.")
	}
	http.Redirect(w, r, "/finance/owner", http.StatusSeeOther)
}

// FinanceOwnerInject moves owner money into the company (POST /finance/owner/inject).
func (a *App) FinanceOwnerInject(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	amount := parseInt64(r.FormValue("amount"))
	if amount <= 0 {
		a.flash(r, "danger", "Nominal injeksi harus lebih dari nol.")
		http.Redirect(w, r, "/finance/owner", http.StatusSeeOther)
		return
	}

	proofID, err := a.saveAttachment(r, principal, "owner_injection_proof")
	if err != nil {
		a.flash(r, "danger", err.Error())
		http.Redirect(w, r, "/finance/owner", http.StatusSeeOther)
		return
	}

	input := finance.OwnerInput{
		TrxDate:     parseDateOr(r.FormValue("trx_date"), time.Now()),
		Amount:      amount,
		Description: strings.TrimSpace(r.FormValue("description")),
		ProofID:     proofID,
	}
	if v := parseInt64(r.FormValue("category_id")); v > 0 {
		input.CategoryID = &v
	}

	if _, err := a.Finance.Inject(r.Context(), principal.TenantID, a.financeActor(r), input); err != nil {
		slog.Error("finance: inject", "err", err)
		a.flash(r, "danger", "Gagal mencatat injeksi.")
	} else {
		a.flash(r, "success", "Injeksi dicatat: saldo owner berkurang dan kas operasional bertambah pada transaksi yang sama.")
	}
	http.Redirect(w, r, "/finance/owner", http.StatusSeeOther)
}

// FinanceOwnerVoid cancels an owner entry (POST /finance/owner/{id}/void). For an
// injection the linked company cash-in is voided with it.
func (a *App) FinanceOwnerVoid(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	switch err := a.Finance.VoidOwner(r.Context(), principal.TenantID, id, a.financeActor(r),
		strings.TrimSpace(r.FormValue("reason"))); {
	case err == nil:
		a.flash(r, "success", "Transaksi owner dibatalkan bersama sisi kasnya.")
	case errors.Is(err, finance.ErrVoided):
		a.flash(r, "warning", "Transaksi ini sudah dibatalkan sebelumnya.")
	default:
		slog.Error("finance: void owner", "err", err)
		a.flash(r, "danger", err.Error())
	}
	http.Redirect(w, r, "/finance/owner", http.StatusSeeOther)
}

// ---------------------------------------------------------------- helpers

func (a *App) financeActor(r *http.Request) finance.ActorInfo {
	info := a.actor(r)
	return finance.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}

// periodRange resolves the page's range: an explicit from/to pair wins (the manual
// date inputs), otherwise the period switcher decides.
func periodRange(query url.Values, mode period.Mode) period.Range {
	loc := jakartaLocation()
	now := time.Now().In(loc)
	rng := period.For(mode, period.ParseKey(query.Get("ref"), loc, now))

	fromRaw, toRaw := strings.TrimSpace(query.Get("from")), strings.TrimSpace(query.Get("to"))
	if fromRaw == "" && toRaw == "" {
		return rng
	}
	custom := period.Range{Mode: rng.Mode, Anchor: rng.Anchor}
	if parsed, err := time.ParseInLocation("2006-01-02", fromRaw, loc); err == nil {
		custom.Anchor = time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, loc)
	}
	return custom
}

// monthWindow returns the filter window, defaulting to the current month.
func monthWindow(fromRaw, toRaw string) (*time.Time, *time.Time) {
	var from, to *time.Time
	if v := strings.TrimSpace(fromRaw); v != "" {
		if t, err := time.ParseInLocation("2006-01-02", v, jakartaLocation()); err == nil {
			from = &t
		}
	}
	if v := strings.TrimSpace(toRaw); v != "" {
		if t, err := time.ParseInLocation("2006-01-02", v, jakartaLocation()); err == nil {
			to = &t
		}
	}
	if from == nil && to == nil {
		now := time.Now().In(jakartaLocation())
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, jakartaLocation())
		end := start.AddDate(0, 1, -1)
		return &start, &end
	}
	return from, to
}

func parseDateOr(raw string, fallback time.Time) time.Time {
	if v := strings.TrimSpace(raw); v != "" {
		if t, err := time.ParseInLocation("2006-01-02", v, jakartaLocation()); err == nil {
			return t
		}
	}
	return fallback.In(jakartaLocation())
}

func parseMonthOr(raw string, fallback time.Time) time.Time {
	if v := strings.TrimSpace(raw); v != "" {
		if t, err := time.ParseInLocation("2006-01", v, jakartaLocation()); err == nil {
			return t
		}
	}
	return fallback.In(jakartaLocation())
}

func dateOrEmpty(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(jakartaLocation()).Format("2006-01-02")
}

func todayJakarta() string {
	return time.Now().In(jakartaLocation()).Format("2006-01-02")
}

func actorIDOf(userID int64) *int64 { return &userID }
