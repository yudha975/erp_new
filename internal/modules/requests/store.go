// Package requests owns the generic approval engine and the three request types
// it drives: leave (cuti), claims (klaim) and kasbon.
//
// The engine is intentionally type-agnostic: one approval_requests row carries
// the lifecycle, the approver chain is snapshotted at submit time, and typed
// tables carry the payload. Module callbacks (attendance marking, kasbon
// schedule generation) run inside the same transaction.
package requests

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/db"
)

var (
	ErrNotFound    = errors.New("requests: not found")
	ErrConflict    = errors.New("requests: conflict")
	ErrNotPending  = errors.New("requests: already decided")
	ErrNotEligible = errors.New("requests: you are not the approver for this step")
	ErrNoteNeeded  = errors.New("requests: a note is required to reject")
	ErrNoFlow      = errors.New("requests: no approval chain configured")
	ErrKasbonLimit = errors.New("requests: there is already an active kasbon")
)

const (
	TypeLeave  = "leave"
	TypeClaim  = "claim"
	TypeKasbon = "kasbon"
)

// ClaimPayment is what the claim-payout hook needs to book the reimbursement. It is
// expressed in this package's own terms so requests never imports the money modules.
type ClaimPayment struct {
	ClaimID      int64
	Amount       int64
	EmployeeName string
	Description  string
	PaidAt       time.Time
}

type Store struct {
	DB *db.DB

	// MarkLeaveInTx lets the engine stamp attendance inside the approval
	// transaction without the requests package depending on attendance.
	MarkLeaveInTx func(ctx context.Context, q db.Querier, tenantID, employeeID int64, date time.Time, status string) error

	// PayClaimInTx reimburses an approved claim from operational cash, returning the
	// cash transaction id so the claim can record the link. A claim is paid the day it
	// is approved (client decision), so approval is the moment the money moves.
	PayClaimInTx func(ctx context.Context, q db.Querier, tenantID int64, p ClaimPayment, actor ActorInfo) (int64, error)

	// Notify raises the WhatsApp notification on submission and decision. It is
	// optional so the engine stays usable in tests.
	Notify Notifier
}

type ActorInfo struct {
	ID        *int64
	Name      string
	RoleCodes []string
	IP        string
	UserAgent string
}

type Request struct {
	ID               int64
	Type             string
	RefID            int64
	EmployeeID       int64
	EmployeeName     string
	EmployeeNo       string
	DepartmentName   string
	RequestedBy      string
	Flow             []string
	CurrentLevel     int
	Status           string
	Title            string
	Amount           *int64
	SubmittedAt      time.Time
	DecidedAt        *time.Time
	CurrentApprovers []string
}

type Action struct {
	ID        int64
	Level     int
	ActorName string
	ActorRole string
	Action    string
	Note      string
	CreatedAt time.Time
}

type Installment struct {
	ID     int64
	Period string
	Amount int64
	Status string
}

type LeaveDetail struct {
	ID           int64
	LeaveType    string
	StartDate    time.Time
	EndDate      time.Time
	Days         int
	Reason       string
	AttachmentID *int64
}

type ClaimDetail struct {
	ID          int64
	Category    string
	Amount      int64
	ExpenseDate time.Time
	Description string
	ReceiptID   *int64
}

type KasbonDetail struct {
	ID           int64
	Principal    int64
	Installment  int64
	TenorMonths  int
	Purpose      string
	Remaining    int64
	Status       string
	Installments []Installment
}

type Detail struct {
	Request Request
	Actions []Action
	Leave   *LeaveDetail
	Claim   *ClaimDetail
	Kasbon  *KasbonDetail
}

type Balance struct {
	Quota     int
	Used      int
	Remaining int
}

type LeaveInput struct {
	LeaveType    string
	StartDate    time.Time
	EndDate      time.Time
	Days         int
	Reason       string
	AttachmentID *int64
}

type ClaimInput struct {
	Category    string
	Amount      int64
	ExpenseDate time.Time
	Description string
	ReceiptID   *int64
}

type KasbonInput struct {
	Principal   int64
	TenorMonths int
	Purpose     string
}

// ---------------------------------------------------------------- flows

// DefaultFlows is what a fresh tenant starts with: HR first, then Owner.
func DefaultFlows() map[string][]string {
	return map[string][]string{
		TypeLeave:  {"hr_admin", "owner"},
		TypeClaim:  {"hr_admin", "owner"},
		TypeKasbon: {"hr_admin", "owner"},
	}
}

func (s *Store) LoadFlows(ctx context.Context, tenantID int64) (map[string][]string, error) {
	out := DefaultFlows()
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT request_type, levels FROM approval_flows`)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var requestType string
			var levels []string
			if err := rows.Scan(&requestType, &levels); err != nil {
				return err
			}
			out[requestType] = levels
		}
		return rows.Err()
	})
	return out, err
}

// ApproverRoles are the only roles that may appear in an approval chain. The rule
// from the client: anybody may submit, but approval belongs to HR and the owner
// (the owner account is also the superadmin).
func ApproverRoles() []string { return []string{"hr_admin", "owner"} }

// ErrBadApprover is returned when a chain names a role that may not approve.
var ErrBadApprover = errors.New("requests: role tidak berwenang menyetujui")

// FinalApprover is the role that must close a request type, or "" when the chain
// may end anywhere.
//
// Client rule (30 Sep 2026): every submission — leave, claim and kasbon — ends with
// a Superadmin/Owner approval, so nothing is closed on HR's word alone. A type can
// be configured as owner-only, in which case HR is skipped entirely.
func FinalApprover(requestType string) string {
	return "owner"
}

// ValidateFlows rejects chains that name a non-approver role, that have no level at
// all, or that do not end with the required final approver — so a request can never
// be routed to somebody who cannot act on it.
func ValidateFlows(flows map[string][]string) error {
	for requestType, levels := range flows {
		if len(levels) == 0 {
			return fmt.Errorf("%w: %s belum punya tingkat persetujuan", ErrBadApprover, TypeLabel(requestType))
		}
		// Validate each level first, so the message names the real problem (an
		// unqualified role, or the owner not being last) before the summary check.
		for i, level := range levels {
			allowed := false
			for _, role := range ApproverRoles() {
				if role == level {
					allowed = true
					break
				}
			}
			if !allowed {
				return fmt.Errorf("%w: %s tidak boleh menyetujui %s (hanya HR, Superadmin, dan Owner)",
					ErrBadApprover, RoleLabel(level), TypeLabel(requestType))
			}
			// Owner is the final approval; putting it earlier would leave a level
			// after the owner, which can never be reached.
			if level == "owner" && i != len(levels)-1 {
				return fmt.Errorf("%w: pada %s, Owner harus menjadi tingkat terakhir",
					ErrBadApprover, TypeLabel(requestType))
			}
		}
		if want := FinalApprover(requestType); want != "" && levels[len(levels)-1] != want {
			return fmt.Errorf("%w: %s harus disetujui HR lebih dahulu, lalu %s sebagai persetujuan akhir",
				ErrBadApprover, TypeLabel(requestType), RoleLabel(want))
		}
	}
	return nil
}

func (s *Store) SaveFlows(ctx context.Context, tenantID int64, actor ActorInfo, flows map[string][]string) error {
	if err := ValidateFlows(flows); err != nil {
		return err
	}
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		for requestType, levels := range flows {
			if _, err := q.Exec(ctx, `
				INSERT INTO approval_flows (tenant_id, request_type, levels, updated_at)
				VALUES ($1, $2, $3, now())
				ON CONFLICT (tenant_id, request_type) DO UPDATE
				SET levels = EXCLUDED.levels, updated_at = now()`,
				tenantID, requestType, levels); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---------------------------------------------------------------- submit

func (s *Store) SubmitLeave(ctx context.Context, tenantID int64, actor ActorInfo, employeeID int64, in LeaveInput) (int64, error) {
	title := fmt.Sprintf("%s %s – %s (%d hari)",
		LeaveTypeLabel(in.LeaveType), in.StartDate.Format("02 Jan"), in.EndDate.Format("02 Jan"), in.Days)

	return s.submit(ctx, tenantID, actor, employeeID, TypeLeave, title, nil, func(q db.Querier) (int64, error) {
		var id int64
		err := q.QueryRow(ctx, `
			INSERT INTO leave_requests (tenant_id, employee_id, leave_type, start_date, end_date, days, reason, attachment_id)
			VALUES ($1, $2, $3, $4::date, $5::date, $6, $7, $8)
			RETURNING id`,
			tenantID, employeeID, in.LeaveType, in.StartDate.Format("2006-01-02"), in.EndDate.Format("2006-01-02"),
			in.Days, in.Reason, in.AttachmentID).Scan(&id)
		return id, err
	})
}

func (s *Store) SubmitClaim(ctx context.Context, tenantID int64, actor ActorInfo, employeeID int64, in ClaimInput) (int64, error) {
	title := fmt.Sprintf("Klaim %s %s", in.Category, formatRupiah(in.Amount))

	return s.submit(ctx, tenantID, actor, employeeID, TypeClaim, title, &in.Amount, func(q db.Querier) (int64, error) {
		var id int64
		err := q.QueryRow(ctx, `
			INSERT INTO claims (tenant_id, employee_id, category, amount, expense_date, description, receipt_id)
			VALUES ($1, $2, $3, $4::numeric, $5::date, $6, $7)
			RETURNING id`,
			tenantID, employeeID, in.Category, in.Amount, in.ExpenseDate.Format("2006-01-02"),
			in.Description, in.ReceiptID).Scan(&id)
		return id, err
	})
}

func (s *Store) SubmitKasbon(ctx context.Context, tenantID int64, actor ActorInfo, employeeID int64, in KasbonInput) (int64, error) {
	title := fmt.Sprintf("Kasbon %s (%d bulan)", formatRupiah(in.Principal), in.TenorMonths)
	installment := in.Principal / int64(in.TenorMonths)

	return s.submit(ctx, tenantID, actor, employeeID, TypeKasbon, title, &in.Principal, func(q db.Querier) (int64, error) {
		// One active kasbon at a time keeps payroll deduction unambiguous.
		var active int
		if err := q.QueryRow(ctx, `
			SELECT count(*) FROM kasbons WHERE employee_id = $1 AND status IN ('pending', 'active')`,
			employeeID).Scan(&active); err != nil {
			return 0, err
		}
		if active > 0 {
			return 0, ErrKasbonLimit
		}

		var id int64
		err := q.QueryRow(ctx, `
			INSERT INTO kasbons (tenant_id, employee_id, principal, tenor_months, installment_amount, purpose, remaining_amount)
			VALUES ($1, $2, $3::numeric, $4, $5::numeric, $6, 0)
			RETURNING id`,
			tenantID, employeeID, in.Principal, in.TenorMonths, installment, in.Purpose).Scan(&id)
		return id, err
	})
}

// submit runs the shared part: create the typed row, snapshot the flow, record
// the submit action and open the approval request — all in one transaction.
func (s *Store) submit(ctx context.Context, tenantID int64, actor ActorInfo, employeeID int64,
	requestType, title string, amount *int64, createTyped func(q db.Querier) (int64, error)) (int64, error) {

	requestID, err := db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		var flow []string
		if err := q.QueryRow(ctx, `
			SELECT coalesce(levels, '{}') FROM approval_flows WHERE request_type = $1`, requestType).Scan(&flow); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				flow = DefaultFlows()[requestType]
			} else {
				return 0, err
			}
		}
		if len(flow) == 0 {
			return 0, ErrNoFlow
		}

		refID, err := createTyped(q)
		if err != nil {
			return 0, err
		}

		var requestID int64
		if err := q.QueryRow(ctx, `
			INSERT INTO approval_requests
				(tenant_id, request_type, ref_id, employee_id, requested_by, flow_snapshot, current_level, status, title, amount)
			VALUES ($1, $2, $3, $4, $5, $6, 1, 'pending', $7, $8::numeric)
			RETURNING id`,
			tenantID, requestType, refID, employeeID, actor.ID, flow, title, amount).Scan(&requestID); err != nil {
			return 0, err
		}

		if _, err := q.Exec(ctx, `
			INSERT INTO approval_actions (tenant_id, request_id, level, actor_id, actor_name, actor_role, action, note)
			VALUES ($1, $2, 0, $3, $4, $5, 'submit', $6)`,
			tenantID, requestID, actor.ID, actor.Name, joinRoles(actor.RoleCodes), "Pengajuan dikirim"); err != nil {
			return 0, err
		}
		return requestID, nil
	})
	if err != nil {
		return 0, err
	}

	// Notification happens after the commit: a gateway problem must never roll
	// back a submitted request.
	if s.Notify != nil {
		if detail, detailErr := s.Detail(ctx, tenantID, requestID); detailErr == nil {
			_, _ = s.Notify.Enqueue(ctx, tenantID, "request_submitted", map[string]string{
				"type":     TypeLabel(detail.Request.Type),
				"title":    detail.Request.Title,
				"employee": detail.Request.EmployeeName,
				"detail":   submitDetail(detail),
				"level":    strconv.Itoa(detail.Request.CurrentLevel),
			}, actor.ID)
		}
	}
	return requestID, nil
}

// ---------------------------------------------------------------- read

const requestSelect = `
	SELECT r.id, r.request_type, r.ref_id, r.employee_id, e.name, e.employee_no, coalesce(d.name, ''),
	       coalesce(u.name, ''), r.flow_snapshot, r.current_level, r.status, r.title,
	       r.amount::bigint, r.submitted_at, r.decided_at
	FROM approval_requests r
	JOIN employees e ON e.id = r.employee_id
	LEFT JOIN departments d ON d.id = e.department_id
	LEFT JOIN users u ON u.id = r.requested_by`

func scanRequest(row pgx.Row) (Request, error) {
	var r Request
	err := row.Scan(&r.ID, &r.Type, &r.RefID, &r.EmployeeID, &r.EmployeeName, &r.EmployeeNo, &r.DepartmentName,
		&r.RequestedBy, &r.Flow, &r.CurrentLevel, &r.Status, &r.Title, &r.Amount, &r.SubmittedAt, &r.DecidedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Request{}, ErrNotFound
	}
	if err == nil {
		r.CurrentApprovers = approversAt(r.Flow, r.CurrentLevel)
	}
	return r, err
}

func (s *Store) ListMine(ctx context.Context, tenantID, employeeID int64) ([]Request, error) {
	return s.list(ctx, tenantID, `WHERE r.employee_id = $1 ORDER BY r.submitted_at DESC LIMIT 100`, employeeID)
}

// Inbox lists pending requests this actor may act on right now.
func (s *Store) Inbox(ctx context.Context, tenantID int64, roleCodes []string) ([]Request, error) {
	return s.list(ctx, tenantID, `
		WHERE r.status = 'pending'
		  AND (r.flow_snapshot[r.current_level] = ANY($1::text[]) OR 'owner' = ANY($1::text[]))
		ORDER BY r.submitted_at
		LIMIT 100`, roleCodes)
}

// ListAll is the HR history view.
func (s *Store) ListAll(ctx context.Context, tenantID int64, status, requestType string) ([]Request, error) {
	return s.list(ctx, tenantID, `
		WHERE ($1 = '' OR r.status = $1)
		  AND ($2 = '' OR r.request_type = $2)
		ORDER BY r.submitted_at DESC
		LIMIT 200`, status, requestType)
}

func (s *Store) list(ctx context.Context, tenantID int64, where string, args ...any) ([]Request, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Request, error) {
		rows, err := q.Query(ctx, requestSelect+" "+where, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Request
		for rows.Next() {
			r, err := scanRequest(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, rows.Err()
	})
}

// Detail loads a request with its payload and full timeline.
func (s *Store) Detail(ctx context.Context, tenantID, requestID int64) (Detail, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Detail, error) {
		detail := Detail{}
		request, err := scanRequest(q.QueryRow(ctx, requestSelect+` WHERE r.id = $1`, requestID))
		if err != nil {
			return Detail{}, err
		}
		detail.Request = request

		actions, err := q.Query(ctx, `
			SELECT id, level, actor_name, actor_role, action, coalesce(note, ''), created_at
			FROM approval_actions WHERE request_id = $1 ORDER BY id`, requestID)
		if err != nil {
			return Detail{}, err
		}
		defer actions.Close()
		for actions.Next() {
			var a Action
			if err := actions.Scan(&a.ID, &a.Level, &a.ActorName, &a.ActorRole, &a.Action, &a.Note, &a.CreatedAt); err != nil {
				return Detail{}, err
			}
			detail.Actions = append(detail.Actions, a)
		}
		if err := actions.Err(); err != nil {
			return Detail{}, err
		}

		switch request.Type {
		case TypeLeave:
			var l LeaveDetail
			if err := q.QueryRow(ctx, `
				SELECT id, leave_type, start_date, end_date, days, reason, attachment_id
				FROM leave_requests WHERE id = $1`, request.RefID).
				Scan(&l.ID, &l.LeaveType, &l.StartDate, &l.EndDate, &l.Days, &l.Reason, &l.AttachmentID); err != nil {
				return Detail{}, err
			}
			detail.Leave = &l

		case TypeClaim:
			var c ClaimDetail
			if err := q.QueryRow(ctx, `
				SELECT id, category, amount::bigint, expense_date, description, receipt_id
				FROM claims WHERE id = $1`, request.RefID).
				Scan(&c.ID, &c.Category, &c.Amount, &c.ExpenseDate, &c.Description, &c.ReceiptID); err != nil {
				return Detail{}, err
			}
			detail.Claim = &c

		case TypeKasbon:
			var k KasbonDetail
			if err := q.QueryRow(ctx, `
				SELECT id, principal::bigint, installment_amount::bigint, tenor_months, purpose,
				       remaining_amount::bigint, status
				FROM kasbons WHERE id = $1`, request.RefID).
				Scan(&k.ID, &k.Principal, &k.Installment, &k.TenorMonths, &k.Purpose, &k.Remaining, &k.Status); err != nil {
				return Detail{}, err
			}
			rows, err := q.Query(ctx, `
				SELECT id, period, amount::bigint, status FROM kasbon_installments
				WHERE kasbon_id = $1 ORDER BY period`, k.ID)
			if err != nil {
				return Detail{}, err
			}
			defer rows.Close()
			for rows.Next() {
				var inst Installment
				if err := rows.Scan(&inst.ID, &inst.Period, &inst.Amount, &inst.Status); err != nil {
					return Detail{}, err
				}
				k.Installments = append(k.Installments, inst)
			}
			if err := rows.Err(); err != nil {
				return Detail{}, err
			}
			detail.Kasbon = &k
		}

		return detail, nil
	})
}

// LeaveBalance reports the annual entitlement used this year.
func (s *Store) LeaveBalance(ctx context.Context, tenantID, employeeID int64, year int) (Balance, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Balance, error) {
		var b Balance
		if err := q.QueryRow(ctx, `
			SELECT coalesce(annual_leave_quota, 12) FROM employees WHERE id = $1`, employeeID).Scan(&b.Quota); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return b, ErrNotFound
			}
			return b, err
		}

		err := q.QueryRow(ctx, `
			SELECT coalesce(sum(l.days), 0)
			FROM leave_requests l
			JOIN approval_requests r ON r.request_type = 'leave' AND r.ref_id = l.id
			WHERE l.employee_id = $1
			  AND l.leave_type = 'annual'
			  AND r.status IN ('pending', 'approved')
			  AND extract(year FROM l.start_date) = $2`, employeeID, year).Scan(&b.Used)
		if err != nil {
			return b, err
		}
		b.Remaining = b.Quota - b.Used
		if b.Remaining < 0 {
			b.Remaining = 0
		}
		return b, nil
	})
}

// PendingCount is the approver badge count for an actor.
func (s *Store) PendingCount(ctx context.Context, tenantID int64, roleCodes []string) (int, error) {
	requests, err := s.Inbox(ctx, tenantID, roleCodes)
	if err != nil {
		return 0, err
	}
	return len(requests), nil
}
