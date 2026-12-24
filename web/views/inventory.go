package views

import (
	"strconv"
	"strings"

	"axerp/internal/modules/inventory"
	"axerp/internal/platform/pagination"
	"net/url"
)

// InventoryPageData is the item list.
type InventoryPageData struct {
	Items      []inventory.Item
	Categories []inventory.Category
	Filter     inventory.ItemFilter
	Stats      inventory.Stats
	Pager      pagination.Params
	Query      url.Values
	CanWrite   bool
	CanStock   bool
	CanOpname  bool
}

// AssetsPageData is the asset registry.
type AssetsPageData struct {
	Assets     []inventory.Asset
	Categories []inventory.AssetCategory
	Filter     inventory.AssetFilter
	Stats      inventory.AssetStats
	Pager      pagination.Params
	Query      url.Values
	CanManage  bool
}

// QtyLabel renders a quantity with its unit, trimming trailing zeros.
func QtyLabel(qty float64, unit string) string {
	value := strconv.FormatFloat(qty, 'f', 2, 64)
	value = strings.TrimRight(value, "0")
	value = strings.TrimSuffix(value, ".")
	if value == "" {
		value = "0"
	}
	// Thousands separator for readability (1.200 m).
	parts := strings.SplitN(value, ".", 2)
	digits := parts[0]
	var out []byte
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, byte(r))
	}
	label := string(out)
	if len(parts) == 2 {
		label += "," + parts[1]
	}
	if unit != "" {
		label += " " + unit
	}
	return label
}

func stockTone(item inventory.Item) string {
	switch {
	case item.StockQty <= 0:
		return "danger"
	case item.LowStock():
		return "warning"
	default:
		return "success"
	}
}

func stockLabel(item inventory.Item) string {
	switch {
	case item.StockQty <= 0:
		return "Habis"
	case item.LowStock():
		return "Menipis"
	default:
		return "Cukup"
	}
}

// stockBarPct shows the balance relative to twice the minimum level, which keeps
// the bar meaningful without a fixed scale.
func stockBarPct(item inventory.Item) string {
	reference := item.MinQty * 2
	if reference <= 0 {
		reference = 10
	}
	pct := int(item.StockQty / reference * 100)
	if pct > 100 {
		pct = 100
	}
	if pct < 2 {
		pct = 2
	}
	return "width: " + strconv.Itoa(pct) + "%"
}

func itemURLLabel(item *inventory.Item) string {
	if item == nil {
		return ""
	}
	return item.Name
}

func itemFormAction(item *inventory.Item) string {
	if item == nil {
		return "/inventory"
	}
	return "/inventory/" + strconv.FormatInt(item.ID, 10)
}

func itemSKU(item *inventory.Item) string {
	return itemString(item, func(i *inventory.Item) string { return i.SKU })
}
func itemName(item *inventory.Item) string {
	return itemString(item, func(i *inventory.Item) string { return i.Name })
}
func itemWarehouse(item *inventory.Item) string {
	return itemString(item, func(i *inventory.Item) string { return i.Warehouse })
}
func itemNotes(item *inventory.Item) string {
	return itemString(item, func(i *inventory.Item) string { return i.Notes })
}
func itemMinQty(item *inventory.Item) string {
	if item == nil || item.MinQty == 0 {
		return ""
	}
	return strconv.FormatFloat(item.MinQty, 'f', -1, 64)
}
func itemCost(item *inventory.Item) string {
	if item == nil || item.Cost == 0 {
		return ""
	}
	return strconv.FormatInt(item.Cost, 10)
}
func itemActive(item *inventory.Item) bool { return item == nil || item.Active }

func itemString(item *inventory.Item, get func(*inventory.Item) string) string {
	if item == nil {
		return ""
	}
	return get(item)
}

func itemCategoryID(item *inventory.Item) int64 {
	return nestedID(item, func(i *inventory.Item) *int64 { return i.CategoryID })
}
func itemUnitID(item *inventory.Item) int64 {
	return nestedID(item, func(i *inventory.Item) *int64 { return i.UnitID })
}

func nestedID(item *inventory.Item, get func(*inventory.Item) *int64) int64 {
	if item == nil {
		return 0
	}
	if v := get(item); v != nil {
		return *v
	}
	return 0
}

// ---------------------------------------------------------------- assets

func assetFormAction(asset *inventory.Asset) string {
	if asset == nil {
		return "/assets"
	}
	return "/assets/" + strconv.FormatInt(asset.ID, 10)
}

func assetFormTitle(asset *inventory.Asset) string {
	if asset == nil {
		return "Aset Baru"
	}
	return asset.Name
}

func assetString(asset *inventory.Asset, get func(*inventory.Asset) string) string {
	if asset == nil {
		return ""
	}
	return get(asset)
}

func assetCode(a *inventory.Asset) string {
	return assetString(a, func(v *inventory.Asset) string { return v.Code })
}
func assetName(a *inventory.Asset) string {
	return assetString(a, func(v *inventory.Asset) string { return v.Name })
}
func assetSerial(a *inventory.Asset) string {
	return assetString(a, func(v *inventory.Asset) string { return v.SerialNo })
}
func assetBrand(a *inventory.Asset) string {
	return assetString(a, func(v *inventory.Asset) string { return v.Brand })
}
func assetWarehouse(a *inventory.Asset) string {
	return assetString(a, func(v *inventory.Asset) string { return v.Warehouse })
}
func assetNotes(a *inventory.Asset) string {
	return assetString(a, func(v *inventory.Asset) string { return v.Notes })
}

func assetPurchaseDate(a *inventory.Asset) string {
	if a == nil || a.PurchaseDate == nil {
		return ""
	}
	return *a.PurchaseDate
}

func assetCost(a *inventory.Asset) string {
	if a == nil || a.Cost == 0 {
		return ""
	}
	return strconv.FormatInt(a.Cost, 10)
}

func assetCondition(a *inventory.Asset) string {
	if a == nil || a.Condition == "" {
		return "aktif"
	}
	return a.Condition
}

func assetCategoryID(a *inventory.Asset) int64 {
	if a == nil || a.CategoryID == nil {
		return 0
	}
	return *a.CategoryID
}

// assetPlacement describes where the device currently is.
// brandSuffix renders " · Merek" after the asset code when present.
func brandSuffix(a inventory.Asset) string {
	if a.Brand == "" {
		return ""
	}
	return " · " + a.Brand
}

func assetPlacement(a inventory.Asset) string {
	if a.CustomerName != "" {
		return a.CustomerName
	}
	// The warehouse field often already reads "Gudang Utama".
	if a.Warehouse != "" {
		return a.Warehouse
	}
	return "Gudang"
}

func itemFormTitleSuffix(item *inventory.Item) string {
	if item == nil {
		return "Barang Baru"
	}
	return ""
}

// countedValue renders an opname count, blank when the item has not been counted.
func countedValue(line inventory.OpnameLine) string {
	if line.CountedQty == nil {
		return ""
	}
	return QtyLabel(*line.CountedQty, "")
}
