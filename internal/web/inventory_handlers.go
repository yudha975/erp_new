package web

import (
	"axerp/internal/modules/finance"
	"encoding/csv"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"axerp/internal/modules/inventory"
	"axerp/internal/platform/pagination"
	"axerp/web/views"
)

// InventoryList is the item list (GET /inventory).
func (a *App) InventoryList(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	filter := inventory.ItemFilter{
		Search:     strings.TrimSpace(r.URL.Query().Get("q")),
		Category:   parseInt64(r.URL.Query().Get("category")),
		LowOnly:    r.URL.Query().Get("low") == "1",
		ActiveOnly: r.URL.Query().Get("inactive") != "1",
	}

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Inventory.CountItems(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("inventory: count items", "err", err)
	}
	pager := pagination.New(page, perPage, total)
	filter.Limit, filter.Offset = pager.Limit(), pager.Offset()

	items, err := a.Inventory.ListItems(r.Context(), principal.TenantID, filter)
	if err != nil {
		slog.Error("inventory: list", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat daftar barang.")
		return
	}
	stats, err := a.Inventory.Stats(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("inventory: stats", "err", err)
	}
	categories, _ := a.Inventory.ListCategories(r.Context(), principal.TenantID)

	a.render(w, r, http.StatusOK, views.InventoryPage(a.page(r, "Inventaris", "/inventory"), views.InventoryPageData{
		Items:      items,
		Categories: categories,
		Filter:     filter,
		Stats:      stats,
		Pager:      pager,
		Query:      r.URL.Query(),
		CanWrite:   principal.Permissions.Has("inv.item.write"),
		CanStock:   principal.Permissions.Has("inv.stock.write"),
		CanOpname:  principal.Permissions.Has("inv.opname.manage"),
	}))
}

// ItemNew is the create form (GET /inventory/new).
func (a *App) ItemNew(w http.ResponseWriter, r *http.Request) {
	a.renderItemForm(w, r, nil)
}

// ItemCreate stores an item with its opening balance (POST /inventory).
func (a *App) ItemCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	input, msg := itemInputFromForm(r)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, "/inventory/new", http.StatusSeeOther)
		return
	}

	id, err := a.Inventory.CreateItem(r.Context(), principal.TenantID, a.inventoryActor(r), input)
	if err != nil {
		a.flash(r, "danger", inventorySaveMessage(err))
		http.Redirect(w, r, "/inventory/new", http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Barang "+input.Name+" disimpan.")
	http.Redirect(w, r, "/inventory/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// ItemDetail shows one item with its ledger and quick stock in/out (GET /inventory/{id}).
func (a *App) ItemDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if id == 0 {
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Barang tidak ditemukan.")
		return
	}

	item, err := a.Inventory.GetItem(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, inventory.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Barang tidak ditemukan.")
		return
	}
	movements, err := a.Inventory.ListMovements(r.Context(), principal.TenantID, id, 25, 0)
	if err != nil {
		slog.Error("inventory: movements", "err", err)
	}

	a.renderItemFormWith(w, r, &item, movements)
}

// ItemUpdate saves item changes (POST /inventory/{id}).
func (a *App) ItemUpdate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	target := "/inventory/" + strconv.FormatInt(id, 10)
	input, msg := itemInputFromForm(r)
	if msg != "" {
		a.flash(r, "danger", msg)
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := a.Inventory.UpdateItem(r.Context(), principal.TenantID, id, a.inventoryActor(r), input); err != nil {
		a.flash(r, "danger", inventorySaveMessage(err))
	} else {
		a.flash(r, "success", "Barang diperbarui.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// ItemArchive hides an item (POST /inventory/{id}/archive).
func (a *App) ItemArchive(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	if err := a.Inventory.ArchiveItem(r.Context(), principal.TenantID, id, a.inventoryActor(r)); err != nil {
		slog.Error("inventory: archive", "err", err)
		a.flash(r, "danger", "Gagal mengarsipkan barang.")
		http.Redirect(w, r, "/inventory/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Barang diarsipkan.")
	http.Redirect(w, r, "/inventory", http.StatusSeeOther)
}

// ItemCard is the stock card with running balance (GET /inventory/{id}/card).
func (a *App) ItemCard(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	item, movements, err := a.Inventory.StockCard(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, inventory.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Barang tidak ditemukan.")
		return
	}
	a.render(w, r, http.StatusOK, views.StockCardPage(a.page(r, "Kartu Stok", "/inventory"), item, movements))
}

// StockPost records a stock in/out (POST /inventory/stock).
func (a *App) StockPost(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	itemID := parseInt64(r.FormValue("item_id"))
	target := "/inventory"
	if itemID > 0 {
		target = "/inventory/" + strconv.FormatInt(itemID, 10)
	}

	qty := parseFloatValue(r.FormValue("qty"))
	if itemID == 0 || qty <= 0 {
		a.flash(r, "danger", "Pilih barang dan isi jumlah lebih dari nol.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	var unitCost *int64
	if cost := parseInt64(r.FormValue("unit_cost")); cost > 0 {
		unitCost = &cost
	}

	item, err := a.Inventory.PostMovement(r.Context(), principal.TenantID, a.inventoryActor(r), inventory.MovementInput{
		ItemID:    itemID,
		Direction: normalizeChoice(r.FormValue("direction"), []string{"in", "out"}, "in"),
		Qty:       qty,
		UnitCost:  unitCost,
		RefType:   normalizeChoice(r.FormValue("ref_type"), []string{"purchase", "wo", "ticket", "opname", "adjustment", "return", "manual"}, "manual"),
		Note:      strings.TrimSpace(r.FormValue("note")),
	})
	if err != nil {
		if errors.Is(err, inventory.ErrInsufficientStock) {
			a.flash(r, "danger", err.Error())
		} else {
			slog.Error("inventory: movement", "err", err)
			a.flash(r, "danger", "Gagal menyimpan transaksi stok.")
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Stok tercatat. Saldo "+item.Name+" sekarang "+views.QtyLabel(item.StockQty, item.UnitName)+".")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// MovementsList is the global movement log (GET /inventory/movements).
func (a *App) MovementsList(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	itemID := parseInt64(r.URL.Query().Get("item"))

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Inventory.CountMovements(r.Context(), principal.TenantID, itemID)
	if err != nil {
		slog.Error("inventory: count movements", "err", err)
	}
	pager := pagination.New(page, perPage, total)

	movements, err := a.Inventory.ListMovements(r.Context(), principal.TenantID, itemID, pager.Limit(), pager.Offset())
	if err != nil {
		slog.Error("inventory: movements", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat mutasi stok.")
		return
	}
	items, _ := a.Inventory.ListItems(r.Context(), principal.TenantID, inventory.ItemFilter{ActiveOnly: true})

	a.render(w, r, http.StatusOK, views.MovementsPage(a.page(r, "Mutasi Stok", "/inventory"), movements, items, itemID, pager, r.URL.Query()))
}

// InventoryMaster manages categories and units (GET /inventory/master).
func (a *App) InventoryMaster(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	categories, err := a.Inventory.ListCategories(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("inventory: categories", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat kategori.")
		return
	}
	units, _ := a.Inventory.ListUnits(r.Context(), principal.TenantID)

	a.render(w, r, http.StatusOK, views.InventoryMasterPage(a.page(r, "Master Inventaris", "/inventory"), categories, units))
}

// CategorySave creates or renames an item category (POST /inventory/categories).
func (a *App) CategorySave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama kategori wajib diisi.")
		http.Redirect(w, r, "/inventory/master", http.StatusSeeOther)
		return
	}
	if err := a.Inventory.SaveCategory(r.Context(), principal.TenantID, a.inventoryActor(r), parseInt64(r.FormValue("id")), name); err != nil {
		a.flash(r, "danger", "Gagal menyimpan kategori (nama mungkin sudah dipakai).")
	} else {
		a.flash(r, "success", "Kategori disimpan.")
	}
	http.Redirect(w, r, "/inventory/master", http.StatusSeeOther)
}

// CategoryDelete removes an item category (POST /inventory/categories/{id}/delete).
func (a *App) CategoryDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	switch err := a.Inventory.DeleteCategory(r.Context(), principal.TenantID, id, a.inventoryActor(r)); {
	case err == nil:
		a.flash(r, "success", "Kategori dihapus.")
	case errors.Is(err, inventory.ErrInUse):
		a.flash(r, "danger", "Kategori masih dipakai barang.")
	default:
		slog.Error("inventory: delete category", "err", err)
		a.flash(r, "danger", "Gagal menghapus kategori.")
	}
	http.Redirect(w, r, "/inventory/master", http.StatusSeeOther)
}

// UnitSave creates or renames a unit (POST /inventory/units).
func (a *App) UnitSave(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		a.flash(r, "danger", "Nama satuan wajib diisi.")
		http.Redirect(w, r, "/inventory/master", http.StatusSeeOther)
		return
	}
	if err := a.Inventory.SaveUnit(r.Context(), principal.TenantID, a.inventoryActor(r), parseInt64(r.FormValue("id")), name); err != nil {
		a.flash(r, "danger", "Gagal menyimpan satuan.")
	} else {
		a.flash(r, "success", "Satuan disimpan.")
	}
	http.Redirect(w, r, "/inventory/master", http.StatusSeeOther)
}

// UnitDelete removes a unit (POST /inventory/units/{id}/delete).
func (a *App) UnitDelete(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	switch err := a.Inventory.DeleteUnit(r.Context(), principal.TenantID, id, a.inventoryActor(r)); {
	case err == nil:
		a.flash(r, "success", "Satuan dihapus.")
	case errors.Is(err, inventory.ErrInUse):
		a.flash(r, "danger", "Satuan masih dipakai barang.")
	default:
		a.flash(r, "danger", "Gagal menghapus satuan.")
	}
	http.Redirect(w, r, "/inventory/master", http.StatusSeeOther)
}

// ---------------------------------------------------------------- opname

// OpnameList lists stock-take sessions (GET /inventory/opname).
func (a *App) OpnameList(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)

	page, perPage := pagination.Request(r.URL.Query())
	total, err := a.Inventory.CountOpnames(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("inventory: count opnames", "err", err)
	}
	pager := pagination.New(page, perPage, total)

	sessions, err := a.Inventory.ListOpnames(r.Context(), principal.TenantID, pager.Limit(), pager.Offset())
	if err != nil {
		slog.Error("inventory: opnames", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat stock opname.")
		return
	}
	a.render(w, r, http.StatusOK, views.OpnameListPage(a.page(r, "Stock Opname", "/inventory"), sessions, pager,
		r.URL.Query(), principal.Permissions.Has("inv.opname.manage")))
}

// OpnameCreate opens a session snapshotting every active item (POST /inventory/opname).
func (a *App) OpnameCreate(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	if err := r.ParseForm(); err != nil {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	id, err := a.Inventory.CreateOpname(r.Context(), principal.TenantID, a.inventoryActor(r), strings.TrimSpace(r.FormValue("note")))
	if err != nil {
		slog.Error("inventory: create opname", "err", err)
		a.flash(r, "danger", "Gagal membuka stock opname.")
		http.Redirect(w, r, "/inventory/opname", http.StatusSeeOther)
		return
	}
	a.flash(r, "success", "Stock opname dibuka. Isi jumlah fisik lalu setujui untuk menyesuaikan stok.")
	http.Redirect(w, r, "/inventory/opname/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// OpnameDetail is the counting sheet (GET /inventory/opname/{id}).
func (a *App) OpnameDetail(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	opname, err := a.Inventory.GetOpname(r.Context(), principal.TenantID, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, inventory.ErrNotFound) {
			status = http.StatusNotFound
		}
		a.renderError(w, r, status, "Tidak ditemukan", "Sesi stock opname tidak ditemukan.")
		return
	}
	a.render(w, r, http.StatusOK, views.OpnameDetailPage(a.page(r, "Stock Opname", "/inventory"), opname))
}

// OpnameSaveCounts stores the physical counts (POST /inventory/opname/{id}/counts).
func (a *App) OpnameSaveCounts(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	if err := r.ParseForm(); err != nil || id == 0 {
		a.renderError(w, r, http.StatusBadRequest, "Permintaan tidak valid", "Formulir tidak dapat dibaca.")
		return
	}

	counts := map[int64]float64{}
	notes := map[int64]string{}
	for key, values := range r.Form {
		if !strings.HasPrefix(key, "count_") || len(values) == 0 {
			continue
		}
		itemID := parseInt64(strings.TrimPrefix(key, "count_"))
		raw := strings.TrimSpace(values[0])
		if itemID == 0 || raw == "" {
			continue // blank means "not counted yet"
		}
		qty := parseFloatValue(raw)
		if qty < 0 {
			continue
		}
		counts[itemID] = qty
		notes[itemID] = strings.TrimSpace(r.FormValue("note_" + strconv.FormatInt(itemID, 10)))
	}

	target := "/inventory/opname/" + strconv.FormatInt(id, 10)
	if err := a.Inventory.SaveCounts(r.Context(), principal.TenantID, id, a.inventoryActor(r), counts, notes); err != nil {
		if errors.Is(err, inventory.ErrOpnameNotDraft) {
			a.flash(r, "warning", "Sesi ini sudah selesai dan tidak dapat diubah.")
		} else {
			slog.Error("inventory: save counts", "err", err)
			a.flash(r, "danger", "Gagal menyimpan hasil hitung.")
		}
	} else {
		a.flash(r, "success", strconv.Itoa(len(counts))+" hasil hitung disimpan.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// OpnameApprove posts the differences as adjustments (POST /inventory/opname/{id}/approve).
func (a *App) OpnameApprove(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))
	target := "/inventory/opname/" + strconv.FormatInt(id, 10)

	adjusted, err := a.Inventory.ApproveOpname(r.Context(), principal.TenantID, id, a.inventoryActor(r))
	switch {
	case err == nil:
		a.flash(r, "success", strconv.Itoa(adjusted)+" barang disesuaikan sesuai hasil hitung fisik.")
		http.Redirect(w, r, "/inventory", http.StatusSeeOther)
	case errors.Is(err, inventory.ErrOpnameNoCounts):
		a.flash(r, "danger", "Belum ada jumlah fisik yang diisi.")
		http.Redirect(w, r, target, http.StatusSeeOther)
	case errors.Is(err, inventory.ErrOpnameNotDraft):
		a.flash(r, "warning", "Sesi ini sudah selesai atau dibatalkan.")
		http.Redirect(w, r, target, http.StatusSeeOther)
	default:
		slog.Error("inventory: approve opname", "err", err)
		a.flash(r, "danger", "Gagal menyetujui stock opname.")
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}

// OpnameCancel cancels a session (POST /inventory/opname/{id}/cancel).
func (a *App) OpnameCancel(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	if err := a.Inventory.CancelOpname(r.Context(), principal.TenantID, id, a.inventoryActor(r)); err != nil {
		a.flash(r, "danger", "Gagal membatalkan sesi.")
	} else {
		a.flash(r, "warning", "Sesi stock opname dibatalkan.")
	}
	http.Redirect(w, r, "/inventory/opname", http.StatusSeeOther)
}

// ItemCardCSV exports an item's stock ledger (GET /inventory/{id}/card.csv).
func (a *App) ItemCardCSV(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	item, movements, err := a.Inventory.StockCard(r.Context(), principal.TenantID, id)
	if err != nil {
		slog.Error("inventory: stock card csv", "err", err)
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Barang tidak ditemukan.")
		return
	}

	a.streamCSV(w, "kartu-stok-"+item.SKU+".csv",
		[]string{"Tanggal", "Arah", "Jumlah", "Satuan", "Sumber", "Catatan", "Dicatat oleh", "Saldo"},
		func(writer *csv.Writer) error {
			running := 0.0
			for _, m := range movements {
				if m.Direction == "in" {
					running += m.Qty
				} else {
					running -= m.Qty
				}
				if err := writer.Write([]string{
					m.CreatedAt.In(jakartaLocation()).Format("2006-01-02 15:04"),
					finance.DirectionLabel(m.Direction),
					views.QtyLabel(m.Qty, ""),
					item.UnitName,
					m.RefType,
					m.Note,
					m.Actor,
					views.QtyLabel(running, ""),
				}); err != nil {
					return err
				}
			}
			return nil
		})
}

// OpnameVarianceCSV exports a stock-take sheet with its variances
// (GET /inventory/opname/{id}/variance.csv).
func (a *App) OpnameVarianceCSV(w http.ResponseWriter, r *http.Request) {
	principal := a.principal(r)
	id := parseInt64(chi.URLParam(r, "id"))

	opname, err := a.Inventory.GetOpname(r.Context(), principal.TenantID, id)
	if err != nil {
		slog.Error("inventory: opname csv", "err", err)
		a.renderError(w, r, http.StatusNotFound, "Tidak ditemukan", "Stock opname tidak ditemukan.")
		return
	}

	a.streamCSV(w, "opname-"+opname.Code+".csv",
		[]string{"SKU", "Barang", "Satuan", "Stok sistem", "Hasil hitung", "Selisih", "Catatan"},
		func(writer *csv.Writer) error {
			for _, line := range opname.Lines {
				counted, diff := "", ""
				if line.CountedQty != nil {
					counted = views.QtyLabel(*line.CountedQty, "")
				}
				if d := line.Difference(); d != nil {
					diff = views.QtyLabel(*d, "")
				}
				if err := writer.Write([]string{line.SKU, line.ItemName, line.UnitName,
					views.QtyLabel(line.SystemQty, ""), counted, diff, line.Note}); err != nil {
					return err
				}
			}
			return nil
		})
}

// ---------------------------------------------------------------- helpers

func (a *App) inventoryActor(r *http.Request) inventory.ActorInfo {
	info := a.actor(r)
	return inventory.ActorInfo{ID: info.ID, Name: info.Name, IP: info.IP, UserAgent: info.UserAgent}
}

func itemInputFromForm(r *http.Request) (inventory.ItemInput, string) {
	name := strings.TrimSpace(r.FormValue("name"))
	sku := strings.TrimSpace(r.FormValue("sku"))
	if name == "" {
		return inventory.ItemInput{}, "Nama barang wajib diisi."
	}
	if sku == "" {
		return inventory.ItemInput{}, "Kode/SKU barang wajib diisi."
	}

	input := inventory.ItemInput{
		SKU:        sku,
		Name:       name,
		MinQty:     parseFloatValue(r.FormValue("min_qty")),
		Cost:       parseInt64(r.FormValue("cost")),
		OpeningQty: parseFloatValue(r.FormValue("opening_qty")),
		Warehouse:  strings.TrimSpace(r.FormValue("warehouse")),
		Notes:      strings.TrimSpace(r.FormValue("notes")),
		Active:     r.FormValue("active") != "",
	}
	if v := parseInt64(r.FormValue("category_id")); v > 0 {
		input.CategoryID = &v
	}
	if v := parseInt64(r.FormValue("unit_id")); v > 0 {
		input.UnitID = &v
	}
	return input, ""
}

func (a *App) renderItemForm(w http.ResponseWriter, r *http.Request, item *inventory.Item) {
	a.renderItemFormWith(w, r, item, nil)
}

func (a *App) renderItemFormWith(w http.ResponseWriter, r *http.Request, item *inventory.Item, movements []inventory.Movement) {
	principal := a.principal(r)

	categories, err := a.Inventory.ListCategories(r.Context(), principal.TenantID)
	if err != nil {
		slog.Error("inventory: categories", "err", err)
		a.renderError(w, r, http.StatusInternalServerError, "Terjadi kesalahan", "Gagal memuat kategori.")
		return
	}
	units, _ := a.Inventory.ListUnits(r.Context(), principal.TenantID)

	title := "Barang Baru"
	if item != nil {
		title = item.Name
	}
	a.render(w, r, http.StatusOK, views.ItemFormPage(
		a.page(r, title, "/inventory"), item, categories, units, movements,
		principal.Permissions.Has("inv.item.write"),
		principal.Permissions.Has("inv.stock.write")))
}

func inventorySaveMessage(err error) string {
	if errors.Is(err, inventory.ErrConflict) {
		return "Kode/SKU barang sudah dipakai."
	}
	slog.Error("inventory: save", "err", err)
	return "Gagal menyimpan barang."
}
