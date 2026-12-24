// Package notify owns WhatsApp templates and the delivery outbox.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/modules/settings"
	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
	"axerp/internal/platform/notif"
)

const (
	maxAttempts = 5
	batchSize   = 25
)

var ErrNoTemplate = errors.New("notify: template tidak ditemukan")

type Service struct {
	DB       *db.DB
	Settings *settings.Store
}

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

type Template struct {
	ID         int64
	Key        string
	Name       string
	Body       string
	TargetMode string
	Active     bool
	UpdatedAt  time.Time
}

type DeliveryLog struct {
	ID            int64
	TemplateKey   string
	Recipient     string
	TargetMode    string
	Body          string
	Status        string
	Attempts      int
	LastError     string
	ProviderMsgID string
	CreatedAt     time.Time
	SentAt        *time.Time
	NextAttemptAt time.Time
}

// TargetLabel / StatusLabel keep the UI wording in one place.
func TargetLabel(mode string) string {
	switch mode {
	case "personal":
		return "Nomor Admin/NOC"
	case "both":
		return "Grup + Admin/NOC"
	case "employee":
		return "Ke karyawan (nomor masing-masing)"
	default:
		return "Grup teknisi"
	}
}

func StatusLabel(status string) string {
	switch status {
	case "sent":
		return "Terkirim"
	case "failed":
		return "Gagal"
	default:
		return "Menunggu"
	}
}

func StatusTone(status string) string {
	switch status {
	case "sent":
		return "success"
	case "failed":
		return "danger"
	default:
		return "warning"
	}
}

// ---------------------------------------------------------------- templates

func (s *Service) ListTemplates(ctx context.Context, tenantID int64) ([]Template, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Template, error) {
		rows, err := q.Query(ctx, `
			SELECT id, key, name, body, target_mode, active, updated_at
			FROM wa_templates ORDER BY key`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Template
		for rows.Next() {
			var t Template
			if err := rows.Scan(&t.ID, &t.Key, &t.Name, &t.Body, &t.TargetMode, &t.Active, &t.UpdatedAt); err != nil {
				return nil, err
			}
			out = append(out, t)
		}
		return out, rows.Err()
	})
}

func (s *Service) SaveTemplate(ctx context.Context, tenantID int64, actor ActorInfo, t Template) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `
			UPDATE wa_templates
			SET name = $3, body = $4, target_mode = $5, active = $6, updated_at = now()
			WHERE tenant_id = $1 AND key = $2`,
			tenantID, t.Key, t.Name, t.Body, t.TargetMode, t.Active)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNoTemplate
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "wa.template.update", EntityType: "wa_template", EntityID: t.Key,
			Summary: "Memperbarui template WhatsApp " + t.Key + " (" + TargetLabel(t.TargetMode) + ")",
			After:   map[string]any{"target_mode": t.TargetMode, "active": t.Active, "body_length": len(t.Body)},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ---------------------------------------------------------------- queueing

// Enqueue renders a template and queues one message per resolved recipient.
// Notifications are dropped silently when WhatsApp is switched off, so tickets
// keep working before the gateway is configured.
func (s *Service) Enqueue(ctx context.Context, tenantID int64, key string, vars map[string]string, actorID *int64) (int, error) {
	cfg, err := s.Settings.Load(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	if !cfg.WhatsApp.Enabled {
		return 0, nil
	}
	recipients := Recipients(cfg.WhatsApp, "")
	if len(recipients) == 0 {
		slog.Info("notify: no recipients configured, skipping", "template", key)
		return 0, nil
	}

	queued := 0
	err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			body   string
			mode   string
			active bool
		)
		if err := q.QueryRow(ctx, `
			SELECT body, target_mode, active FROM wa_templates WHERE key = $1`, key).
			Scan(&body, &mode, &active); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNoTemplate
			}
			return err
		}
		if !active {
			return nil
		}

		recipients := Recipients(cfg.WhatsApp, mode)
		if len(recipients) == 0 {
			return nil
		}

		rendered := notif.Render(body, withCommonVars(cfg.Company.Name, vars))
		payload, err := jsonPayload(vars)
		if err != nil {
			return err
		}

		for _, to := range recipients {
			if _, err := q.Exec(ctx, `
				INSERT INTO notification_outbox
					(tenant_id, template_key, recipient, target_mode, body, payload, created_by)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`,
				tenantID, key, to, mode, rendered, payload, actorID); err != nil {
				return err
			}
			queued++
		}
		return nil
	})
	return queued, err
}

// EnqueueTo queues a message for one explicit recipient (an employee's own
// number, for example) instead of the tenant-wide recipients.
func (s *Service) EnqueueTo(ctx context.Context, tenantID int64, key string, vars map[string]string, recipient string, actorID *int64) (int, error) {
	recipient = NormalisePhone(recipient)
	if recipient == "" {
		return 0, nil // nothing to send to; not an error
	}

	cfg, err := s.Settings.Load(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	if !cfg.WhatsApp.Enabled {
		return 0, nil
	}

	queued := 0
	err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			body   string
			mode   string
			active bool
		)
		if err := q.QueryRow(ctx, `
			SELECT body, target_mode, active FROM wa_templates WHERE key = $1`, key).
			Scan(&body, &mode, &active); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNoTemplate
			}
			return err
		}
		if !active {
			return nil
		}

		payload, err := jsonPayload(vars)
		if err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO notification_outbox (tenant_id, template_key, recipient, target_mode, body, payload, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			tenantID, key, recipient, mode, notif.Render(body, withCommonVars(cfg.Company.Name, vars)), payload, actorID); err != nil {
			return err
		}
		queued++
		return nil
	})
	return queued, err
}

// NormalisePhone turns an Indonesian local number into the international form
// the gateway expects (0812… → 62812…). Group JIDs and already-international
// numbers are returned untouched.
func NormalisePhone(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.Contains(value, "@") {
		return value // group JID
	}

	var digits strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	clean := digits.String()
	switch {
	case strings.HasPrefix(clean, "0"):
		return "62" + strings.TrimLeft(clean, "0")
	case strings.HasPrefix(clean, "8"):
		return "62" + clean
	default:
		return clean
	}
}

// Recipients resolves the destination numbers for a template's target mode.
// A single override (e.g. a technician's own number) replaces the group list.
func Recipients(cfg settings.WhatsApp, mode string) []string {
	var out []string
	add := func(value string) {
		value = NormalisePhone(value)
		if value != "" && !contains(out, value) {
			out = append(out, value)
		}
	}

	useGroup := mode == "group" || mode == "both" || mode == ""
	usePersonal := mode == "personal" || mode == "both"

	if useGroup {
		for _, id := range strings.Split(cfg.GroupIDs, ",") {
			add(id)
		}
	}
	if usePersonal {
		add(cfg.AdminNumber)
	}
	return out
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- delivery

// ProviderFor builds the gateway client from the tenant's settings.
func (s *Service) ProviderFor(ctx context.Context, tenantID int64) (notif.Provider, settings.WhatsApp, error) {
	cfg, err := s.Settings.Load(ctx, tenantID)
	if err != nil {
		return nil, settings.WhatsApp{}, err
	}
	return notif.NewEvolution(cfg.WhatsApp.BaseURL, cfg.WhatsApp.Instance, cfg.WhatsApp.APIKey), cfg.WhatsApp, nil
}

// ProcessTenant delivers due messages for one tenant.
func (s *Service) ProcessTenant(ctx context.Context, tenantID int64, limit int) (sent, failed int, err error) {
	if limit <= 0 {
		limit = batchSize
	}

	provider, cfg, err := s.ProviderFor(ctx, tenantID)
	if err != nil {
		return 0, 0, err
	}
	if !cfg.Enabled {
		return 0, 0, nil
	}

	type job struct {
		id        int64
		recipient string
		body      string
		attempts  int
	}

	var jobs []job
	err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		rows, err := q.Query(ctx, `
			SELECT id, recipient, body, attempts
			FROM notification_outbox
			WHERE status = 'queued' AND next_attempt_at <= now()
			ORDER BY id
			LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var j job
			if err := rows.Scan(&j.id, &j.recipient, &j.body, &j.attempts); err != nil {
				return err
			}
			jobs = append(jobs, j)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, 0, err
	}

	for _, j := range jobs {
		messageID, sendErr := provider.SendText(ctx, j.recipient, j.body)
		err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
			if sendErr != nil {
				attempts := j.attempts + 1
				status := "queued"
				nextAttempt := time.Now().Add(backoff(attempts))
				if attempts >= maxAttempts {
					status = "failed"
				}
				failed++
				if _, err := q.Exec(ctx, `
					UPDATE notification_outbox
					SET status = $2, attempts = $3, last_error = $4, next_attempt_at = $5
					WHERE id = $1`, j.id, status, attempts, sendErr.Error(), nextAttempt); err != nil {
					return err
				}
				return nil
			}

			sent++
			_, err := q.Exec(ctx, `
				UPDATE notification_outbox
				SET status = 'sent', attempts = attempts + 1, provider_msg_id = $2, sent_at = now(), last_error = NULL
				WHERE id = $1`, j.id, messageID)
			return err
		})
		if err != nil {
			return sent, failed, err
		}
	}
	return sent, failed, nil
}

// ProcessAll walks every active tenant and delivers its queue — the worker runs
// per tenant so RLS stays enforced.
func (s *Service) ProcessAll(ctx context.Context) (sent, failed int, err error) {
	rows, err := s.DB.Pool.Query(ctx, `SELECT id FROM tenants WHERE status = 'active' ORDER BY id`)
	if err != nil {
		return 0, 0, err
	}
	var tenantIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return sent, failed, err
		}
		tenantIDs = append(tenantIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return sent, failed, err
	}

	for _, tenantID := range tenantIDs {
		tenantSent, tenantFailed, err := s.ProcessTenant(ctx, tenantID, batchSize)
		sent += tenantSent
		failed += tenantFailed
		if err != nil {
			slog.Error("notify: process tenant", "tenant", tenantID, "err", err)
		}
	}
	return sent, failed, nil
}

// SendTest delivers a message right away and reports the provider's answer —
// used by the "Tes Koneksi" button in Settings.
func (s *Service) SendTest(ctx context.Context, tenantID int64, message string) (string, error) {
	provider, cfg, err := s.ProviderFor(ctx, tenantID)
	if err != nil {
		return "", err
	}
	if !cfg.Enabled {
		return "", errors.New("notifikasi WhatsApp belum diaktifkan di Pengaturan")
	}

	recipients := Recipients(cfg, "both")
	if len(recipients) == 0 {
		return "", errors.New("belum ada ID grup atau nomor Admin/NOC yang diisi")
	}

	// The state check gives a clearer error than a failed send.
	if state, err := provider.ConnectionState(ctx); err == nil && state != "" && state != "open" {
		return "", fmt.Errorf("instance WhatsApp belum tersambung (state: %s). Pindai QR di Evolution API.", state)
	}

	messageID, err := provider.SendText(ctx, recipients[0], message)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Pesan uji terkirim ke %s (id: %s)", recipients[0], messageID), nil
}

// CountLog mirrors ListLog.
func (s *Service) CountLog(ctx context.Context, tenantID int64) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `SELECT count(*) FROM notification_outbox`).Scan(&total)
		return total, err
	})
}

func (s *Service) ListLog(ctx context.Context, tenantID int64, limit, offset int) ([]DeliveryLog, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]DeliveryLog, error) {
		rows, err := q.Query(ctx, `
			SELECT id, template_key, recipient, target_mode, body, status, attempts,
			       coalesce(last_error, ''), coalesce(provider_msg_id, ''), created_at, sent_at, next_attempt_at
			FROM notification_outbox
			ORDER BY id DESC
			LIMIT CASE WHEN $1 > 0 THEN $1 ELSE NULL END OFFSET $2`, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []DeliveryLog
		for rows.Next() {
			var l DeliveryLog
			if err := rows.Scan(&l.ID, &l.TemplateKey, &l.Recipient, &l.TargetMode, &l.Body, &l.Status,
				&l.Attempts, &l.LastError, &l.ProviderMsgID, &l.CreatedAt, &l.SentAt, &l.NextAttemptAt); err != nil {
				return nil, err
			}
			out = append(out, l)
		}
		return out, rows.Err()
	})
}

func (s *Service) QueueStats(ctx context.Context, tenantID int64) (queued, failed int, err error) {
	err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		return q.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE status = 'queued'), count(*) FILTER (WHERE status = 'failed')
			FROM notification_outbox`).Scan(&queued, &failed)
	})
	return queued, failed, err
}

// backoff grows the retry delay: 30s, 1m, 2m, 4m … capped at 30 minutes.
func backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	delay := 30 * time.Second
	for i := 1; i < attempts; i++ {
		delay *= 2
		if delay >= 30*time.Minute {
			return 30 * time.Minute
		}
	}
	return delay
}

func jsonPayload(vars map[string]string) ([]byte, error) {
	return json.Marshal(vars)
}
