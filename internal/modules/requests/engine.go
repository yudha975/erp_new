package requests

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

// Notifier is the small slice of the notification service the engine needs, so
// requests never depends on the WhatsApp implementation.
type Notifier interface {
	Enqueue(ctx context.Context, tenantID int64, key string, vars map[string]string, actorID *int64) (int, error)
}

// DecisionOptions carries what the engine needs to apply side effects.
type DecisionOptions struct {
	// WorkDaysCSV limits leave marking to the employee's scheduled workdays.
	WorkDaysCSV string
}

// Approve moves a request one level forward, or closes it when the last level
// approves. Side effects (leave marked in attendance, kasbon schedule created)
// run in the same transaction as the decision.
func (s *Store) Approve(ctx context.Context, tenantID, requestID int64, actor ActorInfo, note string, opts DecisionOptions) (Detail, error) {
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		request, err := s.lockRequest(ctx, q, requestID)
		if err != nil {
			return err
		}
		if request.Status != "pending" {
			return ErrNotPending
		}
		if !eligible(actor.RoleCodes, request.Flow, request.CurrentLevel) {
			return ErrNotEligible
		}

		// The owner may approve directly at whatever level the request is sitting on
		// (client rule), so an owner action is always the final one: the request
		// closes and its side effects — leave marking, kasbon activation — run now
		// instead of waiting for a second owner approval at the last level.
		final := request.CurrentLevel >= len(request.Flow) || isOwner(actor.RoleCodes)
		if isOwner(actor.RoleCodes) && request.CurrentLevel < len(request.Flow) {
			note = overrideNote(note)
		}
		if err := s.recordAction(ctx, q, tenantID, request, actor, "approve", note); err != nil {
			return err
		}

		if !final {
			_, err := q.Exec(ctx, `
				UPDATE approval_requests SET current_level = current_level + 1 WHERE id = $1`, requestID)
			return err
		}

		if _, err := q.Exec(ctx, `
			UPDATE approval_requests SET status = 'approved', decided_at = now() WHERE id = $1`,
			requestID); err != nil {
			return err
		}

		switch request.Type {
		case TypeLeave:
			return s.applyLeave(ctx, q, tenantID, request, opts)
		case TypeKasbon:
			return s.activateKasbon(ctx, q, tenantID, request)
		case TypeClaim:
			return s.payClaim(ctx, q, tenantID, request, actor)
		default:
			return nil
		}
	})
	if err != nil {
		return Detail{}, err
	}

	detail, err := s.Detail(ctx, tenantID, requestID)
	if err != nil {
		return Detail{}, err
	}
	// Final decision: tell the requester what happened.
	s.notifyDecision(ctx, tenantID, detail, actor, note)

	return detail, nil
}

// Reject closes the request at the current level; a note is mandatory so the
// requester always knows why.
func (s *Store) Reject(ctx context.Context, tenantID, requestID int64, actor ActorInfo, note string) (Detail, error) {
	if strings.TrimSpace(note) == "" {
		return Detail{}, ErrNoteNeeded
	}

	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		request, err := s.lockRequest(ctx, q, requestID)
		if err != nil {
			return err
		}
		if request.Status != "pending" {
			return ErrNotPending
		}
		if !eligible(actor.RoleCodes, request.Flow, request.CurrentLevel) {
			return ErrNotEligible
		}
		if err := s.recordAction(ctx, q, tenantID, request, actor, "reject", note); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			UPDATE approval_requests SET status = 'rejected', decided_at = now() WHERE id = $1`,
			requestID); err != nil {
			return err
		}
		if request.Type == TypeKasbon {
			_, err := q.Exec(ctx, `
				UPDATE kasbons SET status = 'cancelled', updated_at = now()
				WHERE id = $1 AND status = 'pending'`, request.RefID)
			return err
		}
		return nil
	})
	if err != nil {
		return Detail{}, err
	}

	detail, err := s.Detail(ctx, tenantID, requestID)
	if err != nil {
		return Detail{}, err
	}
	s.notifyDecision(ctx, tenantID, detail, actor, note)
	return detail, nil
}

// Cancel lets the requester withdraw a request that is still pending.
func (s *Store) Cancel(ctx context.Context, tenantID, requestID int64, actor ActorInfo) (Detail, error) {
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		request, err := s.lockRequest(ctx, q, requestID)
		if err != nil {
			return err
		}
		if request.Status != "pending" {
			return ErrNotPending
		}
		if err := s.recordAction(ctx, q, tenantID, request, actor, "cancel", "Dibatalkan oleh pemohon"); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			UPDATE approval_requests SET status = 'cancelled', decided_at = now() WHERE id = $1`,
			requestID); err != nil {
			return err
		}
		if request.Type == TypeKasbon {
			_, err := q.Exec(ctx, `
				UPDATE kasbons SET status = 'cancelled', updated_at = now()
				WHERE id = $1 AND status = 'pending'`, request.RefID)
			return err
		}
		return nil
	})
	if err != nil {
		return Detail{}, err
	}
	return s.Detail(ctx, tenantID, requestID)
}

// payClaim reimburses an approved claim out of operational cash. Client decision: a
// claim is paid the day it is approved, so it no longer waits for a payroll run and
// never appears on a payslip.
func (s *Store) payClaim(ctx context.Context, q db.Querier, tenantID int64, request Request, actor ActorInfo) error {
	if s.PayClaimInTx == nil {
		return nil
	}

	var (
		employeeName string
		category     string
		description  string
		amount       int64
		alreadyPaid  *time.Time
	)
	err := q.QueryRow(ctx, `
		SELECT e.name, c.category, c.description, c.amount::bigint, c.paid_at
		FROM claims c JOIN employees e ON e.id = c.employee_id
		WHERE c.id = $1`, request.RefID).
		Scan(&employeeName, &category, &description, &amount, &alreadyPaid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// An approval can only complete once, but the guard keeps a reimbursement from
	// being booked twice even if a claim was stamped by some earlier path.
	if alreadyPaid != nil {
		return nil
	}

	paidAt := time.Now()
	cashID, err := s.PayClaimInTx(ctx, q, tenantID, ClaimPayment{
		ClaimID:      request.RefID,
		Amount:       amount,
		EmployeeName: employeeName,
		Description:  category + " — " + description,
		PaidAt:       paidAt,
	}, actor)
	if err != nil {
		return err
	}

	_, err = q.Exec(ctx, `
		UPDATE claims SET paid_at = $2, paid_by = $3, cash_transaction_id = NULLIF($4, 0)
		WHERE id = $1`, request.RefID, paidAt, actor.ID, cashID)
	return err
}

// ---------------------------------------------------------------- side effects

// applyLeave stamps the attendance rows for the approved range. Existing rows
// with a real clock-in are left alone — an approved leave never erases a day
// the employee actually worked.
func (s *Store) applyLeave(ctx context.Context, q db.Querier, tenantID int64, request Request, opts DecisionOptions) error {
	if s.MarkLeaveInTx == nil {
		return nil
	}

	var (
		leaveType  string
		start, end time.Time
	)
	if err := q.QueryRow(ctx, `
		SELECT leave_type, start_date, end_date FROM leave_requests WHERE id = $1`,
		request.RefID).Scan(&leaveType, &start, &end); err != nil {
		return err
	}

	status := "leave"
	if leaveType == "sick" {
		status = "sick"
	}

	for date := start; !date.After(end); date = date.AddDate(0, 0, 1) {
		if opts.WorkDaysCSV != "" && !IsWorkday(opts.WorkDaysCSV, date) {
			continue
		}
		if err := s.MarkLeaveInTx(ctx, q, tenantID, request.EmployeeID, date, status); err != nil {
			return err
		}
	}
	return nil
}

// activateKasbon generates the installment schedule for the agreed tenor.
func (s *Store) activateKasbon(ctx context.Context, q db.Querier, tenantID int64, request Request) error {
	var (
		principal   int64
		installment int64
		tenor       int
	)
	if err := q.QueryRow(ctx, `
		SELECT principal::bigint, installment_amount::bigint, tenor_months
		FROM kasbons WHERE id = $1`, request.RefID).Scan(&principal, &installment, &tenor); err != nil {
		return err
	}
	if tenor < 1 {
		tenor = 1
	}

	if _, err := q.Exec(ctx, `
		UPDATE kasbons SET status = 'active', remaining_amount = $2::numeric, updated_at = now()
		WHERE id = $1`, request.RefID, principal); err != nil {
		return err
	}

	// Schedule starts next month; the last installment absorbs rounding so the
	// sum of installments always equals the principal.
	start := time.Now()
	remaining := principal
	for i := 0; i < tenor; i++ {
		period := start.AddDate(0, i+1, 0).Format("2006-01")
		amount := installment
		if i == tenor-1 || amount > remaining {
			amount = remaining
		}
		if amount <= 0 {
			amount = remaining
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO kasbon_installments (tenant_id, kasbon_id, employee_id, period, amount)
			VALUES ($1, $2, $3, $4, $5::numeric)
			ON CONFLICT (kasbon_id, period) DO UPDATE SET amount = EXCLUDED.amount`,
			tenantID, request.RefID, request.EmployeeID, period, amount); err != nil {
			return err
		}
		remaining -= amount
		if remaining <= 0 {
			break
		}
	}
	return nil
}

// ---------------------------------------------------------------- internals

func (s *Store) lockRequest(ctx context.Context, q db.Querier, requestID int64) (Request, error) {
	request, err := scanRequest(q.QueryRow(ctx, requestSelect+` WHERE r.id = $1 FOR UPDATE OF r`, requestID))
	if err != nil {
		return Request{}, err
	}
	return request, nil
}

func (s *Store) recordAction(ctx context.Context, q db.Querier, tenantID int64, request Request, actor ActorInfo, action, note string) error {
	if _, err := q.Exec(ctx, `
		INSERT INTO approval_actions (tenant_id, request_id, level, actor_id, actor_name, actor_role, action, note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''))`,
		tenantID, request.ID, request.CurrentLevel, actor.ID, actor.Name, joinRoles(actor.RoleCodes), action, note); err != nil {
		return err
	}

	entry := audit.Entry{
		TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
		Action: "requests." + action, EntityType: request.Type, EntityID: strconv.FormatInt(request.ID, 10),
		Summary: fmt.Sprintf("%s: %s (%s)", actionLabel(action), request.Title, note),
		IP:      actor.IP, UserAgent: actor.UserAgent,
	}
	return audit.Record(ctx, q, entry)
}

// isOwner reports whether the actor holds the owner role. The owner sits outside
// the chain: they may approve at any level and the action closes the request.
func isOwner(roleCodes []string) bool {
	for _, role := range roleCodes {
		if role == "owner" {
			return true
		}
	}
	return false
}

// overrideNote records the shortcut in the approval trail, so a request closed
// without HR is obviously so when somebody reads the history later.
func overrideNote(note string) string {
	const marker = "Disetujui langsung oleh Owner (melewati tahap HR)"
	if strings.TrimSpace(note) == "" {
		return marker
	}
	return strings.TrimSpace(note) + " — " + marker
}

// eligible reports whether the actor may act on this level.
//
// The owner is accepted at any level by design (client rule): the owner may approve
// a submission directly at the first step without waiting for HR. The action is
// always written to the approval trail with the actor's role.
func eligible(roleCodes, flow []string, level int) bool {
	if level < 1 || level > len(flow) {
		return false
	}
	for _, role := range roleCodes {
		if role == "owner" || role == flow[level-1] {
			return true
		}
	}
	return false
}

func approversAt(flow []string, level int) []string {
	if level < 1 || level > len(flow) {
		return nil
	}
	return []string{flow[level-1]}
}

func joinRoles(roles []string) string { return strings.Join(roles, ",") }

func actionLabel(action string) string {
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

// IsWorkday checks an ISO weekday CSV (1=Mon … 7=Sun).
func IsWorkday(workDaysCSV string, date time.Time) bool {
	iso := int(date.Weekday())
	if iso == 0 {
		iso = 7
	}
	for _, part := range strings.Split(workDaysCSV, ",") {
		if strings.TrimSpace(part) == strconv.Itoa(iso) {
			return true
		}
	}
	return false
}

// CountLeaveDays counts the working days in a range using the employee's shift.
func CountLeaveDays(start, end time.Time, workDaysCSV string) int {
	if end.Before(start) {
		start, end = end, start
	}
	if workDaysCSV == "" {
		workDaysCSV = "1,2,3,4,5"
	}
	days := 0
	for date := start; !date.After(end); date = date.AddDate(0, 0, 1) {
		if IsWorkday(workDaysCSV, date) {
			days++
		}
	}
	if days == 0 { // e.g. a single-day weekend request still counts as one day
		days = 1
	}
	return days
}

// ---------------------------------------------------------------- labels

func TypeLabel(requestType string) string {
	switch requestType {
	case TypeLeave:
		return "Cuti"
	case TypeClaim:
		return "Klaim"
	case TypeKasbon:
		return "Kasbon"
	default:
		return requestType
	}
}

func TypeTone(requestType string) string {
	switch requestType {
	case TypeLeave:
		return "primary"
	case TypeClaim:
		return "success"
	case TypeKasbon:
		return "warning"
	default:
		return "neutral"
	}
}

func LeaveTypeLabel(leaveType string) string {
	switch leaveType {
	case "annual":
		return "Cuti tahunan"
	case "special":
		return "Cuti khusus"
	case "sick":
		return "Sakit"
	case "unpaid":
		return "Tanpa gaji"
	default:
		return leaveType
	}
}

func StatusLabel(status string) string {
	switch status {
	case "pending":
		return "Menunggu"
	case "approved":
		return "Disetujui"
	case "rejected":
		return "Ditolak"
	case "cancelled":
		return "Dibatalkan"
	default:
		return status
	}
}

func StatusTone(status string) string {
	switch status {
	case "pending":
		return "warning"
	case "approved":
		return "success"
	case "rejected":
		return "danger"
	default:
		return "neutral"
	}
}

func InstallmentStatusLabel(status string) string {
	switch status {
	case "scheduled":
		return "Terjadwal"
	case "deducted":
		return "Sudah dipotong"
	case "settled":
		return "Lunas"
	default:
		return status
	}
}

func KasbonStatusLabel(status string) string {
	switch status {
	case "pending":
		return "Menunggu persetujuan"
	case "active":
		return "Berjalan"
	case "settled":
		return "Lunas"
	case "cancelled":
		return "Dibatalkan"
	default:
		return status
	}
}

// RoleLabel renders a role code for the UI.
func RoleLabel(code string) string {
	switch code {
	case "owner":
		return "Owner / Superadmin"
	case "hr_admin":
		return "HR Admin"
	case "admin_cs":
		return "Admin / CS"
	case "technician":
		return "Teknisi"
	case "staff":
		return "Staff Biasa"
	case "freelance":
		return "Freelance"
	default:
		return code
	}
}

func formatRupiah(amount int64) string {
	digits := strconv.FormatInt(amount, 10)
	var out []byte
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, byte(r))
	}
	return "Rp " + string(out)
}

// submitDetail renders the type-specific line used in the submission message.
func submitDetail(detail Detail) string {
	switch {
	case detail.Leave != nil:
		return "Tanggal: " + detail.Leave.StartDate.Format("02 Jan 2006") + " s/d " +
			detail.Leave.EndDate.Format("02 Jan 2006") + " (" + strconv.Itoa(detail.Leave.Days) + " hari)\n" +
			"Alasan: " + detail.Leave.Reason
	case detail.Claim != nil:
		return "Nominal: " + formatRupiah(detail.Claim.Amount) + "\nKeterangan: " + detail.Claim.Description
	case detail.Kasbon != nil:
		return "Nominal: " + formatRupiah(detail.Kasbon.Principal) + " (" + strconv.Itoa(detail.Kasbon.TenorMonths) +
			" bulan × " + formatRupiah(detail.Kasbon.Installment) + ")\nTujuan: " + detail.Kasbon.Purpose
	default:
		return ""
	}
}

// noteText keeps an empty decision note readable in the message.
func noteText(note string) string {
	if strings.TrimSpace(note) == "" {
		return "(tanpa catatan)"
	}
	return note
}

// notifyDecision tells the requester (via the configured channel) whether the
// request was approved or rejected. Intermediate approvals stay silent — the
// requester hears once the chain finishes.
func (s *Store) notifyDecision(ctx context.Context, tenantID int64, detail Detail, actor ActorInfo, note string) {
	if s.Notify == nil {
		return
	}
	if detail.Request.Status != "approved" && detail.Request.Status != "rejected" {
		return
	}

	key := "request_approved"
	if detail.Request.Status == "rejected" {
		key = "request_rejected"
	}
	_, _ = s.Notify.Enqueue(ctx, tenantID, key, map[string]string{
		"title":    detail.Request.Title,
		"employee": detail.Request.EmployeeName,
		"approver": actor.Name,
		"note":     noteText(note),
		"type":     TypeLabel(detail.Request.Type),
	}, actor.ID)
}
