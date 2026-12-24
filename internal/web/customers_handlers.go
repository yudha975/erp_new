package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/customers"
	"axerp/internal/platform/authn"
	"axerp/internal/platform/pagination"
	"axerp/web/views"
)

// customerFilterFromQuery reads the directory's filters. The list, its count and the
// CSV export all take their input from here, so an export always matches what the
// operator sees on screen.
func customerFilterFromQuery(r *http.Request) customers.CustomerFilter {
	q := r.URL.Query()
	return customers.CustomerFilter{
		Search:           strings.TrimSpace(q.Get("q")),
		Status:           q.Get("status"),
		PackageID:        parseInt64(q.Get("package")),
		Coverage:         q.Get("coverage"),
		Registration:     q.Get("registration"),
		RegistrationPaid: q.Get("registration_paid"),
	}
}

// CustomersList is the customer directory (GET /customers).
func (a *App) CustomersList(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	filter := customerFilterFromQuery(r)
	page, perPage := pagination.Request(r.URL.Query())

	total, err := a.Customers.CountCustomers(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("customers: count", "err", err)
	}
	pager := pagination.New(page, perPage, total)

	list, err := a.Customers.ListCustomers(r.Context(), principal.TenantID, filter,
		pager.Limit(), pager.Offset())
	if err != nil {
		slog.Error("customers: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar pelanggan.")
		return
	}
	stats, err := a.Customers.Stats(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("customers: stats", "err", err)
	}
	packages, err := a.Customers.ListPackages(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("customers: packages", "err", err)
	}

	data := views.CustomersPageData{
		Customers:    list,
		Packages:     packages,
		Filter:       filter,
		Stats:        stats,
		Pager:        pager,
		Query:        r.URL.Query(),
		CanWrite:     principal.Permissions.Has("crm.customer.write"),
		CanImport:    principal.Permissions.Has("crm.customer.import"),
		CanTechnical: principal.Permissions.Has("crm.customer.technical.view"),
	}
	a.render(w, r, http.StatusOK, views.CustomersPage(a.page(r, "Pelanggan", "/customers"), data))
}

// CustomerNew is the create form (GET /customers/new).
func (a *App) CustomerNew(w http.ResponseWriter, r *http.Request) {
	a.renderCustomerForm(w, r, nil)
}

// CustomerCreate stores a customer with its technical row (POST /customers).
func (a *App) CustomerCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	input, tech, msg := a.customerInput(r, principal)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, "/customers/new", http.StatusSeeOther)
		return
	}

	id, err := a.Customers.CreateCustomer(r.Context(), principal.TenantID, a.customersActor(r), input, tech)
	if err != nil {
		a.flash(r, "danger", customerSaveMessage(err))
		http.Redirect(w, r, "/customers/new", http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Pelanggan "+input.Name+" disimpan.")
	http.Redirect(w, r, "/customers/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// CustomerDetail shows and edits one customer (GET /customers/{id}).
func (a *App) CustomerDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Pelanggan tidak ditemukan.")
		return
	}

	customer, err := a.Customers.GetCustomer(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, customers.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Pelanggan tidak ditemukan.")
		return
	}
	a.renderCustomerForm(w, r, &customer)
}

// CustomerUpdate saves changes (POST /customers/{id}).
func (a *App) CustomerUpdate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/customers/" + strconv.FormatInt(id, 10)
	input, tech, msg := a.customerInput(r, principal)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.Customers.UpdateCustomer(r.Context(), principal.TenantID, id, a.customersActor(r), input, tech); err != nil {
		a.flash(r, "danger", customerSaveMessage(err))
	} else {
		a.flash(r, "success", "Data pelanggan disimpan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// CustomerArchive soft-deletes a customer (POST /customers/{id}/archive).
func (a *App) CustomerArchive(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	if err := a.Customers.ArchiveCustomer(r.Context(), principal.TenantID, id, a.customersActor(r)); err != nil {
		slog.Error("customers: archive", "err", err)
		a.flash(r, "danger", "Gagal mengarsipkan pelanggan.")
		http.Redirect(w, r, "/customers/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Pelanggan diarsipkan.")
	http.Redirect(w, r, "/customers", http.StatusSeeOther)
}

// CustomersSearch is the autocomplete endpoint used by ticketing and sales
// (GET /api/customers/search?q=).
func (a *App) CustomersSearch(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	term := strings.TrimSpace(r.URL.Query().Get("q"))

	list, err := a.Customers.SearchCustomers(r.Context(), principal.TenantID, term, int(parseInt64(r.URL.Query().Get("limit"))))
	if err != nil {
		slog.Error("customers: search", "err", err)
		a.json(w, http.StatusInternalServerError, map[string]any{"ok": false})
		return
	}

	type hit struct {
		ID       int64    `json:"id"`
		Code     string   `json:"code"`
		Name     string   `json:"name"`
		Phone    string   `json:"phone"`
		Address  string   `json:"address"`
		Package  string   `json:"package"`
		Status   string   `json:"status"`
		Coverage string   `json:"coverage"`
		Shareloc string   `json:"shareloc_url"`
		Lat      *float64 `json:"lat"`
		Lng      *float64 `json:"lng"`
	}
	results := make([]hit, 0, len(list))
	for _, c := range list {
		results = append(results, hit{
			ID: c.ID, Code: c.Code, Name: c.Name, Phone: c.Phone, Address: c.Address,
			Package: c.PackageName, Status: c.Status, Coverage: c.Coverage,
			Shareloc: c.SharelocURL, Lat: c.SharelocLat, Lng: c.SharelocLng,
		})
	}
	a.json(w, http.StatusOK, map[string]any{"ok": true, "results": results})
}

// ---------------------------------------------------------------- packages

// CustomerPackages manages the package/price list (GET /customers/packages).
func (a *App) CustomerPackages(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	packages, err := a.Customers.ListPackages(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("customers: packages", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat paket.")
		return
	}
	a.render(w, r, http.StatusOK,
		views.CustomerPackagesPage(a.page(r, "Paket Internet", "/customers"), packages))
}

// PackageSave creates or updates a package (POST /customers/packages).
func (a *App) PackageSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama paket wajib diisi.")
		http.Redirect(w, r, "/customers/packages", http.StatusSeeOther)
		return
	}

	var speed *int
	if value := int(parseInt64(r.FormValue("speed_mbps"))); value > 0 {
		speed = &value
	}

	pkg := customers.Package{
		ID:           parseInt64(r.FormValue("id")),
		Name:         name,
		SpeedMbps:    speed,
		MonthlyPrice: parseInt64(r.FormValue("monthly_price")),
		Notes:        strings.TrimSpace(r.FormValue("notes")),
		Active:       r.FormValue("active") != "",
	}
	if pkg.ID == 0 {
		pkg.Active = true
	}

	switch err := a.Customers.SavePackage(r.Context(), principal.TenantID, a.customersActor(r), pkg); {
	case err == nil:
		a.flash(r, "success", "Paket disimpan.")
	case errors.Is(err, customers.ErrConflict):
		a.flash(r, "danger", "Nama paket sudah dipakai.")
	default:
		slog.Error("customers: save package", "err", err)
		a.flash(r, "danger", "Gagal menyimpan paket.")
	}
	http.Redirect(w, r, "/customers/packages", http.StatusSeeOther)
}

// PackageDelete removes a package (POST /customers/packages/{id}/delete).
func (a *App) PackageDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	switch err := a.Customers.DeletePackage(r.Context(), principal.TenantID, id, a.customersActor(r)); {
	case err == nil:
		a.flash(r, "success", "Paket dihapus.")
	case errors.Is(err, customers.ErrInUse):
		a.flash(r, "danger", "Paket masih dipakai pelanggan. Pindahkan pelanggan dulu.")
	default:
		slog.Error("customers: delete package", "err", err)
		a.flash(r, "danger", "Gagal menghapus paket.")
	}
	http.Redirect(w, r, "/customers/packages", http.StatusSeeOther)
}

// ---------------------------------------------------------------- prospects

// CustomerProspects lists leads (GET /customers/prospects).
func (a *App) CustomerProspects(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	prospects, err := a.Customers.ListProspects(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("customers: prospects", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat prospek.")
		return
	}
	a.render(w, r, http.StatusOK,
		views.CustomerProspectsPage(a.page(r, "Prospek", "/customers"), prospects))
}

// ProspectSave creates or updates a lead (POST /customers/prospects).
func (a *App) ProspectSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama prospek wajib diisi.")
		http.Redirect(w, r, "/customers/prospects", http.StatusSeeOther)
		return
	}

	prospect := customers.Prospect{
		ID:          parseInt64(r.FormValue("id")),
		Name:        name,
		Phone:       strings.TrimSpace(r.FormValue("phone")),
		Address:     strings.TrimSpace(r.FormValue("address")),
		SharelocURL: strings.TrimSpace(r.FormValue("shareloc_url")),
		Reason:      strings.TrimSpace(r.FormValue("reason")),
		FollowUp:    normalizeChoice(r.FormValue("follow_up"), []string{"baru", "dihubungi", "tertarik", "batal"}, "baru"),
		Notes:       strings.TrimSpace(r.FormValue("notes")),
	}

	if err := a.Customers.SaveProspect(r.Context(), principal.TenantID, a.customersActor(r), prospect); err != nil {
		slog.Error("customers: save prospect", "err", err)
		a.flash(r, "danger", "Gagal menyimpan prospek.")
	} else {
		a.flash(r, "success", "Prospek disimpan.")
	}
	http.Redirect(w, r, "/customers/prospects", http.StatusSeeOther)
}

// ProspectDelete removes a lead (POST /customers/prospects/{id}/delete).
func (a *App) ProspectDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	if err := a.Customers.DeleteProspect(r.Context(), principal.TenantID, id, a.customersActor(r)); err != nil {
		slog.Error("customers: delete prospect", "err", err)
		a.flash(r, "danger", "Gagal menghapus prospek.")
	} else {
		a.flash(r, "success", "Prospek dihapus.")
	}
	http.Redirect(w, r, "/customers/prospects", http.StatusSeeOther)
}

// ---------------------------------------------------------------- CSV import

// CustomerImportForm shows the upload form and previous imports (GET /customers/import).
func (a *App) CustomerImportForm(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	// No pager on this page (batch 3 dropped), so the import history is not sliced.
	batches, err := a.Customers.ListImports(r.Context(), principal.TenantID, 0, 0)
	if err != nil {
		slog.Error("customers: imports", "err", err)
	}
	packages, _ := a.Customers.ListPackages(r.Context(), principal.TenantID)
	a.render(w, r, http.StatusOK, views.CustomerImportPage(
		a.page(r, "Impor Pelanggan", "/customers"), views.CustomerImportData{Batches: batches, Packages: packages}))
}

// CustomerImportUpload parses the file into a staged preview (POST /customers/import).
func (a *App) CustomerImportUpload(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		a.flash(r, "danger", "Unggah berkas CSV terlebih dahulu.")
		http.Redirect(w, r, "/customers/import", http.StatusSeeOther)
		return
	}
	if err := r.ParseMultipartForm(maxAttachmentBytes); err != nil {
		a.flash(r, "danger", "Berkas tidak dapat dibaca (maks 8 MB).")
		http.Redirect(w, r, "/customers/import", http.StatusSeeOther)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		a.flash(r, "danger", "Pilih berkas CSV yang akan diimpor.")
		http.Redirect(w, r, "/customers/import", http.StatusSeeOther)
		return
	}
	defer file.Close()

	rows, err := customers.ParseCSV(file)
	if err != nil {
		a.flash(r, "danger", "Gagal membaca CSV: "+err.Error())
		http.Redirect(w, r, "/customers/import", http.StatusSeeOther)
		return
	}

	// Flag codes that clash inside the file or with existing customers.
	codes := make([]string, 0, len(rows))
	for _, row := range rows {
		if code := strings.ToUpper(strings.TrimSpace(row.Code)); code != "" {
			codes = append(codes, code)
		}
	}
	existing, err := a.Customers.ExistingCodes(r.Context(), principal.TenantID, codes)
	if err != nil {
		slog.Error("customers: existing codes", "err", err)
	}
	for i := range rows {
		rows[i].Code = strings.ToUpper(strings.TrimSpace(rows[i].Code))
	}
	rows = customers.MarkDuplicates(rows, existing)

	id, err := a.Customers.CreateImport(r.Context(), principal.TenantID, a.customersActor(r), header.Filename, rows)
	if err != nil {
		slog.Error("customers: stage import", "err", err)
		a.flash(r, "danger", "Gagal menyimpan pratinjau impor.")
		http.Redirect(w, r, "/customers/import", http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Berkas terbaca. Periksa pratinjau sebelum menerapkan.")
	http.Redirect(w, r, "/customers/import/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// CustomerImportPreview shows the staged rows with per-row results (GET /customers/import/{id}).
func (a *App) CustomerImportPreview(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	batch, err := a.Customers.GetImport(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, customers.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Pratinjau impor tidak ditemukan.")
		return
	}
	a.render(w, r, http.StatusOK, views.CustomerImportPreviewPage(
		a.page(r, "Pratinjau Impor", "/customers"), batch))
}

// CustomerImportApply commits the valid rows in one transaction (POST /customers/import/{id}/apply).
func (a *App) CustomerImportApply(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	applied, skipped, err := a.Customers.ApplyImport(r.Context(), principal.TenantID, id, a.customersActor(r))
	switch {
	case err == nil:
		a.flash(r, "success", strconv.Itoa(applied)+" pelanggan ditambahkan, "+strconv.Itoa(skipped)+" baris dilewati.")
		http.Redirect(w, r, "/customers", http.StatusSeeOther)
	case errors.Is(err, customers.ErrConflict):
		a.flash(r, "danger", "Impor dibatalkan: ada kode pelanggan yang sudah dipakai. Tidak ada data yang masuk.")
		http.Redirect(w, r, "/customers/import/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	case errors.Is(err, customers.ErrNotEmpty):
		a.flash(r, "warning", "Berkas ini sudah pernah diproses.")
		http.Redirect(w, r, "/customers/import", http.StatusSeeOther)
	default:
		slog.Error("customers: apply import", "err", err)
		a.flash(r, "danger", "Impor gagal dan dibatalkan seluruhnya. Tidak ada data yang masuk.")
		http.Redirect(w, r, "/customers/import/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}

// CustomerImportCancel discards a staged import (POST /customers/import/{id}/cancel).
func (a *App) CustomerImportCancel(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	if err := a.Customers.CancelImport(r.Context(), principal.TenantID, id, a.customersActor(r)); err != nil {
		slog.Error("customers: cancel import", "err", err)
		a.flash(r, "danger", "Gagal membatalkan impor.")
	} else {
		a.flash(r, "warning", "Pratinjau impor dibatalkan.")
	}
	http.Redirect(w, r, "/customers/import", http.StatusSeeOther)
}

// ---------------------------------------------------------------- helpers

func (a *App) customersActor(r *http.Request) customers.ActorInfo {
	info := a.actor(r)
	return customers.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}

// customerInput reads the form. Technical fields (including coverage) are only
// accepted from actors allowed to see them, so a UI restriction cannot be
// bypassed by posting the fields directly.
func (a *App) customerInput(r *http.Request, principal authn.Principal) (customers.CustomerInput, customers.TechnicalInput, string) {
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		return customers.CustomerInput{}, customers.TechnicalInput{}, "Nama pelanggan wajib diisi."
	}

	status := normalizeChoice(r.FormValue("status"), []string{"aktif", "suspend", "berhenti"}, "aktif")

	input := customers.CustomerInput{
		Code:             strings.TrimSpace(r.FormValue("code")),
		Name:             name,
		Phone:            strings.TrimSpace(r.FormValue("phone")),
		Email:            strings.TrimSpace(r.FormValue("email")),
		Address:          strings.TrimSpace(r.FormValue("address")),
		Village:          strings.TrimSpace(r.FormValue("village")),
		City:             strings.TrimSpace(r.FormValue("city")),
		Status:           status,
		SharelocURL:      strings.TrimSpace(r.FormValue("shareloc_url")),
		SharelocLat:      parseOptionalFloat(r.FormValue("shareloc_lat")),
		SharelocLng:      parseOptionalFloat(r.FormValue("shareloc_lng")),
		InstalledAt:      strings.TrimSpace(r.FormValue("installed_at")),
		Notes:            strings.TrimSpace(r.FormValue("notes")),
		WithRegistration: r.FormValue("with_registration") != "",
	}
	if input.InstalledAt != "" && !validDate(input.InstalledAt) {
		return customers.CustomerInput{}, customers.TechnicalInput{}, "Tanggal pemasangan tidak valid."
	}
	if v := parseInt64(r.FormValue("package_id")); v > 0 {
		input.PackageID = &v
	}

	tech := customers.TechnicalInput{}
	if principal.Permissions.Has("crm.customer.technical.view") {
		tech = customers.TechnicalInput{
			IP:           strings.TrimSpace(r.FormValue("ip_address")),
			PPPoEUser:    strings.TrimSpace(r.FormValue("pppoe_user")),
			PPPoEPass:    strings.TrimSpace(r.FormValue("pppoe_pass")),
			Router:       strings.TrimSpace(r.FormValue("router")),
			ModemSN:      strings.TrimSpace(r.FormValue("modem_sn")),
			ODPPort:      strings.TrimSpace(r.FormValue("odp_port")),
			Coverage:     normalizeChoice(r.FormValue("coverage"), []string{"covered", "prospect"}, "covered"),
			CoverageNote: strings.TrimSpace(r.FormValue("coverage_note")),
		}
		if id, err := a.saveAttachment(r, principal, "house_photo"); err == nil {
			tech.HousePhotoID = id
		} else {
			return customers.CustomerInput{}, customers.TechnicalInput{}, err.Error()
		}
	}

	return input, tech, ""
}

func (a *App) renderCustomerForm(w http.ResponseWriter, r *http.Request, customer *customers.Customer) {
	principal := a.principal(r)

	packages, err := a.Customers.ListPackages(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("customer form: packages", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat paket.")
		return
	}

	title := "Pelanggan Baru"
	if customer != nil {
		title = customer.Name
	}
	a.render(w, r, http.StatusOK, views.CustomerFormPage(
		a.page(r, title, "/customers"), customer, packages,
		principal.Permissions.Has("crm.customer.technical.view"),
		principal.Permissions.Has("crm.customer.write")))
}

func customerSaveMessage(err error) string {
	if errors.Is(err, customers.ErrConflict) {
		return "Kode pelanggan sudah dipakai."
	}
	slog.Error("customers: save", "err", err)
	return "Gagal menyimpan data pelanggan."
}

// CustomersExport streams the customer directory as CSV (GET /customers/export.csv),
// honouring the same filters as the list so the file matches the screen. The rows are
// read before the response starts: a failed query must not look like an empty export.
func (a *App) CustomersExport(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	list, err := a.Customers.ListAllCustomers(r.Context(), principal.TenantID, customerFilterFromQuery(r))
	if err != nil {
		slog.Error("customers: export", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan",
			"Gagal membuat berkas pelanggan.")
		return
	}

	rows := make([][]string, 0, len(list))
	for _, c := range list {
		registration := "tidak"
		if c.WithRegistration {
			registration = "ya"
		}
		paid := "-"
		if c.RegistrationPaidAmount > 0 {
			paid = rupiahID(c.RegistrationPaidAmount)
			if c.RegistrationUnpaidOrders > 0 {
				paid += fmt.Sprintf(" (kurang %d order)", c.RegistrationUnpaidOrders)
			}
		}
		installed := ""
		if c.InstalledAt != nil {
			installed = c.InstalledAt.In(jakartaLocation()).Format("2006-01-02")
		}
		rows = append(rows, []string{
			c.Code, c.Name, c.Phone, c.Email, c.Address, c.Village, c.City, c.PackageName,
			c.Status, registration, paid, c.Coverage, installed,
			c.IP, c.PPPoEUser, c.Router, c.ModemSN, c.ODPPort,
		})
	}

	writeCSV(w, "pelanggan-"+time.Now().Format("20060102")+".csv",
		[]string{"Kode", "Nama", "Telepon", "Email", "Alamat", "Desa", "Kota", "Paket",
			"Status", "Registrasi", "Registrasi Dibayar", "Coverage", "Pemasangan",
			"IP", "PPPoE", "Router", "Modem SN", "ODP Port"},
		rows)
}
