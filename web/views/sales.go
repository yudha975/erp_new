package views

import (
	"net/url"
	"strconv"
	"strings"

	"axerp/internal/modules/customers"
	"axerp/internal/modules/identity"
	"axerp/internal/modules/inventory"
	"axerp/internal/modules/sales"
	"axerp/internal/platform/pagination"
)

// SalesOrdersData is the order queue.
type SalesOrdersData struct {
	Orders    []sales.Order
	Filter    sales.OrderFilter
	Stats     sales.OrderStats
	Pager     pagination.Params
	Query     url.Values
	CanManage bool
}

// WorkOrdersData is the installation queue.
type WorkOrdersData struct {
	Orders    []sales.WorkOrder
	Filter    sales.WOFilter
	Stats     sales.WOStats
	Pager     pagination.Params
	Query     url.Values
	CanManage bool
	MineOnly  bool
	// FieldOnly marks an actor who defaults to their own assignments; the form then
	// submits `scope=all` when they untick the box, so "show everything" is explicit
	// rather than "no filter" meaning two different things.
	FieldOnly bool
}

// WorkOrderDetailData is everything the installation screen needs.
type WorkOrderDetailData struct {
	// SOOrder/SOPayments carry the linked sales order so the installation page can
	// take the registration or DP payment where the work actually finishes.
	SOOrder    *sales.Order
	SOPayments []sales.Payment
	CanPay     bool
	Order      sales.WorkOrder
	Timeline   []sales.WOLog
	Users      []identity.User
	Items      []inventory.Item
	Assets     []inventory.Asset
	// One flag per action. The office holds `wo.order.manage`, which satisfies all of
	// them; a technician is granted only the field work, so the installation screen
	// shows materials, notes and photo and leaves the rest read-only.
	CanManage    bool
	CanMaterial  bool
	CanNotes     bool
	CanSchedule  bool
	CanTechnical bool
	CanActivate  bool
	CanAsset     bool
	CanCancel    bool
	Today        string
}

func salesOrderURL(id int64) string { return "/sales-orders/" + strconv.FormatInt(id, 10) }
func workOrderURL(id int64) string  { return "/work-orders/" + strconv.FormatInt(id, 10) }

// orderMapsLink builds a Google Maps link from the order's coordinates.
func orderMapsLink(o sales.Order) string {
	if o.SharelocLat != nil && o.SharelocLng != nil {
		return "https://www.google.com/maps?q=" + formatFloat(*o.SharelocLat) + "," + formatFloat(*o.SharelocLng)
	}
	return o.SharelocURL
}

func orderCustomerLink(o sales.Order) string {
	if o.CustomerID == nil {
		return ""
	}
	return "/customers/" + strconv.FormatInt(*o.CustomerID, 10)
}

func orderRemaining(o sales.Order) int64 {
	if o.TotalAmount <= 0 {
		return 0
	}
	remaining := o.TotalAmount - o.PaidAmount
	if remaining < 0 {
		return 0
	}
	return remaining
}

func orderPaymentProgress(o sales.Order) string {
	if o.TotalAmount <= 0 {
		return "width: 0%"
	}
	pct := int(o.PaidAmount * 100 / o.TotalAmount)
	if pct > 100 {
		pct = 100
	}
	if pct < 2 {
		pct = 2
	}
	return "width: " + strconv.Itoa(pct) + "%"
}

// orderCanConvert delegates to the sales package, so the button and the engine
// can never disagree about whether an order (including a revived prospect) may
// become a work order.
func orderCanConvert(o sales.Order) bool {
	return sales.CanConvert(o)
}

// ---- form field accessors (nil-safe for the create form) ----

func orderString(o *sales.Order, get func(*sales.Order) string) string {
	if o == nil {
		return ""
	}
	return get(o)
}

func orderNumber(o *sales.Order) string {
	return orderString(o, func(v *sales.Order) string { return v.Number })
}
func orderCustName(o *sales.Order) string {
	return orderString(o, func(v *sales.Order) string { return v.CustomerName })
}
func orderCustPhone(o *sales.Order) string {
	return orderString(o, func(v *sales.Order) string { return v.CustomerPhone })
}
func orderCustAddress(o *sales.Order) string {
	return orderString(o, func(v *sales.Order) string { return v.CustomerAddress })
}
func orderShareloc(o *sales.Order) string {
	return orderString(o, func(v *sales.Order) string { return v.SharelocURL })
}
func orderTechnicianNote(o *sales.Order) string {
	return orderString(o, func(v *sales.Order) string { return v.TechnicianNote })
}
func orderNotes(o *sales.Order) string {
	return orderString(o, func(v *sales.Order) string { return v.Notes })
}
func orderCoverageNote(o *sales.Order) string {
	return orderString(o, func(v *sales.Order) string { return v.CoverageNote })
}

func orderLat(o *sales.Order) string {
	if o == nil || o.SharelocLat == nil {
		return ""
	}
	return formatFloat(*o.SharelocLat)
}

func orderLng(o *sales.Order) string {
	if o == nil || o.SharelocLng == nil {
		return ""
	}
	return formatFloat(*o.SharelocLng)
}

func orderPaymentType(o *sales.Order) string {
	// Payments are optional, so a new order starts with no arrangement rather than
	// assuming cash — the same default the server applies.
	if o == nil || o.PaymentType == "" {
		return "none"
	}
	return o.PaymentType
}

func orderCoverage(o *sales.Order) string {
	if o == nil || o.CoverageStatus == "" {
		return "prospect"
	}
	return o.CoverageStatus
}

func orderPackageID(o *sales.Order) int64 {
	if o == nil || o.PackageID == nil {
		return 0
	}
	return *o.PackageID
}

func orderDPAmount(o *sales.Order) string {
	if o == nil || o.DPAmount == 0 {
		return ""
	}
	return strconv.FormatInt(o.DPAmount, 10)
}

func orderTotalAmount(o *sales.Order) string {
	if o == nil || o.TotalAmount == 0 {
		return ""
	}
	return strconv.FormatInt(o.TotalAmount, 10)
}

// orderIsPersisted separates a stored order from the draft object used to
// pre-fill the create form (for example from a prospect).
func orderIsPersisted(o *sales.Order) bool {
	return o != nil && o.ID > 0
}

func orderFormTitle(o *sales.Order) string {
	if !orderIsPersisted(o) {
		return "Sales Order Baru"
	}
	return "Ubah " + o.Number
}

func orderFormAction(o *sales.Order) string {
	if !orderIsPersisted(o) {
		return "/sales-orders"
	}
	return salesOrderURL(o.ID)
}

// ---- work order helpers ----

func woScheduleValue(wo sales.WorkOrder) string {
	if wo.ScheduledAt == nil {
		return ""
	}
	return wo.ScheduledAt.In(jakarta()).Format("2006-01-02T15:04")
}

func woTechnicians(wo sales.WorkOrder) string {
	if len(wo.TechnicianNames) == 0 {
		return "Belum ditugaskan"
	}
	return strings.Join(wo.TechnicianNames, ", ")
}

func woMapsLink(wo sales.WorkOrder) string { return wo.CustomerShare }

func woCanActivate(wo sales.WorkOrder) bool {
	return wo.Status != "done" && wo.Status != "cancelled"
}

func woTechnicalComplete(wo sales.WorkOrder) bool {
	return strings.TrimSpace(wo.IP) != "" && strings.TrimSpace(wo.PPPoEUser) != ""
}

// woMaterialValue is the total quantity used on the job.
func woMaterialValue(wo sales.WorkOrder) string {
	total := 0.0
	for _, item := range wo.Items {
		total += item.Qty
	}
	return QtyLabel(total, "")
}

func woItemOptions(items []inventory.Item) []inventory.Item { return items }

func userLabel(u identity.User) string {
	return u.Name + " (@" + u.Username + ")"
}

func assetLabel(a inventory.Asset) string {
	label := a.Name + " (" + a.Code + ")"
	if a.SerialNo != "" {
		label += " · SN " + a.SerialNo
	}
	if a.CustomerName != "" {
		label += " · terpasang di " + a.CustomerName
	}
	return label
}

func customerPickerJSONFor(c *customers.Customer) string { return customerPickerJSON(c) }

// orderCustomer seeds the Alpine customer picker: an existing customer for the
// order, or nil for a brand-new prospect whose data lives in the draft fields.
func orderCustomer(o *sales.Order, list []customers.Customer) *customers.Customer {
	if o == nil || o.CustomerID == nil {
		return nil
	}
	for i := range list {
		if list[i].ID == *o.CustomerID {
			return &list[i]
		}
	}
	return &customers.Customer{
		ID:      *o.CustomerID,
		Code:    o.CustomerCode,
		Name:    o.CustomerName,
		Address: o.CustomerAddress,
		Phone:   o.CustomerPhone,
	}
}

func noteSuffix(note string) string {
	if strings.TrimSpace(note) == "" {
		return ""
	}
	return " · " + note
}

// inventoryConditionLabel keeps the asset condition wording in one place.
func inventoryConditionLabel(condition string) string {
	return inventory.ConditionLabel(condition)
}

// ---- registration marker ----

func orderWithRegistration(o *sales.Order) bool {
	return o != nil && o.WithRegistration
}

func orderRegistrationLabel(o *sales.Order) string {
	return sales.RegistrationLabel(orderWithRegistration(o))
}

func orderRegistrationFee(o *sales.Order) string {
	if o == nil || o.RegistrationFee == 0 {
		return ""
	}
	return strconv.FormatInt(o.RegistrationFee, 10)
}

// orderRegistrationState is the marker plus whether the signup fee is in, derived
// from the recorded payments (see sales.RegistrationState). The *For variants serve
// the list and detail pages, where the order arrives by value; the pointer form is
// nil-safe for the create form.
func orderRegistrationState(o *sales.Order) string {
	if o == nil {
		return sales.RegistrationNone
	}
	return orderRegistrationStateFor(*o)
}

func orderRegistrationStateFor(o sales.Order) string {
	return sales.RegistrationState(o.WithRegistration, o.RegistrationPaid, o.RegistrationFee)
}

func orderRegistrationSummary(o *sales.Order) string {
	return sales.RegistrationStateLabel(orderRegistrationState(o))
}

func orderRegistrationSummaryFor(o sales.Order) string {
	return sales.RegistrationStateLabel(orderRegistrationStateFor(o))
}

func orderRegistrationTone(o *sales.Order) string {
	return sales.RegistrationStateTone(orderRegistrationState(o))
}

func orderRegistrationToneFor(o sales.Order) string {
	return sales.RegistrationStateTone(orderRegistrationStateFor(o))
}

// orderRegistrationDetail is the supporting line: the fee and, once it is in, when
// it was received.
func orderRegistrationDetailFor(o sales.Order) string {
	if !o.WithRegistration {
		return ""
	}
	parts := []string{}
	if o.RegistrationFee > 0 {
		parts = append(parts, "biaya "+rupiah(o.RegistrationFee))
	}
	if o.RegistrationPaidAt != nil {
		parts = append(parts, "dibayar "+o.RegistrationPaidAt.In(jakarta()).Format("02 Jan 2006"))
	} else {
		parts = append(parts, "belum ada pembayaran")
	}
	return strings.Join(parts, " · ")
}

// crewUserVisible reports whether a user appears in the crew picker. Assignees who no
// longer hold a field role are kept on the job through hidden fields, so a save never
// silently drops them.
func crewUserVisible(users []identity.User, id int64) bool {
	for _, u := range users {
		if u.ID == id {
			return true
		}
	}
	return false
}

// crewOffListNames lists technicians on the job whose name is not among the users the
// picker shows — somebody assigned before their role changed. They are kept on the job
// (through hidden fields) and called out so the list is not silently incomplete.
func crewOffListNames(users []identity.User, names []string) []string {
	visible := map[string]bool{}
	for _, u := range users {
		visible[u.Name] = true
	}
	var out []string
	for _, name := range names {
		if !visible[name] {
			out = append(out, name)
		}
	}
	return out
}

// packageOptionsForOrder lists the packages a new order may pick: the active ones,
// plus the order's current package even if it has since been deactivated — otherwise
// editing an old order would silently move the customer to another package.
func packageOptionsForOrder(packages []customers.Package, selectedID int64) []customers.Package {
	out := make([]customers.Package, 0, len(packages))
	for _, pkg := range packages {
		if pkg.Active || pkg.ID == selectedID {
			out = append(out, pkg)
		}
	}
	return out
}

// assetsForJob are the devices installed by this specific work order.
func assetsForJob(order sales.WorkOrder, assets []inventory.Asset) []inventory.Asset {
	var out []inventory.Asset
	for _, a := range assets {
		if a.WOID != nil && *a.WOID == order.ID {
			out = append(out, a)
		}
	}
	return out
}

// otherAssetsForCustomer are the customer's other devices — installed earlier, or
// simply registered to them. Kept separate so a repeat visit does not look like it
// installed the modem from the previous installation.
func otherAssetsForCustomer(order sales.WorkOrder, assets []inventory.Asset) []inventory.Asset {
	var out []inventory.Asset
	for _, a := range assets {
		if a.CustomerID == nil || *a.CustomerID != order.CustomerID {
			continue
		}
		if a.WOID != nil && *a.WOID == order.ID {
			continue
		}
		out = append(out, a)
	}
	return out
}

// deviceKeywords mark the material lines that should end up as a tracked asset, so
// the job can prompt for it instead of relying on somebody remembering.
var deviceKeywords = []string{"modem", "ont", "router", "switch", "gpon", "onu", "access point", "ap ", "mikrotik"}

// jobNeedsAssetRecord reports that the job consumed a device as material but no asset
// is linked to it yet.
func jobNeedsAssetRecord(order sales.WorkOrder, assets []inventory.Asset) bool {
	if len(assetsForJob(order, assets)) > 0 {
		return false
	}
	for _, item := range order.Items {
		haystack := strings.ToLower(item.ItemName + " " + item.SKU)
		for _, keyword := range deviceKeywords {
			if strings.Contains(haystack, keyword) {
				return true
			}
		}
	}
	return false
}
