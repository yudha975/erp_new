package views

import (
	"net/url"
	"strconv"
	"strings"

	"axerp/internal/modules/customers"
	"axerp/internal/modules/sales"
	"axerp/internal/platform/pagination"
)

// customersExportURL carries the active directory filters into the CSV export, so the
// downloaded file matches the rows the operator is looking at.
func customersExportURL(f customers.CustomerFilter) string {
	q := url.Values{}
	setIfNotEmpty(q, "q", f.Search)
	setIfNotEmpty(q, "status", f.Status)
	if f.PackageID > 0 {
		q.Set("package", itoa64(f.PackageID))
	}
	setIfNotEmpty(q, "coverage", f.Coverage)
	setIfNotEmpty(q, "registration", f.Registration)
	setIfNotEmpty(q, "registration_paid", f.RegistrationPaid)
	if encoded := q.Encode(); encoded != "" {
		return "/customers/export.csv?" + encoded
	}
	return "/customers/export.csv"
}

// CustomersPageData is the directory page.
type CustomersPageData struct {
	Customers []customers.Customer
	Packages  []customers.Package
	Filter    customers.CustomerFilter
	Stats     customers.Stats
	// Pager carries the page state; Query is the live query string, so page links
	// keep every filter (the hand-rolled version dropped some of them).
	Pager        pagination.Params
	Query        url.Values
	CanWrite     bool
	CanImport    bool
	CanTechnical bool
}

// CustomerImportData is the upload page.
type CustomerImportData struct {
	Pager    pagination.Params
	Query    url.Values
	Batches  []customers.ImportBatch
	Packages []customers.Package
}

// mapsLink prefers exact coordinates and falls back to a pasted shareloc URL.
func mapsLink(c customers.Customer) string {
	if c.SharelocLat != nil && c.SharelocLng != nil {
		return "https://www.google.com/maps?q=" + formatFloat(*c.SharelocLat) + "," + formatFloat(*c.SharelocLng)
	}
	if c.SharelocURL != "" {
		return c.SharelocURL
	}
	return ""
}

func hasCoords(c customers.Customer) bool { return c.SharelocLat != nil && c.SharelocLng != nil }

func packageLabel(p customers.Package) string {
	label := p.Name
	if p.SpeedMbps != nil {
		label = strconv.Itoa(*p.SpeedMbps) + " Mbps · " + p.Name
	}
	if p.MonthlyPrice > 0 {
		label += " · " + rupiah(p.MonthlyPrice) + "/bln"
	}
	return label
}

func importStatusLabel(status string) string {
	switch status {
	case "preview":
		return "Pratinjau"
	case "applied":
		return "Diterapkan"
	case "cancelled":
		return "Dibatalkan"
	default:
		return status
	}
}

func importStatusTone(status string) string {
	switch status {
	case "applied":
		return "success"
	case "preview":
		return "warning"
	default:
		return "neutral"
	}
}

// customerCoverageNote renders the coverage decision line.
func customerCoverageNote(c customers.Customer) string {
	if c.CoverageCheckedBy == "" || c.CoverageCheckedAt == nil {
		return "Belum diverifikasi"
	}
	return "Diverifikasi " + c.CoverageCheckedBy + " · " + c.CoverageCheckedAt.In(jakarta()).Format("02 Jan 2006")
}

// prospectOrderURL opens the sales order form pre-filled from a lead, so a
// prospect captured during network expansion does not have to be retyped once
// the area is covered. The reason travels with it into the coverage note.
func prospectOrderURL(pr customers.Prospect) string {
	q := url.Values{}
	q.Set("name", pr.Name)
	q.Set("phone", pr.Phone)
	q.Set("address", pr.Address)
	q.Set("shareloc", pr.SharelocURL)
	q.Set("coverage_note", pr.Reason)
	return "/sales-orders/new?" + q.Encode()
}

func prospectAddress(p customers.Prospect) string {
	if p.Address != "" {
		return p.Address
	}
	return p.SharelocURL
}

func trimSpaceAll(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, strings.TrimSpace(v))
	}
	return out
}

func itoaPtr(v *int) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(*v)
}

// customerFormTitle / Action keep the form usable for both create and edit.
func customerFormTitle(c *customers.Customer) string {
	if c == nil {
		return "Pelanggan Baru"
	}
	return c.Name
}

func customerFormAction(c *customers.Customer) string {
	if c == nil {
		return "/customers"
	}
	return "/customers/" + strconv.FormatInt(c.ID, 10)
}

func customerField(c *customers.Customer, get func(*customers.Customer) string) string {
	if c == nil {
		return ""
	}
	return get(c)
}

func customerName(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.Name })
}
func customerCode(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.Code })
}
func customerPhone(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.Phone })
}
func customerEmail(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.Email })
}
func customerAddress(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.Address })
}
func customerVillage(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.Village })
}
func customerCity(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.City })
}
func customerNotes(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.Notes })
}
func customerShareloc(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.SharelocURL })
}
func customerIP(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.IP })
}
func customerPPPoEUser(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.PPPoEUser })
}
func customerPPPoEPass(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.PPPoEPass })
}
func customerRouter(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.Router })
}
func customerModemSN(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.ModemSN })
}
func customerODPPort(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.ODPPort })
}

func customerCoverageNoteText(c *customers.Customer) string {
	return customerField(c, func(v *customers.Customer) string { return v.CoverageNote })
}

func customerStatus(c *customers.Customer) string {
	if c == nil || c.Status == "" {
		return "aktif"
	}
	return c.Status
}

func customerCoverage(c *customers.Customer) string {
	if c == nil || c.Coverage == "" {
		return "covered"
	}
	return c.Coverage
}

func customerPackageID(c *customers.Customer) int64 {
	if c == nil || c.PackageID == nil {
		return 0
	}
	return *c.PackageID
}

func customerInstalledAt(c *customers.Customer) string {
	if c == nil || c.InstalledAt == nil {
		return ""
	}
	return c.InstalledAt.Format("2006-01-02")
}

func customerLat(c *customers.Customer) string {
	if c == nil || c.SharelocLat == nil {
		return ""
	}
	return formatFloat(*c.SharelocLat)
}

func customerLng(c *customers.Customer) string {
	if c == nil || c.SharelocLng == nil {
		return ""
	}
	return formatFloat(*c.SharelocLng)
}

// customerWithRegistration is the nil-safe form accessor for the marker.
func customerWithRegistration(c *customers.Customer) bool {
	return c != nil && c.WithRegistration
}

// customerRegistrationState is the client-side marker: registered or not, and
// whether the signup fee has been received (derived from their orders' payments).
func customerRegistrationState(c *customers.Customer) string {
	if c == nil {
		return sales.RegistrationNone
	}
	return sales.CustomerRegistrationState(c.WithRegistration, c.RegistrationPaidAmount,
		c.RegistrationUnpaidOrders)
}

func customerRegistrationLabel(c *customers.Customer) string {
	return sales.RegistrationStateLabel(customerRegistrationState(c))
}

func customerRegistrationTone(c *customers.Customer) string {
	return sales.RegistrationStateTone(customerRegistrationState(c))
}

// customerRegistrationDetail shows the amount and date once the fee is in.
func customerRegistrationDetail(c *customers.Customer) string {
	if c == nil || !c.WithRegistration {
		return ""
	}
	if c.RegistrationPaidAt == nil || c.RegistrationPaidAmount == 0 {
		return "belum ada pembayaran"
	}
	return rupiah(c.RegistrationPaidAmount) + " · " + c.RegistrationPaidAt.In(jakarta()).Format("02 Jan 2006")
}
