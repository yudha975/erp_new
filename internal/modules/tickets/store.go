// Package tickets owns the helpdesk: ticket lifecycle, the technician claim
// flow, the timeline, and the WhatsApp notifications raised by each event.
package tickets

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/modules/notify"
	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

var (
	ErrNotFound       = errors.New("tickets: not found")
	ErrAlreadyClaimed = errors.New("tickets: tiket sudah diklaim")
	ErrNotClaimed     = errors.New("tickets: tiket belum diklaim")
	ErrNotOpen        = errors.New("tickets: tiket sudah selesai")
)

const (
	StatusOpen       = "open"
	StatusInProgress = "in_progress"
	StatusDone       = "done"
	StatusCancelled  = "cancelled"
)

type Store struct {
	DB     *db.DB
	Notify *notify.Service
}

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

type Ticket struct {
	ID               int64
	Number           string
	Type             string
	CustomerID       *int64
	Title            string
	Description      string
	Priority         string
	Status           string
	CustomerName     string
	CustomerPhone    string
	CustomerAddr     string
	CustomerLocation string
	CreatedBy        *int64
	CreatedByName    string
	ClaimedBy        *int64
	ClaimedByName    string
	ClaimedAt        *time.Time
	DoneAt           *time.Time
	CancelledAt      *time.Time
	Resolution       string
	FeeAmount        int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type LogEntry struct {
	ID        int64
	ActorName string
	Action    string
	Note      string
	FileID    *int64
	CreatedAt time.Time
}

type Filter struct {
	Search        string
	Status        string
	Type          string
	Priority      string
	CustomerID    int64
	MineUserID    int64
	UnclaimedOnly bool
}

type CreateInput struct {
	Type        string
	CustomerID  *int64
	Title       string
	Description string
	Priority    string
}

type Stats struct {
	Open       int
	InProgress int
	DoneToday  int
	Unclaimed  int
	Total      int
}

// ---------------------------------------------------------------- labels

func StatusLabel(status string) string {
	switch status {
	case StatusOpen:
		return "Open"
	case StatusInProgress:
		return "In Progress"
	case StatusDone:
		return "Done"
	default:
		return "Cancelled"
	}
}

func StatusTone(status string) string {
	switch status {
	case StatusOpen:
		return "warning"
	case StatusInProgress:
		return "primary"
	case StatusDone:
		return "success"
	default:
		return "neutral"
	}
}

func TypeLabel(ticketType string) string {
	switch ticketType {
	case "perbaikan":
		return "Perbaikan"
	case "psb":
		return "PSB"
	default:
		return "Lainnya"
	}
}

func PriorityLabel(priority string) string {
	switch priority {
	case "low":
		return "Rendah"
	case "high":
		return "Tinggi"
	case "urgent":
		return "Mendesak"
	default:
		return "Normal"
	}
}

func PriorityTone(priority string) string {
	switch priority {
	case "urgent":
		return "danger"
	case "high":
		return "warning"
	default:
		return "neutral"
	}
}

func ActionLabel(action string) string {
	switch action {
	case "created":
		return "Tiket dibuat"
	case "claimed":
		return "Diklaim teknisi"
	case "done":
		return "Selesai"
	case "cancelled":
		return "Dibatalkan"
	default:
		return "Komentar"
	}
}

// ---------------------------------------------------------------- queries

const ticketSelect = `
	SELECT t.id, t.number, t.type, t.customer_id, t.title, coalesce(t.description, ''), t.priority, t.status,
	       t.customer_name, t.customer_phone, t.customer_address, t.customer_shareloc,
	       t.created_by, coalesce(cu.name, 'Sistem'), t.claimed_by, coalesce(cl.name, ''),
	       t.claimed_at, t.done_at, t.cancelled_at, coalesce(t.resolution_note, ''), t.fee_amount::bigint,
	       t.created_at, t.updated_at
	FROM tickets t
	LEFT JOIN users cu ON cu.id = t.created_by
	LEFT JOIN users cl ON cl.id = t.claimed_by
	WHERE true`

func scanTicket(row pgx.Row) (Ticket, error) {
	var t Ticket
	err := row.Scan(&t.ID, &t.Number, &t.Type, &t.CustomerID, &t.Title, &t.Description, &t.Priority, &t.Status,
		&t.CustomerName, &t.CustomerPhone, &t.CustomerAddr, &t.CustomerLocation,
		&t.CreatedBy, &t.CreatedByName, &t.ClaimedBy, &t.ClaimedByName,
		&t.ClaimedAt, &t.DoneAt, &t.CancelledAt, &t.Resolution, &t.FeeAmount, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Ticket{}, ErrNotFound
	}
	return t, err
}

func (s *Store) List(ctx context.Context, tenantID int64, f Filter, limit, offset int) ([]Ticket, error) {
	if limit <= 0 {
		limit = 100
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Ticket, error) {
		rows, err := q.Query(ctx, ticketSelect+`
		  AND ($1 = '' OR lower(t.number) LIKE '%' || lower($1) || '%'
		       OR lower(t.title) LIKE '%' || lower($1) || '%'
		       OR lower(t.customer_name) LIKE '%' || lower($1) || '%'
		       OR t.customer_phone LIKE '%' || $1 || '%')
		  AND ($2 = '' OR t.status = $2)
		  AND ($3 = '' OR t.type = $3)
		  AND ($4 = '' OR t.priority = $4)
		  AND ($5 = 0 OR t.customer_id = $5)
		  AND ($6 = 0 OR t.claimed_by = $6)
		  AND (NOT $7 OR (t.status = 'open' AND t.claimed_by IS NULL))
		ORDER BY
		  CASE t.status WHEN 'open' THEN 0 WHEN 'in_progress' THEN 1 ELSE 2 END,
		  CASE t.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END,
		  t.created_at DESC
		LIMIT $8 OFFSET $9`,
			f.Search, f.Status, f.Type, f.Priority, f.CustomerID, f.MineUserID, f.UnclaimedOnly, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Ticket
		for rows.Next() {
			t, err := scanTicket(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, t)
		}
		return out, rows.Err()
	})
}

// Count applies the same filter as List.
func (s *Store) Count(ctx context.Context, tenantID int64, f Filter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM tickets t
			WHERE ($1 = '' OR lower(t.number) LIKE '%' || lower($1) || '%'
			       OR lower(t.title) LIKE '%' || lower($1) || '%'
			       OR lower(t.customer_name) LIKE '%' || lower($1) || '%'
			       OR t.customer_phone LIKE '%' || $1 || '%')
			  AND ($2 = '' OR t.status = $2)
			  AND ($3 = '' OR t.type = $3)
			  AND ($4 = '' OR t.priority = $4)
			  AND ($5 = 0 OR t.customer_id = $5)
			  AND ($6 = 0 OR t.claimed_by = $6)
			  AND (NOT $7 OR (t.status = 'open' AND t.claimed_by IS NULL))`,
			f.Search, f.Status, f.Type, f.Priority, f.CustomerID, f.MineUserID, f.UnclaimedOnly).Scan(&total)
		return total, err
	})
}

func (s *Store) Get(ctx context.Context, tenantID, id int64) (Ticket, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Ticket, error) {
		return scanTicket(q.QueryRow(ctx, ticketSelect+` AND t.id = $1`, id))
	})
}

func (s *Store) Timeline(ctx context.Context, tenantID, ticketID int64) ([]LogEntry, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]LogEntry, error) {
		rows, err := q.Query(ctx, `
			SELECT id, actor_name, action, coalesce(note, ''), file_id, created_at
			FROM ticket_logs WHERE ticket_id = $1 ORDER BY id`, ticketID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []LogEntry
		for rows.Next() {
			var e LogEntry
			if err := rows.Scan(&e.ID, &e.ActorName, &e.Action, &e.Note, &e.FileID, &e.CreatedAt); err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, rows.Err()
	})
}

func (s *Store) Stats(ctx context.Context, tenantID int64) (Stats, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Stats, error) {
		var st Stats
		err := q.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE status = 'open'),
			       count(*) FILTER (WHERE status = 'in_progress'),
			       count(*) FILTER (WHERE status = 'done' AND done_at::date = current_date),
			       count(*) FILTER (WHERE status = 'open' AND claimed_by IS NULL),
			       count(*)
			FROM tickets`).Scan(&st.Open, &st.InProgress, &st.DoneToday, &st.Unclaimed, &st.Total)
		return st, err
	})
}

// ---------------------------------------------------------------- lifecycle

// Create opens a ticket, snapshotting the customer's location so the technician
// always sees the address the ticket was raised with.
func (s *Store) Create(ctx context.Context, tenantID int64, actor ActorInfo, in CreateInput) (int64, error) {
	var (
		id     int64
		number string
	)
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		generated, err := nextTicketNumber(ctx, q, tenantID)
		if err != nil {
			return err
		}

		var (
			name, phone, address, shareloc string
		)
		if in.CustomerID != nil {
			if err := q.QueryRow(ctx, `
				SELECT name, coalesce(phone, ''), coalesce(address, ''),
				       coalesce(nullif(shareloc_url, ''), CASE WHEN shareloc_lat IS NOT NULL
				           THEN 'https://www.google.com/maps?q=' || shareloc_lat::text || ',' || shareloc_lng::text ELSE '' END)
				FROM customers WHERE id = $1 AND deleted_at IS NULL`, *in.CustomerID).
				Scan(&name, &phone, &address, &shareloc); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return fmt.Errorf("%w: pelanggan tidak ditemukan", ErrNotFound)
				}
				return err
			}
		}
		if name == "" {
			name = strings.TrimSpace(in.Title)
		}

		if err := q.QueryRow(ctx, `
			INSERT INTO tickets (tenant_id, number, type, customer_id, title, description, priority,
			                     customer_name, customer_phone, customer_address, customer_shareloc, created_by)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8, $9, $10, $11, $12)
			RETURNING id`,
			tenantID, generated, in.Type, in.CustomerID, in.Title, in.Description, in.Priority,
			name, phone, address, shareloc, actor.ID).Scan(&id); err != nil {
			return err
		}
		number = generated

		if err := addLog(ctx, q, tenantID, id, actor, "created", "Tiket dibuat", nil); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "tkt.ticket.create", EntityType: "ticket", EntityID: fmt.Sprint(id),
			Summary: fmt.Sprintf("Membuat tiket %s untuk %s", number, name),
			After:   map[string]any{"number": number, "type": in.Type, "priority": in.Priority, "customer": name},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	if err != nil {
		return 0, err
	}

	// Notification is queued after the ticket is committed; a gateway problem
	// must never roll back the ticket.
	if s.Notify != nil {
		ticket, err := s.Get(ctx, tenantID, id)
		if err == nil {
			_, _ = s.Notify.Enqueue(ctx, tenantID, "ticket_created", map[string]string{
				"number":     ticket.Number,
				"type":       TypeLabel(ticket.Type),
				"customer":   ticket.CustomerName,
				"phone":      ticket.CustomerPhone,
				"address":    ticket.CustomerAddr,
				"shareloc":   ticket.CustomerLocation,
				"title":      ticket.Title,
				"priority":   PriorityLabel(ticket.Priority),
				"issue":      ticket.Description,
				"technician": "",
			}, actor.ID)
		}
	}
	return id, nil
}

// Claim assigns the ticket to the technician who takes it.
func (s *Store) Claim(ctx context.Context, tenantID, ticketID int64, actor ActorInfo) error {
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		ticket, err := scanTicket(q.QueryRow(ctx, ticketSelect+` AND t.id = $1 FOR UPDATE OF t`, ticketID))
		if err != nil {
			return err
		}
		if ticket.Status == StatusDone || ticket.Status == StatusCancelled {
			return ErrNotOpen
		}
		if ticket.ClaimedBy != nil {
			if actor.ID != nil && *ticket.ClaimedBy == *actor.ID {
				return ErrAlreadyClaimed // already yours
			}
			return ErrAlreadyClaimed
		}

		if _, err := q.Exec(ctx, `
			UPDATE tickets
			SET status = 'in_progress', claimed_by = $2, claimed_at = now(), updated_at = now()
			WHERE id = $1`, ticketID, actor.ID); err != nil {
			return err
		}
		if err := addLog(ctx, q, tenantID, ticketID, actor, "claimed", "Teknisi mengambil tiket ini", nil); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "tkt.ticket.claim", EntityType: "ticket", EntityID: fmt.Sprint(ticketID),
			Summary: fmt.Sprintf("Mengklaim tiket %s", ticket.Number),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	if err != nil {
		return err
	}

	if s.Notify != nil {
		if ticket, err := s.Get(ctx, tenantID, ticketID); err == nil {
			_, _ = s.Notify.Enqueue(ctx, tenantID, "ticket_claimed", map[string]string{
				"number":     ticket.Number,
				"customer":   ticket.CustomerName,
				"address":    ticket.CustomerAddr,
				"technician": actor.Name,
				"title":      ticket.Title,
			}, actor.ID)
		}
	}
	return nil
}

// Complete closes the ticket with a resolution note, optional photo and the fee
// a freelancer/technician earns for it (which payroll picks up).
func (s *Store) Complete(ctx context.Context, tenantID, ticketID int64, actor ActorInfo, note string, feeAmount int64, fileID *int64) error {
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		ticket, err := scanTicket(q.QueryRow(ctx, ticketSelect+` AND t.id = $1 FOR UPDATE OF t`, ticketID))
		if err != nil {
			return err
		}
		if ticket.Status == StatusDone {
			return ErrNotOpen
		}

		if _, err := q.Exec(ctx, `
			UPDATE tickets
			SET status = 'done', done_at = now(), resolution_note = NULLIF($3, ''), fee_amount = $4::numeric,
			    claimed_by = COALESCE(claimed_by, $5), claimed_at = COALESCE(claimed_at, now()), updated_at = now()
			WHERE id = $1 AND ($2 = 0 OR claimed_by = $2 OR claimed_by IS NULL)`,
			ticketID, actor.ID, note, feeAmount, actor.ID); err != nil {
			return err
		}

		if err := addLog(ctx, q, tenantID, ticketID, actor, "done", note, fileID); err != nil {
			return err
		}

		// A fee becomes a scheduled freelance payout for the current period.
		if feeAmount > 0 {
			period := time.Now().Format("2006-01")
			if _, err := q.Exec(ctx, `
				INSERT INTO freelance_fees (tenant_id, employee_id, source_type, source_id, period, amount, description)
				SELECT $1, e.id, 'ticket', $2, $3, $4::numeric, $5
				FROM employees e
				WHERE e.tenant_id = $1 AND e.user_id = $6 AND e.deleted_at IS NULL`,
				tenantID, ticketID, period, feeAmount, "Fee tiket "+ticket.Number, actor.ID); err != nil {
				return err
			}
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "tkt.ticket.done", EntityType: "ticket", EntityID: fmt.Sprint(ticketID),
			Summary: fmt.Sprintf("Menyelesaikan tiket %s", ticket.Number),
			After:   map[string]any{"resolution": note, "fee": feeAmount},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	if err != nil {
		return err
	}

	if s.Notify != nil {
		if ticket, err := s.Get(ctx, tenantID, ticketID); err == nil {
			_, _ = s.Notify.Enqueue(ctx, tenantID, "ticket_done", map[string]string{
				"number":     ticket.Number,
				"customer":   ticket.CustomerName,
				"technician": actor.Name,
				"resolution": note,
				"title":      ticket.Title,
			}, actor.ID)
		}
	}
	return nil
}

// Cancel closes a ticket that will not be worked on.
func (s *Store) Cancel(ctx context.Context, tenantID, ticketID int64, actor ActorInfo, note string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		ticket, err := scanTicket(q.QueryRow(ctx, ticketSelect+` AND t.id = $1 FOR UPDATE OF t`, ticketID))
		if err != nil {
			return err
		}
		if ticket.Status == StatusDone || ticket.Status == StatusCancelled {
			return ErrNotOpen
		}

		if _, err := q.Exec(ctx, `
			UPDATE tickets SET status = 'cancelled', cancelled_at = now(), updated_at = now() WHERE id = $1`,
			ticketID); err != nil {
			return err
		}
		if err := addLog(ctx, q, tenantID, ticketID, actor, "cancelled", note, nil); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "tkt.ticket.cancel", EntityType: "ticket", EntityID: fmt.Sprint(ticketID),
			Summary: fmt.Sprintf("Membatalkan tiket %s: %s", ticket.Number, note),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// Comment adds a note (and optional photo) to the timeline.
func (s *Store) Comment(ctx context.Context, tenantID, ticketID int64, actor ActorInfo, note string, fileID *int64) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if strings.TrimSpace(note) == "" && fileID == nil {
			return nil
		}
		return addLog(ctx, q, tenantID, ticketID, actor, "comment", note, fileID)
	})
}

func addLog(ctx context.Context, q db.Querier, tenantID, ticketID int64, actor ActorInfo, action, note string, fileID *int64) error {
	_, err := q.Exec(ctx, `
		INSERT INTO ticket_logs (tenant_id, ticket_id, actor_id, actor_name, action, note, file_id)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7)`,
		tenantID, ticketID, actor.ID, actor.Name, action, note, fileID)
	return err
}

func nextTicketNumber(ctx context.Context, q db.Querier, tenantID int64) (string, error) {
	var (
		prefix  string
		padding int
		number  int64
	)
	err := q.QueryRow(ctx, `
		UPDATE number_sequences SET next_number = next_number + 1
		WHERE tenant_id = $1 AND code = 'ticket'
		RETURNING prefix, padding, next_number - 1`, tenantID).Scan(&prefix, &padding, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := q.QueryRow(ctx, `SELECT count(*) + 1 FROM tickets`).Scan(&number); err != nil {
			return "", err
		}
		prefix, padding = "TKT", 6
	} else if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%0*d", prefix, padding, number), nil
}
