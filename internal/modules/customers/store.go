// Package customers owns the customer database, internet packages, technical
// data (IP/PPPoE/coverage), prospects and CSV import staging.
package customers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

var (
	ErrNotFound = errors.New("customers: not found")
	ErrConflict = errors.New("customers: conflict")
	ErrInUse    = errors.New("customers: still in use")
	ErrNotEmpty = errors.New("customers: import cannot be applied")
)

type Store struct{ DB *db.DB }

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

type Customer struct {
	ID           int64
	Code         string
	Name         string
	Phone        string
	Email        string
	Address      string
	Village      string
	City         string
	PackageID    *int64
	PackageName  string
	Status       string
	SharelocURL  string
	SharelocLat  *float64
	SharelocLng  *float64
	HousePhotoID *int64
	InstalledAt  *time.Time
	Notes        string

	// WithRegistration marks a client who registered (set from the order at
	// conversion, editable on the customer form). RegistrationPaidAmount is derived
	// from their orders' registration payments, so the indicator cannot drift.
	WithRegistration       bool
	RegistrationPaidAmount int64
	RegistrationPaidAt     *time.Time
	// RegistrationUnpaidOrders counts this client's orders whose signup fee is not
	// settled yet, so the client indicator obeys the same rule as the order one.
	RegistrationUnpaidOrders int

	Coverage          string
	CoverageNote      string
	CoverageCheckedBy string
	CoverageCheckedAt *time.Time

	IP        string
	PPPoEUser string
	PPPoEPass string
	Router    string
	ModemSN   string
	ODPPort   string

	CreatedAt time.Time
	UpdatedAt time.Time
}

type CustomerInput struct {
	Code        string
	Name        string
	Phone       string
	Email       string
	Address     string
	Village     string
	City        string
	PackageID   *int64
	Status      string
	SharelocURL string
	SharelocLat *float64
	SharelocLng *float64
	InstalledAt string
	Notes       string
	// WithRegistration is the client's signup-fee marker, editable by hand.
	WithRegistration bool
}

type TechnicalInput struct {
	IP           string
	PPPoEUser    string
	PPPoEPass    string
	Router       string
	ModemSN      string
	ODPPort      string
	Coverage     string
	CoverageNote string
	HousePhotoID *int64
}

type CustomerFilter struct {
	Search    string
	Status    string
	PackageID int64
	Coverage  string
	// Registration filters by the marker: "" (all), "yes" or "no".
	Registration string
	// RegistrationPaid filters by whether the signup fee is settled: "" (all),
	// "yes" or "no".
	RegistrationPaid string
}

type Stats struct {
	Total    int
	Aktif    int
	Suspend  int
	Berhenti int
	Covered  int
	Prospect int
}

type Package struct {
	ID           int64
	Name         string
	SpeedMbps    *int
	MonthlyPrice int64
	Notes        string
	Active       bool
	Customers    int
}

type Prospect struct {
	ID          int64
	Name        string
	Phone       string
	Address     string
	SharelocURL string
	Reason      string
	FollowUp    string
	Notes       string
	CreatedAt   time.Time
}

type ImportBatch struct {
	ID        int64
	Filename  string
	Status    string
	Rows      []ImportRow
	Total     int
	Valid     int
	Errors    int
	CreatedBy string
	CreatedAt time.Time
	AppliedAt *time.Time
}

// StatusLabel renders a customer status in Indonesian.
func StatusLabel(status string) string {
	switch status {
	case "aktif":
		return "Aktif"
	case "suspend":
		return "Suspend"
	case "berhenti":
		return "Berhenti"
	default:
		return status
	}
}

func StatusTone(status string) string {
	switch status {
	case "aktif":
		return "success"
	case "suspend":
		return "danger"
	default:
		return "neutral"
	}
}

func CoverageLabel(coverage string) string {
	if coverage == "covered" {
		return "Tercover"
	}
	return "Prospek"
}

func CoverageTone(coverage string) string {
	if coverage == "covered" {
		return "success"
	}
	return "warning"
}

func FollowUpLabel(value string) string {
	switch value {
	case "baru":
		return "Baru"
	case "dihubungi":
		return "Sudah dihubungi"
	case "tertarik":
		return "Tertarik"
	case "batal":
		return "Batal"
	case "deal":
		return "Deal"
	default:
		return value
	}
}

// FollowUpTone keeps the badge colour next to the wording it belongs to.
func FollowUpTone(value string) string {
	switch value {
	case "deal":
		return "success"
	case "batal":
		return "neutral"
	case "tertarik":
		return "primary"
	default:
		return "warning"
	}
}

// ---------------------------------------------------------------- customers

const customerSelect = `
	SELECT c.id, c.code, c.name, coalesce(c.phone, ''), coalesce(c.email, ''), coalesce(c.address, ''),
	       coalesce(c.village, ''), coalesce(c.city, ''), c.package_id, coalesce(p.name, ''), c.status,
	       coalesce(c.shareloc_url, ''), c.shareloc_lat, c.shareloc_lng, c.house_photo_id, c.installed_at,
	       coalesce(c.notes, ''),
	       coalesce(t.coverage_status, 'covered'), coalesce(t.coverage_note, ''),
	       coalesce(u.name, ''), t.coverage_checked_at,
	       coalesce(t.ip_address, ''), coalesce(t.pppoe_user, ''), coalesce(t.pppoe_pass, ''),
	       coalesce(t.router, ''), coalesce(t.modem_sn, ''), coalesce(t.odp_port, ''),
	       c.created_at, c.updated_at, c.with_registration,
	       coalesce((SELECT sum(sp.amount) FROM so_payments sp
	                 JOIN sales_orders so ON so.id = sp.so_id
	                 WHERE so.customer_id = c.id AND sp.kind = 'registration'), 0)::bigint,
	       (SELECT max(sp.paid_at)::timestamptz FROM so_payments sp
	        JOIN sales_orders so ON so.id = sp.so_id
	        WHERE so.customer_id = c.id AND sp.kind = 'registration'),
	       (SELECT count(*) FROM sales_orders so
	        WHERE so.customer_id = c.id AND so.with_registration AND so.status <> 'cancelled'
	          AND so.registration_fee > coalesce((SELECT sum(sp.amount) FROM so_payments sp
	                                              WHERE sp.so_id = so.id AND sp.kind = 'registration'), 0))::int
	FROM customers c
	LEFT JOIN packages p ON p.id = c.package_id
	LEFT JOIN customer_technical t ON t.customer_id = c.id
	LEFT JOIN users u ON u.id = t.coverage_checked_by
	WHERE c.deleted_at IS NULL`

func scanCustomer(row pgx.Row) (Customer, error) {
	var c Customer
	err := row.Scan(&c.ID, &c.Code, &c.Name, &c.Phone, &c.Email, &c.Address, &c.Village, &c.City,
		&c.PackageID, &c.PackageName, &c.Status, &c.SharelocURL, &c.SharelocLat, &c.SharelocLng,
		&c.HousePhotoID, &c.InstalledAt, &c.Notes,
		&c.Coverage, &c.CoverageNote, &c.CoverageCheckedBy, &c.CoverageCheckedAt,
		&c.IP, &c.PPPoEUser, &c.PPPoEPass, &c.Router, &c.ModemSN, &c.ODPPort,
		&c.CreatedAt, &c.UpdatedAt, &c.WithRegistration,
		&c.RegistrationPaidAmount, &c.RegistrationPaidAt, &c.RegistrationUnpaidOrders)
	if errors.Is(err, pgx.ErrNoRows) {
		return Customer{}, ErrNotFound
	}
	return c, err
}

// customerFilterWhere is the single predicate behind the directory list, its count
// and the CSV export, so a filter can never end up applied to only one of them.
// It expects $1 search, $2 status, $3 package, $4 coverage, $5 registration marker,
// $6 registration paid — see customerFilterArgs.
const customerFilterWhere = `
  AND ($1 = '' OR lower(c.name) LIKE '%' || lower($1) || '%'
       OR lower(c.code) LIKE '%' || lower($1) || '%'
       OR coalesce(c.phone, '') LIKE '%' || $1 || '%'
       OR lower(coalesce(c.address, '')) LIKE '%' || lower($1) || '%')
  AND ($2 = '' OR c.status = $2)
  AND ($3 = 0 OR c.package_id = $3)
  AND ($4 = '' OR coalesce(t.coverage_status, 'covered') = $4)
  AND ($5 = '' OR c.with_registration = ($5 = 'yes'))
  -- "paid" means a registration payment exists and nothing is outstanding,
  -- matching the indicator shown on the customer row.
  AND ($6 = '' OR (
        EXISTS (SELECT 1 FROM so_payments sp JOIN sales_orders so ON so.id = sp.so_id
                WHERE so.customer_id = c.id AND sp.kind = 'registration')
        AND NOT EXISTS (SELECT 1 FROM sales_orders so
                        WHERE so.customer_id = c.id AND so.with_registration
                          AND so.status <> 'cancelled'
                          AND so.registration_fee > coalesce((SELECT sum(sp.amount) FROM so_payments sp
                                                              WHERE sp.so_id = so.id AND sp.kind = 'registration'), 0))
      ) = ($6 = 'yes'))`

// customerFilterArgs keeps the argument order in step with customerFilterWhere.
func customerFilterArgs(f CustomerFilter) []any {
	return []any{f.Search, f.Status, f.PackageID, f.Coverage, f.Registration, f.RegistrationPaid}
}

func (s *Store) ListCustomers(ctx context.Context, tenantID int64, f CustomerFilter, limit, offset int) ([]Customer, error) {
	if limit <= 0 {
		limit = 50
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Customer, error) {
		rows, err := q.Query(ctx, customerSelect+customerFilterWhere+`
		ORDER BY c.name
		LIMIT $7 OFFSET $8`,
			append(customerFilterArgs(f), limit, offset)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Customer
		for rows.Next() {
			c, err := scanCustomer(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}

// ListAllCustomers returns every row matching the filter. It backs the CSV export,
// where a page limit would silently truncate the file.
func (s *Store) ListAllCustomers(ctx context.Context, tenantID int64, f CustomerFilter) ([]Customer, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Customer, error) {
		rows, err := q.Query(ctx, customerSelect+customerFilterWhere+` ORDER BY c.name`,
			customerFilterArgs(f)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Customer
		for rows.Next() {
			c, err := scanCustomer(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}

func (s *Store) CountCustomers(ctx context.Context, tenantID int64, f CustomerFilter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*)
			FROM customers c
			LEFT JOIN customer_technical t ON t.customer_id = c.id
			WHERE c.deleted_at IS NULL`+customerFilterWhere,
			customerFilterArgs(f)...).Scan(&total)
		return total, err
	})
}

func (s *Store) Stats(ctx context.Context, tenantID int64) (Stats, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Stats, error) {
		var st Stats
		err := q.QueryRow(ctx, `
			SELECT count(*),
			       count(*) FILTER (WHERE c.status = 'aktif'),
			       count(*) FILTER (WHERE c.status = 'suspend'),
			       count(*) FILTER (WHERE c.status = 'berhenti'),
			       count(*) FILTER (WHERE coalesce(t.coverage_status, 'covered') = 'covered'),
			       count(*) FILTER (WHERE t.coverage_status = 'prospect')
			FROM customers c
			LEFT JOIN customer_technical t ON t.customer_id = c.id
			WHERE c.deleted_at IS NULL`).
			Scan(&st.Total, &st.Aktif, &st.Suspend, &st.Berhenti, &st.Covered, &st.Prospect)
		return st, err
	})
}

func (s *Store) GetCustomer(ctx context.Context, tenantID, id int64) (Customer, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Customer, error) {
		return scanCustomer(q.QueryRow(ctx, customerSelect+` AND c.id = $1`, id))
	})
}

// SearchCustomers backs the autocomplete used by ticketing and sales orders.
func (s *Store) SearchCustomers(ctx context.Context, tenantID int64, term string, limit int) ([]Customer, error) {
	if limit <= 0 || limit > 25 {
		limit = 10
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Customer, error) {
		rows, err := q.Query(ctx, customerSelect+`
		  AND ($1 = '' OR lower(c.name) LIKE '%' || lower($1) || '%'
		       OR lower(c.code) LIKE '%' || lower($1) || '%'
		       OR coalesce(c.phone, '') LIKE '%' || $1 || '%'
		       OR lower(coalesce(c.address, '')) LIKE '%' || lower($1) || '%')
		ORDER BY c.name
		LIMIT $2`, term, limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Customer
		for rows.Next() {
			c, err := scanCustomer(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}

func (s *Store) CreateCustomer(ctx context.Context, tenantID int64, actor ActorInfo, in CustomerInput, tech TechnicalInput) (int64, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		code := strings.ToUpper(strings.TrimSpace(in.Code))
		if code == "" {
			generated, err := nextCustomerCode(ctx, q, tenantID)
			if err != nil {
				return 0, err
			}
			code = generated
		}

		var id int64
		if err := q.QueryRow(ctx, `
			INSERT INTO customers (tenant_id, code, name, phone, email, address, village, city,
			                       package_id, status, shareloc_url, shareloc_lat, shareloc_lng,
			                       installed_at, notes, with_registration, created_by)
			VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''),
			        $9, $10, NULLIF($11, ''), $12, $13,
			        NULLIF($14, '')::date, NULLIF($15, ''), $17, $16)
			RETURNING id`,
			tenantID, code, in.Name, in.Phone, in.Email, in.Address, in.Village, in.City,
			in.PackageID, in.Status, in.SharelocURL, in.SharelocLat, in.SharelocLng,
			in.InstalledAt, in.Notes, actor.ID, in.WithRegistration).Scan(&id); err != nil {
			return 0, mapConflict(err)
		}

		if err := upsertTechnical(ctx, q, tenantID, id, actor, tech); err != nil {
			return 0, err
		}

		return id, audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "crm.customer.create", EntityType: "customer", EntityID: fmt.Sprint(id),
			Summary: "Menambah pelanggan " + in.Name + " (" + code + ")",
			After:   map[string]any{"code": code, "name": in.Name, "status": in.Status, "coverage": tech.Coverage},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) UpdateCustomer(ctx context.Context, tenantID, id int64, actor ActorInfo, in CustomerInput, tech TechnicalInput) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		before, err := scanCustomer(q.QueryRow(ctx, customerSelect+` AND c.id = $1`, id))
		if err != nil {
			return err
		}

		tag, err := q.Exec(ctx, `
			UPDATE customers
			SET name = $2, phone = NULLIF($3, ''), email = NULLIF($4, ''), address = NULLIF($5, ''),
			    village = NULLIF($6, ''), city = NULLIF($7, ''), package_id = $8, status = $9,
			    shareloc_url = NULLIF($10, ''), shareloc_lat = $11, shareloc_lng = $12,
			    installed_at = NULLIF($13, '')::date, notes = NULLIF($14, ''),
			    with_registration = $15, updated_at = now()
			WHERE id = $1 AND deleted_at IS NULL`,
			id, in.Name, in.Phone, in.Email, in.Address, in.Village, in.City, in.PackageID, in.Status,
			in.SharelocURL, in.SharelocLat, in.SharelocLng, in.InstalledAt, in.Notes, in.WithRegistration)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}

		if err := upsertTechnical(ctx, q, tenantID, id, actor, tech); err != nil {
			return err
		}

		after := before
		after.Name, after.Status, after.Coverage = in.Name, in.Status, tech.Coverage

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "crm.customer.update", EntityType: "customer", EntityID: fmt.Sprint(id),
			Summary: "Memperbarui pelanggan " + in.Name,
			Before:  map[string]any{"name": before.Name, "status": before.Status, "coverage": before.Coverage, "package_id": before.PackageID},
			After:   map[string]any{"name": in.Name, "status": in.Status, "coverage": tech.Coverage, "package_id": in.PackageID},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// upsertTechnical writes the technical row, stamping who decided the coverage
// whenever that decision changes.
func upsertTechnical(ctx context.Context, q db.Querier, tenantID, customerID int64, actor ActorInfo, tech TechnicalInput) error {
	coverage := tech.Coverage
	if coverage == "" {
		coverage = "covered"
	}

	var previous string
	err := q.QueryRow(ctx, `SELECT coverage_status FROM customer_technical WHERE customer_id = $1`, customerID).Scan(&previous)
	changed := err != nil || previous != coverage

	if _, err := q.Exec(ctx, `
		INSERT INTO customer_technical (customer_id, tenant_id, ip_address, pppoe_user, pppoe_pass, router,
		                                modem_sn, odp_port, coverage_status, coverage_note,
		                                coverage_checked_by, coverage_checked_at)
		VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''),
		        NULLIF($7, ''), NULLIF($8, ''), $9, NULLIF($10, ''), $11, CASE WHEN $12 THEN now() ELSE NULL END)
		ON CONFLICT (customer_id) DO UPDATE
		SET ip_address = EXCLUDED.ip_address, pppoe_user = EXCLUDED.pppoe_user,
		    pppoe_pass = EXCLUDED.pppoe_pass, router = EXCLUDED.router, modem_sn = EXCLUDED.modem_sn,
		    odp_port = EXCLUDED.odp_port, coverage_status = EXCLUDED.coverage_status,
		    coverage_note = EXCLUDED.coverage_note,
		    coverage_checked_by = CASE WHEN $12 THEN $11 ELSE customer_technical.coverage_checked_by END,
		    coverage_checked_at = CASE WHEN $12 THEN now() ELSE customer_technical.coverage_checked_at END,
		    updated_at = now()`,
		customerID, tenantID, tech.IP, tech.PPPoEUser, tech.PPPoEPass, tech.Router,
		tech.ModemSN, tech.ODPPort, coverage, tech.CoverageNote, actor.ID, changed); err != nil {
		return err
	}

	if tech.HousePhotoID != nil {
		if _, err := q.Exec(ctx, `UPDATE customers SET house_photo_id = $2 WHERE id = $1`,
			customerID, *tech.HousePhotoID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ArchiveCustomer(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `
			UPDATE customers SET deleted_at = now(), updated_at = now() WHERE id = $1 AND deleted_at IS NULL`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "crm.customer.archive", EntityType: "customer", EntityID: fmt.Sprint(id),
			Summary: "Mengarsipkan pelanggan", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ---------------------------------------------------------------- packages

func (s *Store) ListPackages(ctx context.Context, tenantID int64) ([]Package, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Package, error) {
		rows, err := q.Query(ctx, `
			SELECT p.id, p.name, p.speed_mbps, p.monthly_price::bigint, coalesce(p.notes, ''), p.active,
			       (SELECT count(*) FROM customers c WHERE c.package_id = p.id AND c.deleted_at IS NULL)
			FROM packages p ORDER BY p.speed_mbps NULLS LAST, p.name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Package
		for rows.Next() {
			var p Package
			if err := rows.Scan(&p.ID, &p.Name, &p.SpeedMbps, &p.MonthlyPrice, &p.Notes, &p.Active, &p.Customers); err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, rows.Err()
	})
}

func (s *Store) SavePackage(ctx context.Context, tenantID int64, actor ActorInfo, p Package) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var speed *int
		if p.SpeedMbps != nil && *p.SpeedMbps > 0 {
			speed = p.SpeedMbps
		}

		if p.ID == 0 {
			if err := q.QueryRow(ctx, `
				INSERT INTO packages (tenant_id, name, speed_mbps, monthly_price, notes, active)
				VALUES ($1, $2, $3, $4::numeric, NULLIF($5, ''), $6)
				RETURNING id`, tenantID, p.Name, speed, p.MonthlyPrice, p.Notes, p.Active).Scan(&p.ID); err != nil {
				return mapConflict(err)
			}
			return audit.Record(ctx, q, audit.Entry{
				TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
				Action: "crm.package.create", EntityType: "package", EntityID: fmt.Sprint(p.ID),
				Summary: "Menambah paket " + p.Name, IP: actor.IP, UserAgent: actor.UserAgent,
			})
		}

		tag, err := q.Exec(ctx, `
			UPDATE packages SET name = $2, speed_mbps = $3, monthly_price = $4::numeric,
			                    notes = NULLIF($5, ''), active = $6, updated_at = now()
			WHERE id = $1`, p.ID, p.Name, speed, p.MonthlyPrice, p.Notes, p.Active)
		if err != nil {
			return mapConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "crm.package.update", EntityType: "package", EntityID: fmt.Sprint(p.ID),
			Summary: "Memperbarui paket " + p.Name, IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) DeletePackage(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var inUse int
		if err := q.QueryRow(ctx, `
			SELECT count(*) FROM customers WHERE package_id = $1 AND deleted_at IS NULL`, id).Scan(&inUse); err != nil {
			return err
		}
		if inUse > 0 {
			return fmt.Errorf("%w: paket dipakai %d pelanggan", ErrInUse, inUse)
		}
		tag, err := q.Exec(ctx, `DELETE FROM packages WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "crm.package.delete", EntityType: "package", EntityID: fmt.Sprint(id),
			Summary: "Menghapus paket", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// FindPackageByName resolves an imported package name (case-insensitive).
func (s *Store) FindPackageByName(ctx context.Context, tenantID int64, name string) (*int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (*int64, error) {
		var id int64
		err := q.QueryRow(ctx, `SELECT id FROM packages WHERE lower(name) = lower($1)`, name).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &id, nil
	})
}

// ---------------------------------------------------------------- prospects

func (s *Store) ListProspects(ctx context.Context, tenantID int64) ([]Prospect, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Prospect, error) {
		rows, err := q.Query(ctx, `
			SELECT id, name, coalesce(phone, ''), coalesce(address, ''), coalesce(shareloc_url, ''),
			       coalesce(reason, ''), follow_up, coalesce(notes, ''), created_at
			FROM prospects ORDER BY (follow_up = 'deal'), created_at DESC`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Prospect
		for rows.Next() {
			var p Prospect
			if err := rows.Scan(&p.ID, &p.Name, &p.Phone, &p.Address, &p.SharelocURL, &p.Reason,
				&p.FollowUp, &p.Notes, &p.CreatedAt); err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveProspect(ctx context.Context, tenantID int64, actor ActorInfo, p Prospect) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if p.ID == 0 {
			if err := q.QueryRow(ctx, `
				INSERT INTO prospects (tenant_id, name, phone, address, shareloc_url, reason, follow_up, notes, created_by)
				VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''), $7, NULLIF($8, ''), $9)
				RETURNING id`,
				tenantID, p.Name, p.Phone, p.Address, p.SharelocURL, p.Reason, p.FollowUp, p.Notes, actor.ID).
				Scan(&p.ID); err != nil {
				return err
			}
			return audit.Record(ctx, q, audit.Entry{
				TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
				Action: "crm.prospect.create", EntityType: "prospect", EntityID: fmt.Sprint(p.ID),
				Summary: "Menambah prospek " + p.Name, IP: actor.IP, UserAgent: actor.UserAgent,
			})
		}

		tag, err := q.Exec(ctx, `
			UPDATE prospects SET name = $2, phone = NULLIF($3, ''), address = NULLIF($4, ''),
			                     shareloc_url = NULLIF($5, ''), reason = NULLIF($6, ''), follow_up = $7,
			                     notes = NULLIF($8, ''), updated_at = now()
			WHERE id = $1`, p.ID, p.Name, p.Phone, p.Address, p.SharelocURL, p.Reason, p.FollowUp, p.Notes)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) DeleteProspect(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `DELETE FROM prospects WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ---------------------------------------------------------------- imports

func (s *Store) CreateImport(ctx context.Context, tenantID int64, actor ActorInfo, filename string, rows []ImportRow) (int64, error) {
	valid, invalid := 0, 0
	for _, row := range rows {
		if row.Valid() {
			valid++
		} else {
			invalid++
		}
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return 0, err
	}

	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		var id int64
		if err := q.QueryRow(ctx, `
			INSERT INTO customer_imports (tenant_id, filename, rows, total_rows, valid_rows, error_rows, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			RETURNING id`,
			tenantID, filename, raw, len(rows), valid, invalid, actor.ID).Scan(&id); err != nil {
			return 0, err
		}
		return id, nil
	})
}

func (s *Store) GetImport(ctx context.Context, tenantID, id int64) (ImportBatch, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (ImportBatch, error) {
		var (
			batch ImportBatch
			raw   []byte
		)
		err := q.QueryRow(ctx, `
			SELECT i.id, i.filename, i.status, i.rows, i.total_rows, i.valid_rows, i.error_rows,
			       coalesce(u.name, 'Sistem'), i.created_at, i.applied_at
			FROM customer_imports i
			LEFT JOIN users u ON u.id = i.created_by
			WHERE i.id = $1`, id).
			Scan(&batch.ID, &batch.Filename, &batch.Status, &raw, &batch.Total, &batch.Valid,
				&batch.Errors, &batch.CreatedBy, &batch.CreatedAt, &batch.AppliedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ImportBatch{}, ErrNotFound
		}
		if err != nil {
			return ImportBatch{}, err
		}
		_ = json.Unmarshal(raw, &batch.Rows)
		return batch, nil
	})
}

// CountImports mirrors ListImports.
func (s *Store) CountImports(ctx context.Context, tenantID int64) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `SELECT count(*) FROM customer_imports`).Scan(&total)
		return total, err
	})
}

func (s *Store) ListImports(ctx context.Context, tenantID int64, limit, offset int) ([]ImportBatch, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]ImportBatch, error) {
		rows, err := q.Query(ctx, `
			SELECT i.id, i.filename, i.status, i.total_rows, i.valid_rows, i.error_rows,
			       coalesce(u.name, 'Sistem'), i.created_at, i.applied_at
			FROM customer_imports i
			LEFT JOIN users u ON u.id = i.created_by
			ORDER BY i.created_at DESC
			LIMIT CASE WHEN $1 > 0 THEN $1 ELSE NULL END OFFSET $2`, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []ImportBatch
		for rows.Next() {
			var b ImportBatch
			if err := rows.Scan(&b.ID, &b.Filename, &b.Status, &b.Total, &b.Valid, &b.Errors,
				&b.CreatedBy, &b.CreatedAt, &b.AppliedAt); err != nil {
				return nil, err
			}
			out = append(out, b)
		}
		return out, rows.Err()
	})
}

// ApplyImport inserts every valid row in ONE transaction: either the whole batch
// lands or none of it does (no half-imported file).
func (s *Store) ApplyImport(ctx context.Context, tenantID, importID int64, actor ActorInfo) (applied int, skipped int, err error) {
	err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			status string
			raw    []byte
			name   string
		)
		if err := q.QueryRow(ctx, `
			SELECT status, rows, filename FROM customer_imports WHERE id = $1 FOR UPDATE`, importID).
			Scan(&status, &raw, &name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status != "preview" {
			return ErrNotEmpty
		}

		var rows []ImportRow
		if err := json.Unmarshal(raw, &rows); err != nil {
			return err
		}

		for _, row := range rows {
			if !row.Valid() {
				skipped++
				continue
			}

			code := strings.ToUpper(strings.TrimSpace(row.Code))
			if code == "" {
				generated, err := nextCustomerCode(ctx, q, tenantID)
				if err != nil {
					return err
				}
				code = generated
			}

			var packageID *int64
			if row.Package != "" {
				if err := q.QueryRow(ctx, `SELECT id FROM packages WHERE lower(name) = lower($1)`, row.Package).
					Scan(&packageID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
			}

			coverage := row.Coverage
			if coverage == "" {
				coverage = "covered"
			}
			status := row.Status
			if status == "" {
				status = "aktif"
			}

			var customerID int64
			if err := q.QueryRow(ctx, `
				INSERT INTO customers (tenant_id, code, name, phone, email, address, village, city,
				                       package_id, status, shareloc_url, shareloc_lat, shareloc_lng, created_by)
				VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''),
				        $9, $10, NULLIF($11, ''), $12, $13, $14)
				RETURNING id`,
				tenantID, code, row.Name, row.Phone, row.Email, row.Address, row.Village, row.City,
				packageID, status, row.Shareloc, row.Lat, row.Lng, actor.ID).Scan(&customerID); err != nil {
				return mapConflict(err)
			}

			if _, err := q.Exec(ctx, `
				INSERT INTO customer_technical (customer_id, tenant_id, ip_address, pppoe_user, pppoe_pass,
				                                router, modem_sn, coverage_status, coverage_checked_by, coverage_checked_at)
				VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''),
				        $8, $9, now())
				ON CONFLICT (customer_id) DO NOTHING`,
				customerID, tenantID, row.IP, row.PPPoEUser, row.PPPoEPass, row.Router, row.ModemSN,
				coverage, actor.ID); err != nil {
				return err
			}
			applied++
		}

		if _, err := q.Exec(ctx, `
			UPDATE customer_imports SET status = 'applied', applied_at = now() WHERE id = $1`, importID); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "crm.customer.import", EntityType: "customer_import", EntityID: fmt.Sprint(importID),
			Summary: fmt.Sprintf("Impor pelanggan dari %s: %d masuk, %d dilewati", name, applied, skipped),
			After:   map[string]any{"applied": applied, "skipped": skipped, "file": name},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	return applied, skipped, err
}

func (s *Store) CancelImport(ctx context.Context, tenantID, importID int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `
			UPDATE customer_imports SET status = 'cancelled' WHERE id = $1 AND status = 'preview'`, importID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotEmpty
		}
		return nil
	})
}

// ExistingCodes reports which of the given codes are already taken.
func (s *Store) ExistingCodes(ctx context.Context, tenantID int64, codes []string) (map[string]bool, error) {
	if len(codes) == 0 {
		return map[string]bool{}, nil
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (map[string]bool, error) {
		rows, err := q.Query(ctx, `SELECT upper(code) FROM customers WHERE upper(code) = ANY($1)`, codes)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		out := map[string]bool{}
		for rows.Next() {
			var code string
			if err := rows.Scan(&code); err != nil {
				return nil, err
			}
			out[code] = true
		}
		return out, rows.Err()
	})
}

// nextCustomerCode pulls the next number from the tenant's customer sequence.
func nextCustomerCode(ctx context.Context, q db.Querier, tenantID int64) (string, error) {
	var (
		prefix  string
		padding int
		number  int64
	)
	err := q.QueryRow(ctx, `
		UPDATE number_sequences SET next_number = next_number + 1
		WHERE tenant_id = $1 AND code = 'customer'
		RETURNING prefix, padding, next_number - 1`, tenantID).Scan(&prefix, &padding, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := q.QueryRow(ctx, `SELECT count(*) + 1 FROM customers`).Scan(&number); err != nil {
			return "", err
		}
		prefix, padding = "CUST", 6
	} else if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%0*d", prefix, padding, number), nil
}

func mapConflict(err error) error {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) && pgErr.SQLState() == "23505" {
		return ErrConflict
	}
	return err
}
