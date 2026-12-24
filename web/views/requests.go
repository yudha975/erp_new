package views

import (
	"time"

	"axerp/internal/modules/hr"
	"axerp/internal/modules/requests"
)

// RequestsPageData is the employee self-service page.
type RequestsPageData struct {
	// EmployeeIncomplete is true when the record was auto-created on first
	// submission and HR has not filled in the position yet.
	EmployeeIncomplete bool
	Employee           hr.Employee
	HasEmployee        bool
	Balance            requests.Balance
	Mine               []requests.Request
	Flows              map[string][]string
}

// ApprovalsPageData is the approver inbox plus history.
type ApprovalsPageData struct {
	Inbox        []requests.Request
	History      []requests.Request
	Flows        map[string][]string
	StatusFilter string
	TypeFilter   string
}

// RequestDetailData is one request with its timeline.
type RequestDetailData struct {
	Detail    requests.Detail
	CanDecide bool
	CanCancel bool
}

func requestIcon(requestType string) string {
	switch requestType {
	case requests.TypeLeave:
		return "calendar-check"
	case requests.TypeClaim:
		return "receipt"
	case requests.TypeKasbon:
		return "banknote"
	default:
		return "clipboard-check"
	}
}

func flowLabel(levels []string) string {
	if len(levels) == 0 {
		return "Belum dikonfigurasi"
	}
	labels := make([]string, 0, len(levels))
	for _, level := range levels {
		labels = append(labels, requests.RoleLabel(level))
	}
	out := labels[0]
	for _, label := range labels[1:] {
		out += " → " + label
	}
	return out
}

func flowSteps(levels []string) string {
	if len(levels) == 0 {
		return "—"
	}
	return itoa(len(levels)) + " tahap · " + flowLabel(levels)
}

func amountLabel(amount *int64) string {
	if amount == nil {
		return "—"
	}
	return rupiah(*amount)
}

func requestDate(t time.Time) string { return dateLabel(t) }

func requestDateTime(t *time.Time) string {
	if t == nil {
		return "—"
	}
	return t.In(jakarta()).Format("02 Jan 2006 15:04")
}

func actionIcon(action string) string {
	switch action {
	case "approve":
		return "check-circle"
	case "reject":
		return "x-circle"
	case "cancel":
		return "x"
	default:
		return "clipboard-check"
	}
}

func actionTone(action string) string {
	switch action {
	case "approve":
		return "success"
	case "reject":
		return "danger"
	case "cancel":
		return "neutral"
	default:
		return "primary"
	}
}

func actionLabelID(action string) string {
	switch action {
	case "approve":
		return "Disetujui"
	case "reject":
		return "Ditolak"
	case "cancel":
		return "Dibatalkan"
	default:
		return "Diajukan"
	}
}

func currentApproverLabel(request requests.Request) string {
	if request.Status != "pending" || len(request.CurrentApprovers) == 0 {
		return "—"
	}
	return requests.RoleLabel(request.CurrentApprovers[0]) + " (tahap " + itoa(request.CurrentLevel) + ")"
}

// toneTextClass renders text in a status tone (chip colour without a background).
func toneTextClass(tone string) string {
	switch tone {
	case "success":
		return "text-success"
	case "warning":
		return "text-warning"
	case "danger":
		return "text-danger"
	case "primary":
		return "text-primary"
	default:
		return "text-ink-2"
	}
}

func balancePct(used, quota int) int {
	if quota <= 0 {
		return 0
	}
	pct := used * 100 / quota
	if pct > 100 {
		return 100
	}
	return pct
}

func balanceTone(used, quota int) string {
	switch {
	case used > quota:
		return "danger"
	case quota > 0 && used*100/quota >= 75:
		return "warning"
	default:
		return "success"
	}
}

// claim categories offered in the form (free text is still accepted server-side).
func claimCategories() []string {
	return []string{"Transport", "Konsumsi", "Operasional", "Material", "Lainnya"}
}

// ApprovalTypeSpec is one row of the approval-chain editor, always rendered with
// three level slots so a chain can be extended without a new UI.
type ApprovalTypeSpec struct {
	Type   string
	Label  string
	Levels []string
}

func approvalTypeSpecs(flows map[string][]string) []ApprovalTypeSpec {
	specs := []ApprovalTypeSpec{
		{Type: requests.TypeLeave, Label: "Cuti"},
		{Type: requests.TypeClaim, Label: "Klaim"},
		{Type: requests.TypeKasbon, Label: "Kasbon"},
	}
	for i := range specs {
		levels := make([]string, 3)
		for j := 0; j < 3 && j < len(flows[specs[i].Type]); j++ {
			levels[j] = flows[specs[i].Type][j]
		}
		specs[i].Levels = levels
	}
	return specs
}
