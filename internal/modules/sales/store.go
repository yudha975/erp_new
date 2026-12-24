// Package sales owns sales orders and the work orders they convert into.
//
// The PRD flow lives here: an order is raised (for an existing or a not-yet
// registered customer), coverage is decided manually after a map check, and only
// a covered order converts into a work order. Conversion is idempotent: the
// order row is locked, and the unique index on sales_orders.wo_id plus the
// customer link make a second run a no-op instead of a duplicate.
package sales

import (
	"axerp/internal/modules/finance"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/modules/inventory"
	"axerp/internal/modules/notify"
	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

var (
	ErrNotFound         = errors.New("sales: not found")
	ErrConflict         = errors.New("sales: conflict")
	ErrNotCovered       = errors.New("sales: order belum berstatus tercover")
	ErrAlreadyConverted = errors.New("sales: order sudah dikonversi")
	ErrNotPending       = errors.New("sales: order sudah tidak aktif")
)

type Store struct {
	DB        *db.DB
	Notify    *notify.Service
	Inventory *inventory.Store
	// Ledger books a recorded customer payment into the operational cash book.
	Ledger finance.Ledger
}

func ledgerActor(a ActorInfo) finance.Actor {
	return finance.Actor{ID: a.ID, Name: a.Name}
}

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

type Order struct {
	ID               int64
	Number           string
	CustomerID       *int64
	CustomerName     string
	CustomerPhone    string
	CustomerAddress  string
	CustomerCode     string
	SharelocURL      string
	SharelocLat      *float64
	SharelocLng      *float64
	PackageID        *int64
	PackageName      string
	PaymentType      string
	DPAmount         int64
	TotalAmount      int64
	WithRegistration bool
	RegistrationFee  int64
	// Derived from payments of kind 'registration': never a stored flag.
	RegistrationPaid   int64
	RegistrationPaidAt *time.Time
	Status             string
	CoverageStatus     string
	CoverageNote       string
	CoverageCheckedBy  string
	CoverageCheckedAt  *time.Time
	TechnicianNote     string
	Notes              string
	WOID               *int64
	WONumber           string
	CreatedByName      string
	CreatedAt          time.Time
	ConvertedAt        *time.Time
	CancelledAt        *time.Time
	PaidAmount         int64
}

type OrderFilter struct {
	Search   string
	Status   string
	Coverage string
	// Offset is set by the pager; Limit stays a separate argument.
	Offset int
}

type Payment struct {
	ID         int64
	Kind       string
	Amount     int64
	PaidAt     time.Time
	Method     string
	Note       string
	ProofID    *int64
	RecordedBy string
	CreatedAt  time.Time
}

type OrderStats struct {
	Pending   int
	Aktif     int
	Prospek   int
	Cancelled int
	Uncovered int
}

type OrderInput struct {
	CustomerID      *int64
	CustomerName    string
	CustomerPhone   string
	CustomerAddress string
	SharelocURL     string
	SharelocLat     *float64
	SharelocLng     *float64
	PackageID       *int64
	PaymentType     string
	DPAmount        int64
	TotalAmount     int64
	// Registration: the client pays a signup fee up front, or they pay nothing.
	WithRegistration bool
	RegistrationFee  int64
	TechnicianNote   string
	Notes            string
	CoverageStatus   string
	CoverageNote     string
}

type PaymentInput struct {
	Kind    string
	Amount  int64
	PaidAt  time.Time
	Method  string
	Note    string
	ProofID *int64
}

// ---------------------------------------------------------------- labels

func StatusLabel(status string) string {
	switch status {
	case "pending":
		return "Pending"
	case "aktif":
		return "Aktif"
	case "prospek":
		return "Prospek"
	default:
		return "Cancelled"
	}
}

func StatusTone(status string) string {
	switch status {
	case "pending":
		return "warning"
	case "aktif":
		return "success"
	case "prospek":
		return "primary"
	default:
		return "neutral"
	}
}

func PaymentTypeLabel(paymentType string) string {
	switch paymentType {
	case "none":
		return "Tanpa pembayaran di muka"
	case "dp":
		return "DP + Pelunasan"
	case "tempo":
		return "Tempo"
	case "installment":
		return "Cicilan"
	default:
		return "Tunai"
	}
}

// PaymentKinds and PaymentTypes are the values a form may submit. They live next to
// the model (and are checked against the migrations by a test) because a list
// duplicated in a handler is exactly how a new value gets silently swallowed: twice
// in this milestone a value added to the database was rejected by the handler and
// quietly fell back to its default.
func PaymentKinds() []string {
	return []string{"registration", "dp", "installment", "settlement"}
}

func PaymentTypes() []string {
	return []string{"none", "dp", "tunai", "tempo", "installment"}
}

func PaymentKindLabel(kind string) string {
	switch kind {
	case "registration":
		return "Registrasi"
	case "installment":
		return "Cicilan"
	case "settlement":
		return "Pelunasan"
	default:
		return "DP"
	}
}

func MethodLabel(method string) string {
	switch method {
	case "cash":
		return "Tunai"
	case "other":
		return "Lainnya"
	default:
		return "Transfer"
	}
}

// The three states of the signup marker, used by the lists, the detail pages and
// the customer filter so they can never disagree with each other.
const (
	RegistrationNone   = "none"   // the client did not register
	RegistrationUnpaid = "unpaid" // registered, fee not settled yet
	RegistrationPaid   = "paid"   // registered and the fee is in
)

// RegistrationState answers "has this client paid the registration?" from the
// recorded payments: the signup fee is settled once registration payments cover it,
// and with no fee configured any recorded registration payment counts as proof.
func RegistrationState(withRegistration bool, paidAmount, fee int64) string {
	if !withRegistration {
		return RegistrationNone
	}
	if fee > 0 {
		if paidAmount >= fee {
			return RegistrationPaid
		}
		return RegistrationUnpaid
	}
	if paidAmount > 0 {
		return RegistrationPaid
	}
	return RegistrationUnpaid
}

// CustomerRegistrationState answers the same question at client level: a registered
// client counts as paid once nothing is outstanding — any order still carrying an
// unsettled signup fee keeps the client unpaid, whichever order the payment went to.
func CustomerRegistrationState(withRegistration bool, paidAmount int64, unpaidOrders int) string {
	if !withRegistration {
		return RegistrationNone
	}
	if unpaidOrders > 0 {
		return RegistrationUnpaid
	}
	if paidAmount > 0 {
		return RegistrationPaid
	}
	return RegistrationUnpaid
}

// RegistrationStateLabel is the wording shown to the user.
func RegistrationStateLabel(state string) string {
	switch state {
	case RegistrationPaid:
		return "Registrasi lunas"
	case RegistrationUnpaid:
		return "Registrasi belum dibayar"
	default:
		return "Tanpa registrasi"
	}
}

// RegistrationStateTone maps the state to a badge colour.
func RegistrationStateTone(state string) string {
	switch state {
	case RegistrationPaid:
		return "success"
	case RegistrationUnpaid:
		return "warning"
	default:
		return "neutral"
	}
}

// RegistrationLabel is the marker shown on orders and on the client record.
func RegistrationLabel(withRegistration bool) string {
	if withRegistration {
		return "Registrasi"
	}
	return "Tanpa registrasi"
}

// RegistrationCarry decides the client's marker when an order is converted.
//
// It is one-way: once a client has registered, a later order without a signup fee
// must not erase that fact. Clearing it is a deliberate edit on the customer form.
func RegistrationCarry(customerHas bool, orderHas bool) bool {
	return customerHas || orderHas
}

func CoverageLabel(status string) string {
	if status == "covered" {
		return "Tercover"
	}
	return "Belum tercover"
}

func CoverageTone(status string) string {
	if status == "covered" {
		return "success"
	}
	return "warning"
}

// CanConvert is the rule the UI and the engine both apply. A parked prospect is
// convertible once coverage is re-checked as covered, which is what makes the
// prospect branch recoverable rather than a dead end.
func CanConvert(o Order) bool {
	if o.WOID != nil {
		return false
	}
	if o.Status != "pending" && o.Status != "prospek" {
		return false
	}
	return o.CoverageStatus == "covered"
}

// ---------------------------------------------------------------- orders

const orderSelect = `
	SELECT o.id, o.number, o.customer_id, o.customer_name, coalesce(o.customer_phone, ''),
	       coalesce(o.customer_address, ''), coalesce(c.code, ''), coalesce(o.shareloc_url, ''),
	       o.shareloc_lat, o.shareloc_lng, o.package_id, coalesce(p.name, ''), o.payment_type,
	       o.dp_amount::bigint, o.total_amount::bigint, o.status, o.coverage_status,
	       coalesce(o.coverage_note, ''), coalesce(cc.name, ''), o.coverage_checked_at,
	       coalesce(o.technician_note, ''), coalesce(o.notes, ''),
	       o.wo_id, coalesce(w.number, ''), coalesce(u.name, 'Sistem'), o.created_at, o.converted_at, o.cancelled_at,
	       coalesce((SELECT sum(sp.amount) FROM so_payments sp WHERE sp.so_id = o.id), 0)::bigint,
	       o.with_registration, o.registration_fee::bigint,
	       coalesce((SELECT sum(sp.amount) FROM so_payments sp
	                 WHERE sp.so_id = o.id AND sp.kind = 'registration'), 0)::bigint,
	       (SELECT max(sp.paid_at)::timestamptz FROM so_payments sp
	        WHERE sp.so_id = o.id AND sp.kind = 'registration')
	FROM sales_orders o
	LEFT JOIN customers c ON c.id = o.customer_id
	LEFT JOIN packages p ON p.id = o.package_id
	LEFT JOIN users cc ON cc.id = o.coverage_checked_by
	LEFT JOIN work_orders w ON w.id = o.wo_id
	LEFT JOIN users u ON u.id = o.created_by`

func scanOrder(row pgx.Row) (Order, error) {
	var o Order
	err := row.Scan(&o.ID, &o.Number, &o.CustomerID, &o.CustomerName, &o.CustomerPhone, &o.CustomerAddress,
		&o.CustomerCode, &o.SharelocURL, &o.SharelocLat, &o.SharelocLng, &o.PackageID, &o.PackageName,
		&o.PaymentType, &o.DPAmount, &o.TotalAmount, &o.Status, &o.CoverageStatus, &o.CoverageNote,
		&o.CoverageCheckedBy, &o.CoverageCheckedAt, &o.TechnicianNote, &o.Notes, &o.WOID, &o.WONumber,
		&o.CreatedByName, &o.CreatedAt, &o.ConvertedAt, &o.CancelledAt, &o.PaidAmount,
		&o.WithRegistration, &o.RegistrationFee, &o.RegistrationPaid, &o.RegistrationPaidAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, ErrNotFound
	}
	return o, err
}

func (s *Store) ListOrders(ctx context.Context, tenantID int64, f OrderFilter, limit int) ([]Order, error) {
	if limit <= 0 {
		limit = 200
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Order, error) {
		rows, err := q.Query(ctx, orderSelect+`
		  WHERE 1 = 1
		  AND ($1 = '' OR lower(o.number) LIKE '%' || lower($1) || '%'
		       OR lower(o.customer_name) LIKE '%' || lower($1) || '%'
		       OR coalesce(o.customer_phone, '') LIKE '%' || $1 || '%'
		       OR lower(coalesce(o.customer_address, '')) LIKE '%' || lower($1) || '%')
		  AND ($2 = '' OR o.status = $2)
		  AND ($3 = '' OR o.coverage_status = $3)
		ORDER BY
		  CASE o.status WHEN 'pending' THEN 0 WHEN 'prospek' THEN 1 WHEN 'aktif' THEN 2 ELSE 3 END,
		  o.created_at DESC
		LIMIT $4 OFFSET $5`, f.Search, f.Status, f.Coverage, limit, f.Offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Order
		for rows.Next() {
			o, err := scanOrder(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, o)
		}
		return out, rows.Err()
	})
}

// CountOrders applies the same filter as ListOrders, so the pager's total always
// matches the rows the filter selects.
func (s *Store) CountOrders(ctx context.Context, tenantID int64, f OrderFilter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM sales_orders o
			WHERE ($1 = '' OR lower(o.number) LIKE '%' || lower($1) || '%'
			       OR lower(o.customer_name) LIKE '%' || lower($1) || '%'
			       OR coalesce(o.customer_phone, '') LIKE '%' || $1 || '%'
			       OR lower(coalesce(o.customer_address, '')) LIKE '%' || lower($1) || '%')
			  AND ($2 = '' OR o.status = $2)
			  AND ($3 = '' OR o.coverage_status = $3)`,
			f.Search, f.Status, f.Coverage).Scan(&total)
		return total, err
	})
}

func (s *Store) GetOrder(ctx context.Context, tenantID, id int64) (Order, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Order, error) {
		return scanOrder(q.QueryRow(ctx, orderSelect+` WHERE o.id = $1`, id))
	})
}

func (s *Store) OrderStats(ctx context.Context, tenantID int64) (OrderStats, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (OrderStats, error) {
		var st OrderStats
		err := q.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE status = 'pending'),
			       count(*) FILTER (WHERE status = 'aktif'),
			       count(*) FILTER (WHERE status = 'prospek'),
			       count(*) FILTER (WHERE status = 'cancelled'),
			       count(*) FILTER (WHERE status = 'pending' AND coverage_status = 'prospect')
			FROM sales_orders`).Scan(&st.Pending, &st.Aktif, &st.Prospek, &st.Cancelled, &st.Uncovered)
		return st, err
	})
}

func (s *Store) CreateOrder(ctx context.Context, tenantID int64, actor ActorInfo, in OrderInput) (int64, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		number, err := nextNumber(ctx, q, tenantID, "sales_order")
		if err != nil {
			return 0, err
		}

		var id int64
		if err := q.QueryRow(ctx, `
			INSERT INTO sales_orders (tenant_id, number, customer_id, customer_name, customer_phone,
			                          customer_address, shareloc_url, shareloc_lat, shareloc_lng,
			                          package_id, payment_type, dp_amount, total_amount, coverage_status,
			                          coverage_note, coverage_checked_by, coverage_checked_at, technician_note, notes,
			                          with_registration, registration_fee, created_by)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), $8, $9,
			        $10, $11, $12::numeric, $13::numeric, $14, NULLIF($15, ''), $16,
			        CASE WHEN $16::bigint IS NOT NULL THEN now() END, NULLIF($17, ''), NULLIF($18, ''),
			        $20, $21::numeric, $19)
			RETURNING id`,
			tenantID, number, in.CustomerID, in.CustomerName, in.CustomerPhone, in.CustomerAddress,
			in.SharelocURL, in.SharelocLat, in.SharelocLng, in.PackageID, in.PaymentType, in.DPAmount,
			in.TotalAmount, in.CoverageStatus, in.CoverageNote, actor.ID, in.TechnicianNote, in.Notes,
			actor.ID, in.WithRegistration, in.RegistrationFee).Scan(&id); err != nil {
			return 0, err
		}

		return id, audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "sls.order.create", EntityType: "sales_order", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Membuat sales order %s untuk %s", number, in.CustomerName),
			After:   map[string]any{"number": number, "customer": in.CustomerName, "payment_type": in.PaymentType, "coverage": in.CoverageStatus},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) UpdateOrder(ctx context.Context, tenantID, id int64, actor ActorInfo, in OrderInput) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		before, err := scanOrder(q.QueryRow(ctx, orderSelect+` WHERE o.id = $1`, id))
		if err != nil {
			return err
		}
		if before.Status == "aktif" || before.Status == "cancelled" {
			return ErrNotPending
		}

		coverageChanged := before.CoverageStatus != in.CoverageStatus
		if _, err := q.Exec(ctx, `
			UPDATE sales_orders
			SET customer_id = $2, customer_name = $3, customer_phone = NULLIF($4, ''),
			    customer_address = NULLIF($5, ''), shareloc_url = NULLIF($6, ''), shareloc_lat = $7, shareloc_lng = $8,
			    package_id = $9, payment_type = $10, dp_amount = $11::numeric, total_amount = $12::numeric,
			    coverage_status = $13, coverage_note = NULLIF($14, ''),
			    coverage_checked_by = CASE WHEN $15 THEN $16 ELSE coverage_checked_by END,
			    coverage_checked_at = CASE WHEN $15 THEN now() ELSE coverage_checked_at END,
			    technician_note = NULLIF($17, ''), notes = NULLIF($18, ''),
			    with_registration = $19, registration_fee = $20::numeric, updated_at = now()
			WHERE id = $1`,
			id, in.CustomerID, in.CustomerName, in.CustomerPhone, in.CustomerAddress, in.SharelocURL,
			in.SharelocLat, in.SharelocLng, in.PackageID, in.PaymentType, in.DPAmount, in.TotalAmount,
			in.CoverageStatus, in.CoverageNote, coverageChanged, actor.ID, in.TechnicianNote, in.Notes,
			in.WithRegistration, in.RegistrationFee); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "sls.order.update", EntityType: "sales_order", EntityID: fmt.Sprint(id),
			Summary: "Memperbarui sales order " + before.Number,
			Before:  map[string]any{"coverage": before.CoverageStatus, "payment_type": before.PaymentType},
			After:   map[string]any{"coverage": in.CoverageStatus, "payment_type": in.PaymentType},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// SetCoverage records the manual coverage decision (who and when included).
//
// This is also the way back for a parked prospect: when the network finally
// reaches them, re-checking the order as covered returns it to the installation
// queue and closes the matching lead as won. Without that, a prospect could
// never be converted and the data would have to be re-typed as a new order.
func (s *Store) SetCoverage(ctx context.Context, tenantID, id int64, actor ActorInfo, covered bool, note string) (revived bool, err error) {
	err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		before, err := scanOrder(q.QueryRow(ctx, orderSelect+` WHERE o.id = $1`, id))
		if err != nil {
			return err
		}

		coverage := "prospect"
		if covered {
			coverage = "covered"
		}
		revived = covered && before.Status == "prospek"

		if _, err := q.Exec(ctx, `
			UPDATE sales_orders
			SET coverage_status = $2, coverage_note = NULLIF($3, ''),
			    coverage_checked_by = $4, coverage_checked_at = now(),
			    status = CASE WHEN $5::boolean THEN 'pending' ELSE status END,
			    updated_at = now()
			WHERE id = $1`, id, coverage, note, actor.ID, revived); err != nil {
			return err
		}

		if revived {
			if err := closeProspect(ctx, q, tenantID, before.CustomerName, before.CustomerPhone,
				"Jaringan sudah tersedia — order dikembalikan ke antrean pemasangan."); err != nil {
				return err
			}
		}

		summary := fmt.Sprintf("Cek coverage %s: %s", before.Number, CoverageLabel(coverage))
		if revived {
			summary += " — prospek dikembalikan ke antrean"
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "sls.order.coverage", EntityType: "sales_order", EntityID: fmt.Sprint(id),
			Summary: summary,
			Before:  map[string]any{"coverage": before.CoverageStatus, "status": before.Status},
			After:   map[string]any{"coverage": coverage, "note": note, "revived": revived},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return revived, err
}

// closeProspect marks the lead matching this customer as won, so a covered
// prospect leaves the open list instead of lingering there. The phone match
// mirrors the de-duplication MarkProspect uses, and a missing phone on either
// side still matches on the name.
func closeProspect(ctx context.Context, q db.Querier, tenantID int64, name, phone, note string) error {
	_, err := q.Exec(ctx, `
		UPDATE prospects
		SET follow_up = 'deal', updated_at = now(),
		    notes = coalesce(notes, '') || CASE WHEN coalesce(notes, '') = '' THEN '' ELSE E'\n' END || $4
		WHERE tenant_id = $1
		  AND lower(name) = lower($2)
		  AND follow_up <> 'deal'
		  AND coalesce(phone, '') = coalesce(NULLIF($3, ''), coalesce(phone, ''))`,
		tenantID, name, phone, note)
	return err
}

// MarkProspect parks an uncovered order and records the lead for network
// expansion. Repeating it does not create a second prospect.
func (s *Store) MarkProspect(ctx context.Context, tenantID, id int64, actor ActorInfo, reason string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		order, err := scanOrder(q.QueryRow(ctx, orderSelect+` WHERE o.id = $1`, id))
		if err != nil {
			return err
		}
		if order.WOID != nil {
			return ErrAlreadyConverted
		}

		reasonText := strings.TrimSpace(reason)
		if reasonText == "" {
			reasonText = order.CoverageNote
		}

		var exists bool
		if err := q.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM prospects
				WHERE tenant_id = $1 AND lower(name) = lower($2)
				  AND coalesce(phone, '') = coalesce(NULLIF($3, ''), coalesce(phone, ''))
			)`, tenantID, order.CustomerName, order.CustomerPhone).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := q.Exec(ctx, `
				INSERT INTO prospects (tenant_id, name, phone, address, shareloc_url, shareloc_lat, shareloc_lng,
				                       reason, follow_up, created_by)
				VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), $6, $7, NULLIF($8, ''), 'baru', $9)`,
				tenantID, order.CustomerName, order.CustomerPhone, order.CustomerAddress,
				order.SharelocURL, order.SharelocLat, order.SharelocLng, reasonText, actor.ID); err != nil {
				return err
			}
		}

		if _, err := q.Exec(ctx, `
			UPDATE sales_orders
			SET status = 'prospek', coverage_status = 'prospect', coverage_note = NULLIF($2, ''),
			    coverage_checked_by = $3, coverage_checked_at = now(), updated_at = now()
			WHERE id = $1`, id, reasonText, actor.ID); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "sls.order.prospect", EntityType: "sales_order", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Menandai %s sebagai prospek: %s", order.Number, reasonText),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) CancelOrder(ctx context.Context, tenantID, id int64, actor ActorInfo, reason string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		order, err := scanOrder(q.QueryRow(ctx, orderSelect+` WHERE o.id = $1 FOR UPDATE OF o`, id))
		if err != nil {
			return err
		}
		if order.WOID != nil {
			return ErrAlreadyConverted
		}

		if _, err := q.Exec(ctx, `
			UPDATE sales_orders SET status = 'cancelled', cancelled_at = now(), updated_at = now(),
			       notes = coalesce(notes, '') || CASE WHEN coalesce(notes, '') = '' THEN '' ELSE E'\\n' END || $2
			WHERE id = $1`, id, "Dibatalkan: "+reason); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "sls.order.cancel", EntityType: "sales_order", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Membatalkan %s: %s", order.Number, reason),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ---------------------------------------------------------------- payments

func (s *Store) ListPayments(ctx context.Context, tenantID, soID int64) ([]Payment, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Payment, error) {
		rows, err := q.Query(ctx, `
			SELECT sp.id, sp.kind, sp.amount::bigint, sp.paid_at, sp.method, coalesce(sp.note, ''),
			       sp.proof_file_id, coalesce(u.name, 'Sistem'), sp.created_at
			FROM so_payments sp
			LEFT JOIN users u ON u.id = sp.recorded_by
			WHERE sp.so_id = $1
			ORDER BY sp.paid_at DESC, sp.id DESC`, soID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Payment
		for rows.Next() {
			var p Payment
			if err := rows.Scan(&p.ID, &p.Kind, &p.Amount, &p.PaidAt, &p.Method, &p.Note, &p.ProofID,
				&p.RecordedBy, &p.CreatedAt); err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, rows.Err()
	})
}

func (s *Store) AddPayment(ctx context.Context, tenantID, soID int64, actor ActorInfo, in PaymentInput) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		order, err := scanOrder(q.QueryRow(ctx, orderSelect+` WHERE o.id = $1`, soID))
		if err != nil {
			return err
		}
		if in.Amount <= 0 {
			return errors.New("nominal pembayaran harus lebih dari nol")
		}

		var paymentID int64
		if err := q.QueryRow(ctx, `
			INSERT INTO so_payments (tenant_id, so_id, kind, amount, paid_at, method, proof_file_id, note, recorded_by)
			VALUES ($1, $2, $3, $4::numeric, $5::date, $6, $7, NULLIF($8, ''), $9)
			RETURNING id`,
			tenantID, soID, in.Kind, in.Amount, in.PaidAt.Format("2006-01-02"), in.Method, in.ProofID,
			in.Note, actor.ID).Scan(&paymentID); err != nil {
			return err
		}

		// Customer money is company money: book it as cash in on the same
		// transaction, so the cash book is never behind the order.
		if s.Ledger != nil {
			if err := s.Ledger.PostSoPaymentInTx(ctx, q, tenantID, paymentID, in.Amount, in.PaidAt,
				order.CustomerName, ledgerActor(actor)); err != nil {
				return err
			}
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "sls.payment.create", EntityType: "sales_order", EntityID: fmt.Sprint(soID),
			Summary: fmt.Sprintf("Mencatat %s %s untuk %s", PaymentKindLabel(in.Kind), formatRupiah(in.Amount), order.Number),
			After:   map[string]any{"kind": in.Kind, "amount": in.Amount, "method": in.Method},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) DeletePayment(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		// Remove the money from the cash book first: a payment that no longer
		// exists must not keep an entry in the ledger.
		if s.Ledger != nil {
			if err := s.Ledger.VoidSoPaymentInTx(ctx, q, tenantID, id,
				"Pembayaran sales order dihapus"); err != nil {
				return err
			}
		}

		tag, err := q.Exec(ctx, `DELETE FROM so_payments WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ---------------------------------------------------------------- helpers

func nextNumber(ctx context.Context, q db.Querier, tenantID int64, code string) (string, error) {
	var (
		prefix  string
		padding int
		number  int64
	)
	err := q.QueryRow(ctx, `
		UPDATE number_sequences SET next_number = next_number + 1
		WHERE tenant_id = $1 AND code = $2
		RETURNING prefix, padding, next_number - 1`, tenantID, code).Scan(&prefix, &padding, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		fallback := "SO"
		if code == "work_order" {
			fallback = "WO"
		}
		if code == "customer" {
			fallback = "CUST"
		}
		if err := q.QueryRow(ctx, `SELECT count(*) + 1 FROM number_sequences`).Scan(&number); err != nil {
			return "", err
		}
		prefix, padding = fallback, 6
	} else if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%0*d", prefix, padding, number), nil
}

func formatRupiah(amount int64) string {
	digits := fmt.Sprintf("%d", amount)
	var out []byte
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, byte(r))
	}
	return "Rp " + string(out)
}

func mapConflict(err error) error {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) && pgErr.SQLState() == "23505" {
		return ErrConflict
	}
	return err
}
