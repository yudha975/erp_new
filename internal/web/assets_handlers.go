package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/inventory"
	"axerp/internal/platform/authn"
	"axerp/internal/platform/pagination"
	"axerp/web/views"
)

// AssetsList is the asset registry (GET /assets).
func (a *App) AssetsList(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	filter := inventory.AssetFilter{
		Search:    strings.TrimSpace(r.URL.Query().Get("q")),
		Category:  parseInt64(r.URL.Query().Get("category")),
		Condition: r.URL.Query().Get("condition"),
		Placement: r.URL.Query().Get("placement"),
	}

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Inventory.CountAssets(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("assets: count", "err", err)
	}
	pager := pagination.New(page, perPage, total)
	filter.Limit, filter.Offset = pager.Limit(), pager.Offset()

	assets, err := a.Inventory.ListAssets(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("assets: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar aset.")
		return
	}
	stats, err := a.Inventory.AssetStats(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("assets: stats", "err", err)
	}
	categories, _ := a.Inventory.ListAssetCategories(r.Context(), principal.TenantID)

	a.render(w, r, http.StatusOK, views.AssetsPage(a.page(r, "Aset", "/assets"), views.AssetsPageData{
		Assets:     assets,
		Categories: categories,
		Filter:     filter,
		Stats:      stats,
		Pager:      pager,
		Query:      r.URL.Query(),
		CanManage:  principal.Permissions.Has("ast.asset.manage"),
	}))
}

// AssetNew is the create form (GET /assets/new).
func (a *App) AssetNew(w http.ResponseWriter, r *http.Request) {
	a.renderAssetForm(w, r, nil, nil)
}

// AssetCreate stores an asset (POST /assets).
func (a *App) AssetCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	input, msg := a.assetInput(r, principal)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, "/assets/new", http.StatusSeeOther)
		return
	}

	id, err := a.Inventory.CreateAsset(r.Context(), principal.TenantID, a.inventoryActor(r), input)
	if err != nil {
		a.flash(r, "danger", assetSaveMessage(err))
		http.Redirect(w, r, "/assets/new", http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Aset "+input.Name+" disimpan.")
	http.Redirect(w, r, "/assets/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// AssetDetail shows an asset with assignment history (GET /assets/{id}).
func (a *App) AssetDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Aset tidak ditemukan.")
		return
	}

	asset, err := a.Inventory.GetAsset(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, inventory.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Aset tidak ditemukan.")
		return
	}
	history, err := a.Inventory.AssetHistory(r.Context(), principal.TenantID, id)
	if err != nil {
		slog.Error("assets: history", "err", err)
	}
	a.renderAssetForm(w, r, &asset, history)
}

// AssetUpdate saves asset changes (POST /assets/{id}).
func (a *App) AssetUpdate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := parseFormOrMultipart(r, maxAttachmentBytes); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/assets/" + strconv.FormatInt(id, 10)
	input, msg := a.assetInput(r, principal)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.Inventory.UpdateAsset(r.Context(), principal.TenantID, id, a.inventoryActor(r), input); err != nil {
		a.flash(r, "danger", assetSaveMessage(err))
	} else {
		a.flash(r, "success", "Aset diperbarui.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// AssetArchive hides an asset (POST /assets/{id}/archive).
func (a *App) AssetArchive(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	if err := a.Inventory.ArchiveAsset(r.Context(), principal.TenantID, id, a.inventoryActor(r)); err != nil {
		slog.Error("assets: archive", "err", err)
		a.flash(r, "danger", "Gagal mengarsipkan aset.")
		http.Redirect(w, r, "/assets/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Aset diarsipkan.")
	http.Redirect(w, r, "/assets", http.StatusSeeOther)
}

// AssetAssign places an asset at a customer (POST /assets/{id}/assign).
func (a *App) AssetAssign(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/assets/" + strconv.FormatInt(id, 10)
	var customerID *int64
	if v := parseInt64(r.FormValue("customer_id")); v > 0 {
		customerID = &v
	}
	if customerID == nil {
		a.flash(r, "danger", "Pilih pelanggan tujuan pemasangan.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.Inventory.AssignAsset(r.Context(), principal.TenantID, id, customerID, nil,
		strings.TrimSpace(r.FormValue("note")), a.inventoryActor(r)); err != nil {
		if errors.Is(err, inventory.ErrNotFound) {
			a.flash(r, "danger", "Pelanggan tidak ditemukan.")
		} else {
			slog.Error("assets: assign", "err", err)
			a.flash(r, "danger", "Gagal menempatkan aset.")
		}
	} else {
		a.flash(r, "success", "Aset ditempatkan di pelanggan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// AssetReturn brings an asset back to the warehouse (POST /assets/{id}/return).
func (a *App) AssetReturn(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/assets/" + strconv.FormatInt(id, 10)
	condition := normalizeChoice(r.FormValue("condition"), []string{"aktif", "rusak", "hilang"}, "aktif")

	if err := a.Inventory.ReturnAsset(r.Context(), principal.TenantID, id, condition,
		strings.TrimSpace(r.FormValue("note")), a.inventoryActor(r)); err != nil {
		if errors.Is(err, inventory.ErrConflict) {
			a.flash(r, "warning", "Aset ini tidak sedang terpasang di pelanggan.")
		} else {
			slog.Error("assets: return", "err", err)
			a.flash(r, "danger", "Gagal menarik aset.")
		}
	} else {
		a.flash(r, "success", "Aset ditarik kembali ke gudang.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// AssetMaster manages asset categories (GET /assets/master).
func (a *App) AssetMaster(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	categories, err := a.Inventory.ListAssetCategories(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("assets: categories", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat kategori aset.")
		return
	}
	a.render(w, r, http.StatusOK, views.AssetMasterPage(a.page(r, "Kategori Aset", "/assets"), categories))
}

// AssetCategorySave creates or renames an asset category (POST /assets/categories).
func (a *App) AssetCategorySave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama kategori wajib diisi.")
		http.Redirect(w, r, "/assets/master", http.StatusSeeOther)
		return
	}
	if err := a.Inventory.SaveAssetCategory(r.Context(), principal.TenantID, a.inventoryActor(r), parseInt64(r.FormValue("id")), name); err != nil {
		a.flash(r, "danger", "Gagal menyimpan kategori aset.")
	} else {
		a.flash(r, "success", "Kategori aset disimpan.")
	}
	http.Redirect(w, r, "/assets/master", http.StatusSeeOther)
}

// AssetCategoryDelete removes an asset category (POST /assets/categories/{id}/delete).
func (a *App) AssetCategoryDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	switch err := a.Inventory.DeleteAssetCategory(r.Context(), principal.TenantID, id, a.inventoryActor(r)); {
	case err == nil:
		a.flash(r, "success", "Kategori aset dihapus.")
	case errors.Is(err, inventory.ErrInUse):
		a.flash(r, "danger", "Kategori masih dipakai aset.")
	default:
		a.flash(r, "danger", "Gagal menghapus kategori aset.")
	}
	http.Redirect(w, r, "/assets/master", http.StatusSeeOther)
}

// ---------------------------------------------------------------- helpers

// assetInput reads the asset form; the photo upload is optional.
func (a *App) assetInput(r *http.Request, principal authn.Principal) (inventory.AssetInput, string) {
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		return inventory.AssetInput{}, "Nama aset wajib diisi."
	}

	input := inventory.AssetInput{
		Code:         strings.TrimSpace(r.FormValue("code")),
		Name:         name,
		SerialNo:     strings.TrimSpace(r.FormValue("serial_no")),
		Brand:        strings.TrimSpace(r.FormValue("brand")),
		PurchaseDate: strings.TrimSpace(r.FormValue("purchase_date")),
		Cost:         parseInt64(r.FormValue("cost")),
		Condition:    normalizeChoice(r.FormValue("condition"), []string{"aktif", "rusak", "hilang"}, "aktif"),
		Warehouse:    strings.TrimSpace(r.FormValue("warehouse")),
		Notes:        strings.TrimSpace(r.FormValue("notes")),
	}
	if input.PurchaseDate != "" && !validDate(input.PurchaseDate) {
		return inventory.AssetInput{}, "Tanggal pembelian tidak valid."
	}
	if v := parseInt64(r.FormValue("category_id")); v > 0 {
		input.CategoryID = &v
	}
	if id, err := a.saveAttachment(r, principal, "asset_photo"); err == nil {
		input.PhotoID = id
	} else {
		return inventory.AssetInput{}, err.Error()
	}
	return input, ""
}

func (a *App) renderAssetForm(w http.ResponseWriter, r *http.Request, asset *inventory.Asset, history []inventory.AssetAssignment) {
	principal := a.principal(r)

	categories, err := a.Inventory.ListAssetCategories(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("assets: categories", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat kategori aset.")
		return
	}
	// Customers are needed for the assignment picker.
	customerList, err := a.Customers.SearchCustomers(r.Context(), principal.TenantID, "", 25)
	if err != nil {
		slog.Error("assets: customers", "err", err)
	}

	title := "Aset Baru"
	if asset != nil {
		title = asset.Name
	}
	a.render(w, r, http.StatusOK, views.AssetFormPage(
		a.page(r, title, "/assets"), asset, categories, customerList, history,
		principal.Permissions.Has("ast.asset.manage")))
}

func assetSaveMessage(err error) string {
	if errors.Is(err, inventory.ErrConflict) {
		return "Kode aset sudah dipakai."
	}
	slog.Error("assets: save", "err", err)
	return "Gagal menyimpan aset."
}
