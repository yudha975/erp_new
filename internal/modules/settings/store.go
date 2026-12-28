// Package settings stores per-tenant configuration as JSONB documents under
// well-known keys (plan §6.7).
package settings

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

const (
	KeyCompany    = "company"
	KeyGeofence   = "geofence"
	KeyPayroll    = "payroll"
	KeyAttendance = "attendance"
	KeyWhatsApp   = "whatsapp"
)

type Store struct{ DB *db.DB }

type Company struct {
	Name           string `json:"name"`
	LegalName      string `json:"legal_name"`
	Address        string `json:"address"`
	Phone          string `json:"phone"`
	Email          string `json:"email"`
	Website        string `json:"website"`
	Timezone       string `json:"timezone"`
	AppTitle       string `json:"app_title,omitempty"`
	HeaderTitle    string `json:"header_title,omitempty"`
	HeaderSubtitle string `json:"header_subtitle,omitempty"`
	FaviconKey     string `json:"favicon_key,omitempty"`
	FaviconMime    string `json:"favicon_mime,omitempty"`
	FaviconVersion string `json:"favicon_version,omitempty"`
}

type Geofence struct {
	Enabled bool    `json:"enabled"`
	Lat     float64 `json:"lat"`
	Lng     float64 `json:"lng"`
	RadiusM int     `json:"radius_m"`
	Mode    string  `json:"mode"` // block | flag
}

type Payroll struct {
	LateFineAmount int64 `json:"late_fine_amount"` // flat, per late occurrence (Decision #5)
	AbsenceDivisor int   `json:"absence_divisor"`  // 22 or 26
	PayrollDay     int   `json:"payroll_day"`      // day of month the run is prepared
}

type Attendance struct {
	SelfieRequired bool     `json:"selfie_required"`
	GraceMinutes   int      `json:"grace_minutes"`
	OfflineRoles   []string `json:"offline_roles"`
}

type WhatsApp struct {
	Enabled     bool   `json:"enabled"`
	BaseURL     string `json:"base_url"`
	Instance    string `json:"instance"`
	APIKey      string `json:"api_key"`
	GroupIDs    string `json:"group_ids"`    // comma separated JIDs
	AdminNumber string `json:"admin_number"` // Admin/NOC personal number
}

type Sequence struct {
	Code        string
	Prefix      string
	Padding     int
	ResetYearly bool
}

type All struct {
	Company    Company
	Geofence   Geofence
	Payroll    Payroll
	Attendance Attendance
	WhatsApp   WhatsApp
	Sequences  []Sequence
}

func Defaults() All {
	return All{
		Company:  Company{Name: "Ax Network", Timezone: "Asia/Jakarta"},
		Geofence: Geofence{Enabled: false, Lat: -6.2, Lng: 106.816666, RadiusM: 150, Mode: "flag"},
		Payroll:  Payroll{LateFineAmount: 25000, AbsenceDivisor: 22, PayrollDay: 25},
		Attendance: Attendance{
			SelfieRequired: true,
			GraceMinutes:   10,
			OfflineRoles:   []string{"technician", "freelance"},
		},
		WhatsApp: WhatsApp{Enabled: false, BaseURL: "http://localhost:8080", Instance: "ax-erp"},
		Sequences: []Sequence{
			{Code: "customer", Prefix: "CUST", Padding: 6, ResetYearly: false},
			{Code: "ticket", Prefix: "TKT", Padding: 6, ResetYearly: true},
			{Code: "sales_order", Prefix: "SO", Padding: 6, ResetYearly: true},
			{Code: "work_order", Prefix: "WO", Padding: 6, ResetYearly: true},
			{Code: "invoice", Prefix: "INV", Padding: 6, ResetYearly: true},
			{Code: "employee", Prefix: "EMP", Padding: 4, ResetYearly: false},
			{Code: "asset", Prefix: "AST", Padding: 6, ResetYearly: false},
		},
	}
}

// Load reads every settings document, filling gaps with defaults.
func (s *Store) Load(ctx context.Context, tenantID int64) (All, error) {
	out := Defaults()

	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT key, value FROM settings`)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var key string
			var raw []byte
			if err := rows.Scan(&key, &raw); err != nil {
				return err
			}
			switch key {
			case KeyCompany:
				_ = json.Unmarshal(raw, &out.Company)
			case KeyGeofence:
				_ = json.Unmarshal(raw, &out.Geofence)
			case KeyPayroll:
				_ = json.Unmarshal(raw, &out.Payroll)
			case KeyAttendance:
				_ = json.Unmarshal(raw, &out.Attendance)
			case KeyWhatsApp:
				_ = json.Unmarshal(raw, &out.WhatsApp)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}

		seqRows, err := q.Query(ctx, `SELECT code, prefix, padding, reset_yearly FROM number_sequences ORDER BY code`)
		if err != nil {
			return err
		}
		defer seqRows.Close()

		var seqs []Sequence
		for seqRows.Next() {
			var sq Sequence
			if err := seqRows.Scan(&sq.Code, &sq.Prefix, &sq.Padding, &sq.ResetYearly); err != nil {
				return err
			}
			seqs = append(seqs, sq)
		}
		if err := seqRows.Err(); err != nil {
			return err
		}
		if len(seqs) > 0 {
			out.Sequences = seqs
		}
		return nil
	})
	return out, err
}

// SaveSection writes one settings document and audits the change.
func (s *Store) SaveSection(ctx context.Context, tenantID int64, key string, value any, actor ActorInfo) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if _, err := q.Exec(ctx, `
			INSERT INTO settings (tenant_id, key, value, updated_at)
			VALUES ($1, $2, $3, now())
			ON CONFLICT (tenant_id, key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`,
			tenantID, key, raw); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "settings.update", EntityType: "settings", EntityID: key,
			Summary: "Memperbarui pengaturan " + key, After: json.RawMessage(raw),
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// SaveSequences replaces the numbering table for the tenant.
func (s *Store) SaveSequences(ctx context.Context, tenantID int64, actor ActorInfo, seqs []Sequence) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		for _, sq := range seqs {
			if _, err := q.Exec(ctx, `
				INSERT INTO number_sequences (tenant_id, code, prefix, padding, reset_yearly)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (tenant_id, code) DO UPDATE
				SET prefix = EXCLUDED.prefix, padding = EXCLUDED.padding, reset_yearly = EXCLUDED.reset_yearly`,
				tenantID, sq.Code, sq.Prefix, sq.Padding, sq.ResetYearly); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "settings.numbering", EntityType: "settings", EntityID: "numbering",
			Summary: fmt.Sprintf("Memperbarui penomoran dokumen (%d kode)", len(seqs)),
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ActorInfo mirrors identity.ActorInfo without coupling the packages.
type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

var _ = pgx.ErrNoRows
