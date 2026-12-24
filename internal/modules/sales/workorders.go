package sales

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/modules/inventory"
	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

var (
	ErrNoMaterials   = errors.New("sales: material belum diisi")
	ErrTechnicalData = errors.New("sales: data NOC (IP/PPPoE) belum lengkap")
)

// WorkOrder is the field installation job.
type WorkOrder struct {
	ID            int64
	Number        string
	SOID          *int64
	SONumber      string
	CustomerID    int64
	CustomerName  string
	CustomerCode  string
	CustomerPhone string
	CustomerAddr  string
	CustomerShare string
	PackageName   string
	Type          string
	Status        string
	ScheduledAt   *time.Time
	InstallNotes  string
	TestedAt      *time.Time
	ActivatedAt   *time.Time
	ActivatedBy   string
	CreatedByName string
	CreatedAt     time.Time
	CancelledAt   *time.Time

	IP        string
	PPPoEUser string
	PPPoEPass string
	Router    string
	ModemSN   string

	TechnicianIDs   []int64
	TechnicianNames []string
	Items           []WOItem
}

type WOItem struct {
	ID       int64
	ItemID   int64
	ItemName string
	SKU      string
	UnitName string
	Qty      float64
	Note     string
	AddedBy  string
	AddedAt  time.Time
}

type WOLog struct {
	ID        int64
	ActorName string
	Action    string
	Note      string
	FileID    *int64
	CreatedAt time.Time
}

type WOFilter struct {
	Search       string
	Status       string
	TechnicianID int64
	MineUserID   int64
	Limit        int
	Offset       int
}

type WOStats struct {
	Pending    int
	Aktif      int
	Done       int
	Unassigned int
}

type TechnicalInput struct {
	IP        string
	PPPoEUser string
	PPPoEPass string
	Router    string
	ModemSN   string
}

func WOStatusLabel(status string) string {
	switch status {
	case "pending":
		return "Pending"
	case "aktif":
		return "Dikerjakan"
	case "done":
		return "Selesai"
	default:
		return "Cancelled"
	}
}

func WOStatusTone(status string) string {
	switch status {
	case "pending":
		return "warning"
	case "aktif":
		return "primary"
	case "done":
		return "success"
	default:
		return "neutral"
	}
}

func WOTypeLabel(woType string) string {
	if woType == "perbaikan" {
		return "Perbaikan"
	}
	return "Instalasi"
}

func WOLogLabel(action string) string {
	switch action {
	case "created":
		return "Work order dibuat"
	case "scheduled":
		return "Jadwal diperbarui"
	case "technician":
		return "Penugasan teknisi"
	case "material":
		return "Material dipakai"
	case "material_undo":
		return "Pemakaian material dibatalkan"
	case "notes":
		return "Catatan lapangan"
	case "technical":
		return "Data NOC diisi"
	case "activated":
		return "Pelanggan diaktifkan"
	case "cancelled":
		return "Dibatalkan"
	default:
		return "Aktivitas"
	}
}

// ---------------------------------------------------------------- queries

const woSelect = `
	SELECT w.id, w.number, w.so_id, coalesce(so.number, ''), w.customer_id, c.name, c.code,
	       coalesce(c.phone, ''), coalesce(c.address, ''),
	       coalesce(nullif(c.shareloc_url, ''), CASE WHEN c.shareloc_lat IS NOT NULL
	           THEN 'https://www.google.com/maps?q=' || c.shareloc_lat::text || ',' || c.shareloc_lng::text ELSE '' END),
	       -- An installation ordered as an upgrade must show the package that was
	       -- ordered, not the one the customer is still on.
	       coalesce(sp.name, p.name, ''), w.type, w.status, w.scheduled_at, coalesce(w.install_notes, ''),
	       w.tested_at, w.activated_at, coalesce(ab.name, ''), coalesce(cb.name, 'Sistem'), w.created_at, w.cancelled_at,
	       coalesce(t.ip_address, ''), coalesce(t.pppoe_user, ''), coalesce(t.pppoe_pass, ''),
	       coalesce(t.router, ''), coalesce(t.modem_sn, ''),
	       coalesce((SELECT string_agg(u.name, ', ' ORDER BY u.name)
	                 FROM wo_technicians wt JOIN users u ON u.id = wt.user_id
	                 WHERE wt.wo_id = w.id), '')
	FROM work_orders w
	JOIN customers c ON c.id = w.customer_id
	LEFT JOIN sales_orders so ON so.id = w.so_id
	LEFT JOIN packages sp ON sp.id = so.package_id
	LEFT JOIN packages p ON p.id = c.package_id
	LEFT JOIN customer_technical t ON t.customer_id = c.id
	LEFT JOIN users ab ON ab.id = w.activated_by
	LEFT JOIN users cb ON cb.id = w.created_by`

func scanWO(row pgx.Row) (WorkOrder, error) {
	var (
		w           WorkOrder
		technicians string
	)
	err := row.Scan(&w.ID, &w.Number, &w.SOID, &w.SONumber, &w.CustomerID, &w.CustomerName, &w.CustomerCode,
		&w.CustomerPhone, &w.CustomerAddr, &w.CustomerShare, &w.PackageName, &w.Type, &w.Status,
		&w.ScheduledAt, &w.InstallNotes, &w.TestedAt, &w.ActivatedAt, &w.ActivatedBy, &w.CreatedByName,
		&w.CreatedAt, &w.CancelledAt, &w.IP, &w.PPPoEUser, &w.PPPoEPass, &w.Router, &w.ModemSN,
		&technicians)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkOrder{}, ErrNotFound
	}
	if err == nil && technicians != "" {
		w.TechnicianNames = strings.Split(technicians, ", ")
	}
	return w, err
}

func (s *Store) ListWorkOrders(ctx context.Context, tenantID int64, f WOFilter) ([]WorkOrder, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]WorkOrder, error) {
		rows, err := q.Query(ctx, woSelect+`
		  WHERE 1 = 1
		  AND ($1 = '' OR lower(w.number) LIKE '%' || lower($1) || '%'
		       OR lower(c.name) LIKE '%' || lower($1) || '%'
		       OR lower(c.code) LIKE '%' || lower($1) || '%'
		       OR coalesce(c.phone, '') LIKE '%' || $1 || '%')
		  AND ($2 = '' OR w.status = $2)
		  AND ($3 = 0 OR EXISTS (SELECT 1 FROM wo_technicians t WHERE t.wo_id = w.id AND t.user_id = $3))
		ORDER BY
		  CASE w.status WHEN 'aktif' THEN 0 WHEN 'pending' THEN 1 WHEN 'done' THEN 2 ELSE 3 END,
		  w.created_at DESC
			LIMIT $4 OFFSET $5`, f.Search, f.Status, f.TechnicianID, woLimit(f.Limit), f.Offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []WorkOrder
		for rows.Next() {
			w, err := scanWO(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, w)
		}
		return out, rows.Err()
	})
}

// woLimit keeps a queue request from asking for everything at once.
func woLimit(limit int) int {
	if limit <= 0 {
		return 200
	}
	return limit
}

// CountWorkOrders mirrors ListWorkOrders' filter so the pager's total matches.
func (s *Store) CountWorkOrders(ctx context.Context, tenantID int64, f WOFilter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM work_orders w
			JOIN customers c ON c.id = w.customer_id
			WHERE ($1 = '' OR lower(w.number) LIKE '%' || lower($1) || '%'
			       OR lower(c.name) LIKE '%' || lower($1) || '%'
			       OR lower(c.code) LIKE '%' || lower($1) || '%'
			       OR coalesce(c.phone, '') LIKE '%' || $1 || '%')
			  AND ($2 = '' OR w.status = $2)
			  AND ($3 = 0 OR EXISTS (SELECT 1 FROM wo_technicians t WHERE t.wo_id = w.id AND t.user_id = $3))`,
			f.Search, f.Status, f.TechnicianID).Scan(&total)
		return total, err
	})
}

func (s *Store) GetWorkOrder(ctx context.Context, tenantID, id int64) (WorkOrder, error) {
	var wo WorkOrder
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var err error
		wo, err = scanWO(q.QueryRow(ctx, woSelect+` WHERE w.id = $1`, id))
		if err != nil {
			return err
		}

		// The ids drive the checkbox list; the names come from woSelect for display.
		idRows, err := q.Query(ctx, `
			SELECT user_id FROM wo_technicians WHERE wo_id = $1 ORDER BY user_id`, id)
		if err != nil {
			return err
		}
		for idRows.Next() {
			var uid int64
			if err := idRows.Scan(&uid); err != nil {
				idRows.Close()
				return err
			}
			wo.TechnicianIDs = append(wo.TechnicianIDs, uid)
		}
		idRows.Close()
		if err := idRows.Err(); err != nil {
			return err
		}

		itemRows, err := q.Query(ctx, `
			SELECT wi.id, wi.item_id, i.name, i.sku, coalesce(u.name, ''), wi.qty::float8,
			       coalesce(wi.note, ''), coalesce(us.name, 'Sistem'), wi.created_at
			FROM wo_items wi
			JOIN items i ON i.id = wi.item_id
			LEFT JOIN units u ON u.id = i.unit_id
			LEFT JOIN users us ON us.id = wi.created_by
			WHERE wi.wo_id = $1
			ORDER BY wi.id`, id)
		if err != nil {
			return err
		}
		defer itemRows.Close()
		for itemRows.Next() {
			var it WOItem
			if err := itemRows.Scan(&it.ID, &it.ItemID, &it.ItemName, &it.SKU, &it.UnitName, &it.Qty,
				&it.Note, &it.AddedBy, &it.AddedAt); err != nil {
				return err
			}
			wo.Items = append(wo.Items, it)
		}
		return itemRows.Err()
	})
	if err != nil {
		return WorkOrder{}, err
	}
	return wo, nil
}

func (s *Store) WOTimeline(ctx context.Context, tenantID, woID int64) ([]WOLog, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]WOLog, error) {
		rows, err := q.Query(ctx, `
			SELECT id, actor_name, action, coalesce(note, ''), file_id, created_at
			FROM wo_logs WHERE wo_id = $1 ORDER BY id`, woID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []WOLog
		for rows.Next() {
			var l WOLog
			if err := rows.Scan(&l.ID, &l.ActorName, &l.Action, &l.Note, &l.FileID, &l.CreatedAt); err != nil {
				return nil, err
			}
			out = append(out, l)
		}
		return out, rows.Err()
	})
}

func (s *Store) WOStats(ctx context.Context, tenantID int64) (WOStats, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (WOStats, error) {
		var st WOStats
		err := q.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE status = 'pending'),
			       count(*) FILTER (WHERE status = 'aktif'),
			       count(*) FILTER (WHERE status = 'done'),
			       count(*) FILTER (WHERE status IN ('pending', 'aktif')
			                        AND NOT EXISTS (SELECT 1 FROM wo_technicians t WHERE t.wo_id = work_orders.id))
			FROM work_orders`).Scan(&st.Pending, &st.Aktif, &st.Done, &st.Unassigned)
		return st, err
	})
}

// ---------------------------------------------------------------- mutations

// technicianDiff reports which technicians a save has to add and which to drop. It
// is pure so the set arithmetic (the part that silently loses people) is tested.
func technicianDiff(current, wanted []int64) (add, remove []int64) {
	have := make(map[int64]bool, len(current))
	for _, id := range current {
		have[id] = true
	}
	want := make(map[int64]bool, len(wanted))
	for _, id := range wanted {
		want[id] = true
	}

	for id := range want {
		if !have[id] {
			add = append(add, id)
		}
	}
	for id := range have {
		if !want[id] {
			remove = append(remove, id)
		}
	}
	return add, remove
}

// SyncTechnicians sets the crew of a job in one go: whoever is ticked is on the job,
// whoever is not is taken off. It is what the checkbox list on the work order page
// submits, so adding a two-person team is one save instead of two round-trips.
func (s *Store) SyncTechnicians(ctx context.Context, tenantID, woID int64, userIDs []int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var exists bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_orders WHERE id = $1)`, woID).
			Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}

		rows, err := q.Query(ctx, `SELECT user_id FROM wo_technicians WHERE wo_id = $1`, woID)
		if err != nil {
			return err
		}
		var current []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			current = append(current, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		add, remove := technicianDiff(current, userIDs)
		if len(add) == 0 && len(remove) == 0 {
			return nil // nothing changed: no log entry, no audit noise
		}

		for _, userID := range add {
			var valid bool
			if err := q.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND tenant_id = $2 AND is_active)`,
				userID, tenantID).Scan(&valid); err != nil {
				return err
			}
			if !valid {
				return ErrNotFound
			}
			if _, err := q.Exec(ctx, `
				INSERT INTO wo_technicians (tenant_id, wo_id, user_id) VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING`, tenantID, woID, userID); err != nil {
				return err
			}
		}
		for _, userID := range remove {
			if _, err := q.Exec(ctx, `
				DELETE FROM wo_technicians WHERE wo_id = $1 AND user_id = $2`, woID, userID); err != nil {
				return err
			}
		}

		note, err := crewChangeNote(ctx, q, add, remove)
		if err != nil {
			return err
		}
		if err := addWOLog(ctx, q, tenantID, woID, actor, "technician", note); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "wo.order.technicians", EntityType: "work_order", EntityID: fmt.Sprint(woID),
			Summary: "Memperbarui tim teknisi: " + note,
			After:   map[string]any{"added": add, "removed": remove, "team_size": len(userIDs)},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// crewChangeNote describes a crew change in the job timeline.
func crewChangeNote(ctx context.Context, q db.Querier, add, remove []int64) (string, error) {
	names := func(ids []int64) (string, error) {
		if len(ids) == 0 {
			return "", nil
		}
		rows, err := q.Query(ctx, `SELECT name FROM users WHERE id = ANY($1::bigint[]) ORDER BY name`, ids)
		if err != nil {
			return "", err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return "", err
			}
			out = append(out, name)
		}
		return strings.Join(out, ", "), rows.Err()
	}

	added, err := names(add)
	if err != nil {
		return "", err
	}
	removed, err := names(remove)
	if err != nil {
		return "", err
	}

	var parts []string
	if added != "" {
		parts = append(parts, "ditambah: "+added)
	}
	if removed != "" {
		parts = append(parts, "dilepas: "+removed)
	}
	return "Tim teknisi diperbarui — " + strings.Join(parts, " · "), nil
}

func (s *Store) AssignTechnician(ctx context.Context, tenantID, woID, userID int64, actor ActorInfo, assign bool) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var name string
		if err := q.QueryRow(ctx, `SELECT name FROM users WHERE id = $1 AND tenant_id = $2`, userID, tenantID).Scan(&name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if assign {
			if _, err := q.Exec(ctx, `
				INSERT INTO wo_technicians (tenant_id, wo_id, user_id) VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING`, tenantID, woID, userID); err != nil {
				return err
			}
		} else {
			if _, err := q.Exec(ctx, `
				DELETE FROM wo_technicians WHERE wo_id = $1 AND user_id = $2`, woID, userID); err != nil {
				return err
			}
		}

		action := "ditugaskan"
		if !assign {
			action = "dilepas dari"
		}
		return addWOLog(ctx, q, tenantID, woID, actor, "technician",
			fmt.Sprintf("Teknisi %s %s pekerjaan ini", name, action))
	})
}

func (s *Store) SaveSchedule(ctx context.Context, tenantID, woID int64, actor ActorInfo, scheduledAt *time.Time) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if _, err := q.Exec(ctx, `
			UPDATE work_orders SET scheduled_at = $2, updated_at = now() WHERE id = $1`, woID, scheduledAt); err != nil {
			return err
		}
		note := "Jadwal dihapus"
		if scheduledAt != nil {
			note = "Jadwal: " + scheduledAt.In(jakarta()).Format("02 Jan 2006 15:04")
		}
		return addWOLog(ctx, q, tenantID, woID, actor, "scheduled", note)
	})
}

func (s *Store) SaveInstallNotes(ctx context.Context, tenantID, woID int64, actor ActorInfo, notes string, fileID *int64) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if _, err := q.Exec(ctx, `
			UPDATE work_orders SET install_notes = NULLIF($2, ''), updated_at = now() WHERE id = $1`,
			woID, notes); err != nil {
			return err
		}
		return addWOLog(ctx, q, tenantID, woID, actor, "notes", notes, fileID)
	})
}

// AddMaterial records a material used on the job and takes it out of stock in
// the same transaction, so the ledger and the job never disagree.
func (s *Store) AddMaterial(ctx context.Context, tenantID, woID int64, actor ActorInfo, itemID int64, qty float64, note string) error {
	if s.Inventory == nil {
		return errors.New("sales: inventory belum dikonfigurasi")
	}

	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			status   string
			itemName string
		)
		if err := q.QueryRow(ctx, `SELECT status FROM work_orders WHERE id = $1 FOR UPDATE`, woID).Scan(&status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status == "done" || status == "cancelled" {
			return ErrNotPending
		}
		if err := q.QueryRow(ctx, `SELECT name FROM items WHERE id = $1 AND deleted_at IS NULL`, itemID).Scan(&itemName); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		// Stock first: an outbound movement larger than the balance is refused
		// and nothing is written.
		if err := s.Inventory.PostMovementInTx(ctx, q, tenantID, inventory.ActorInfo{
			ID: actor.ID, Name: actor.Name, IP: actor.IP, UserAgent: actor.UserAgent,
		}, inventory.MovementInput{
			ItemID: itemID, Direction: "out", Qty: qty, RefType: "wo", RefID: &woID,
			Note: "Pemakaian material work order",
		}); err != nil {
			return err
		}

		if _, err := q.Exec(ctx, `
			INSERT INTO wo_items (tenant_id, wo_id, item_id, qty, note, created_by)
			VALUES ($1, $2, $3, $4::numeric, NULLIF($5, ''), $6)`,
			tenantID, woID, itemID, qty, note, actor.ID); err != nil {
			return err
		}

		// Using material means the job is under way.
		if status == "pending" {
			if _, err := q.Exec(ctx, `
				UPDATE work_orders SET status = 'aktif', updated_at = now() WHERE id = $1`, woID); err != nil {
				return err
			}
		}

		return addWOLog(ctx, q, tenantID, woID, actor, "material",
			fmt.Sprintf("%s %s", formatQty(qty), itemName))
	})
}

// RemoveMaterial reverses a line and returns the quantity to stock.
func (s *Store) RemoveMaterial(ctx context.Context, tenantID, woID, lineID int64, actor ActorInfo) error {
	if s.Inventory == nil {
		return errors.New("sales: inventory belum dikonfigurasi")
	}

	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			itemID   int64
			qty      float64
			itemName string
		)
		if err := q.QueryRow(ctx, `
			SELECT wi.item_id, wi.qty::float8, i.name
			FROM wo_items wi JOIN items i ON i.id = wi.item_id
			WHERE wi.id = $1 AND wi.wo_id = $2`, lineID, woID).Scan(&itemID, &qty, &itemName); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if _, err := q.Exec(ctx, `DELETE FROM wo_items WHERE id = $1`, lineID); err != nil {
			return err
		}
		if err := s.Inventory.PostMovementInTx(ctx, q, tenantID, inventory.ActorInfo{
			ID: actor.ID, Name: actor.Name, IP: actor.IP, UserAgent: actor.UserAgent,
		}, inventory.MovementInput{
			ItemID: itemID, Direction: "in", Qty: qty, RefType: "wo", RefID: &woID,
			Note: "Pembatalan pemakaian material",
		}); err != nil {
			return err
		}

		return addWOLog(ctx, q, tenantID, woID, actor, "material_undo",
			fmt.Sprintf("%s %s dikembalikan ke stok", formatQty(qty), itemName))
	})
}

// SaveTechnical is the NOC step: IP, PPPoE and router details on the customer.
func (s *Store) SaveTechnical(ctx context.Context, tenantID, woID int64, actor ActorInfo, in TechnicalInput) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var customerID int64
		if err := q.QueryRow(ctx, `SELECT customer_id FROM work_orders WHERE id = $1`, woID).Scan(&customerID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if _, err := q.Exec(ctx, `
			INSERT INTO customer_technical (customer_id, tenant_id, ip_address, pppoe_user, pppoe_pass, router, modem_sn, updated_at)
			VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), now())
			ON CONFLICT (customer_id) DO UPDATE
			SET ip_address = EXCLUDED.ip_address, pppoe_user = EXCLUDED.pppoe_user,
			    pppoe_pass = EXCLUDED.pppoe_pass, router = EXCLUDED.router,
			    modem_sn = EXCLUDED.modem_sn, updated_at = now()`,
			customerID, tenantID, in.IP, in.PPPoEUser, in.PPPoEPass, in.Router, in.ModemSN); err != nil {
			return err
		}

		return addWOLog(ctx, q, tenantID, woID, actor, "technical",
			fmt.Sprintf("IP %s · PPPoE %s", emptyDash(in.IP), emptyDash(in.PPPoEUser)))
	})
}

// Activate tests the link and puts the customer live: the work order closes, the
// customer becomes active and the sales order is marked active.
func (s *Store) Activate(ctx context.Context, tenantID, woID int64, actor ActorInfo, note string) error {
	var (
		number     string
		customerID int64
	)

	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			status    string
			ip        string
			pppoeUser string
		)
		if err := q.QueryRow(ctx, `
			SELECT w.number, w.status, w.customer_id, coalesce(t.ip_address, ''), coalesce(t.pppoe_user, '')
			FROM work_orders w
			LEFT JOIN customer_technical t ON t.customer_id = w.customer_id
			WHERE w.id = $1 FOR UPDATE OF w`, woID).Scan(&number, &status, &customerID, &ip, &pppoeUser); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status == "done" {
			return ErrNotPending
		}
		if strings.TrimSpace(ip) == "" || strings.TrimSpace(pppoeUser) == "" {
			return ErrTechnicalData
		}

		if _, err := q.Exec(ctx, `
			UPDATE work_orders
			SET status = 'done', tested_at = now(), activated_at = now(), activated_by = $2,
			    install_notes = coalesce(NULLIF($3, ''), install_notes), updated_at = now()
			WHERE id = $1`, woID, actor.ID, note); err != nil {
			return err
		}

		// Activating an upgrade moves the customer onto the package that was
		// ordered, so billing follows the order instead of the old subscription.
		if _, err := q.Exec(ctx, `
			UPDATE customers
			SET status = 'aktif', installed_at = coalesce(installed_at, CURRENT_DATE),
			    package_id = coalesce((SELECT so.package_id FROM sales_orders so WHERE so.wo_id = $2), package_id),
			    updated_at = now()
			WHERE id = $1`, customerID, woID); err != nil {
			return err
		}

		// A converted order follows the customer into the active state.
		if _, err := q.Exec(ctx, `
			UPDATE sales_orders SET status = 'aktif', updated_at = now()
			WHERE wo_id = $1 AND status = 'pending'`, woID); err != nil {
			return err
		}

		if err := addWOLog(ctx, q, tenantID, woID, actor, "activated",
			strings.TrimSpace(note)); err != nil {
			return err
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "wo.order.activate", EntityType: "work_order", EntityID: fmt.Sprint(woID),
			Summary: fmt.Sprintf("Mengaktifkan pelanggan lewat %s (IP %s, PPPoE %s)", number, ip, pppoeUser),
			After:   map[string]any{"ip": ip, "pppoe_user": pppoeUser, "note": note},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	if err != nil {
		return err
	}

	if s.Notify != nil {
		if wo, err := s.GetWorkOrder(ctx, tenantID, woID); err == nil {
			_, _ = s.Notify.Enqueue(ctx, tenantID, "wo_activated", map[string]string{
				"number":        wo.Number,
				"customer":      wo.CustomerName,
				"customer_code": wo.CustomerCode,
				"package":       wo.PackageName,
				"ip":            wo.IP,
				"pppoe_user":    wo.PPPoEUser,
				"actor":         actor.Name,
			}, actor.ID)
		}
	}
	return nil
}

func (s *Store) CancelWorkOrder(ctx context.Context, tenantID, woID int64, actor ActorInfo, reason string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var status string
		if err := q.QueryRow(ctx, `
			SELECT status FROM work_orders WHERE id = $1 FOR UPDATE`, woID).Scan(&status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status == "done" {
			return ErrNotPending
		}

		if _, err := q.Exec(ctx, `
			UPDATE work_orders SET status = 'cancelled', cancelled_at = now(), updated_at = now() WHERE id = $1`,
			woID); err != nil {
			return err
		}
		return addWOLog(ctx, q, tenantID, woID, actor, "cancelled", reason)
	})
}

func addWOLog(ctx context.Context, q db.Querier, tenantID, woID int64, actor ActorInfo, action, note string, fileID ...*int64) error {
	var file *int64
	if len(fileID) > 0 {
		file = fileID[0]
	}
	_, err := q.Exec(ctx, `
		INSERT INTO wo_logs (tenant_id, wo_id, actor_id, actor_name, action, note, file_id)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7)`,
		tenantID, woID, actor.ID, actor.Name, action, note, file)
	return err
}

func jakarta() *time.Location {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return loc
}

func formatQty(qty float64) string {
	value := fmt.Sprintf("%.2f", qty)
	value = strings.TrimRight(value, "0")
	value = strings.TrimSuffix(value, ".")
	if value == "" {
		value = "0"
	}
	return value
}

func emptyDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "—"
	}
	return value
}
