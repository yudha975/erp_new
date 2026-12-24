package views

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"axerp/internal/modules/customers"
	"axerp/internal/modules/notify"
	"axerp/internal/modules/settings"
	"axerp/internal/modules/tickets"
	"axerp/internal/platform/pagination"
)

// TicketsPageData is the helpdesk queue.
type TicketsPageData struct {
	Tickets   []tickets.Ticket
	Filter    tickets.Filter
	Stats     tickets.Stats
	Pager     pagination.Params
	Query     url.Values
	CanManage bool
	CanClaim  bool
	MineOnly  bool
}

// TicketActions tells the detail page which buttons to offer.
type TicketActions struct {
	CanClaim  bool
	CanManage bool
	IsMine    bool
}

// WhatsAppPanelData is the gateway page model (templates and the log have their
// own pages now).
type WhatsAppPanelData struct {
	Config     settings.WhatsApp
	Queued     int
	Failed     int
	State      string
	CanWrite   bool
	Recipients []string
}

func ticketURL(id int64) string { return "/tickets/" + strconv.FormatInt(id, 10) }

func customerURL(id *int64) string {
	if id == nil {
		return ""
	}
	return "/customers/" + strconv.FormatInt(*id, 10)
}

// ticketAge renders how long ago the ticket was opened.
func ticketAge(t tickets.Ticket) string {
	return t.CreatedAt.In(jakarta()).Format("02 Jan 15:04")
}

func ticketClaimLabel(t tickets.Ticket) string {
	if t.ClaimedByName != "" {
		return t.ClaimedByName
	}
	return "Belum diklaim"
}

func ticketLocationURL(t tickets.Ticket) string {
	if t.CustomerLocation == "" {
		return ""
	}
	return t.CustomerLocation
}

func ticketFeeLabel(t tickets.Ticket) string {
	if t.FeeAmount <= 0 {
		return ""
	}
	return rupiah(t.FeeAmount)
}

// unresolvedCount is shown in the queue header.
func unresolvedCount(stats tickets.Stats) int { return stats.Open + stats.InProgress }

func customerOptionLabel(c customers.Customer) string {
	label := c.Name + " (" + c.Code + ")"
	if c.Address != "" {
		label += " · " + c.Address
	}
	return label
}

func waStateLabel(state string) string {
	switch state {
	case "open":
		return "Tersambung"
	case "":
		return "Belum dicek"
	case "connecting":
		return "Menghubungkan"
	case "close":
		return "Terputus (perlu pindai QR)"
	default:
		return state
	}
}

func waStateTone(state string) string {
	switch state {
	case "open":
		return "success"
	case "close":
		return "danger"
	default:
		return "warning"
	}
}

// customerPickerJSON seeds the Alpine picker with a pre-selected customer.
func customerPickerJSON(c *customers.Customer) string {
	if c == nil {
		return "{}"
	}
	payload := map[string]any{
		"id": c.ID, "code": c.Code, "name": c.Name, "address": c.Address, "phone": c.Phone,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func waTargetLabel(mode string) string { return notify.TargetLabel(mode) }

// placeholderTooltip explains one placeholder (shown on hover).
func placeholderTooltip(ph notify.Placeholder) string {
	label := ph.Label
	if ph.Common {
		label += " (tersedia di semua template)"
	}
	return label
}

// placeholderExamples renders a short "key = contoh" line for a template.
func placeholderExamples(templateKey string) string {
	var parts []string
	for _, ph := range notify.PlaceholdersFor(templateKey) {
		parts = append(parts, ph.Key+" = "+ph.Example)
	}
	return strings.Join(parts, " · ")
}
func waStatusLabel(status string) string { return notify.StatusLabel(status) }
func waStatusTone(status string) string  { return notify.StatusTone(status) }

// waPlaceholderSample shows the placeholder syntax without templ parsing it as
// an expression in page text.
func waPlaceholderSample() string { return "{{" + "customer" + "}}" }
