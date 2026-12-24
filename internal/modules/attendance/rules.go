package attendance

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

// ---------------------------------------------------------------- domain rules

// HaversineMeters is the great-circle distance between two coordinates.
func HaversineMeters(lat1, lng1, lat2, lng2 float64) float64 {
	const earthRadius = 6371000.0

	rad := func(deg float64) float64 { return deg * math.Pi / 180 }
	dLat := rad(lat2 - lat1)
	dLng := rad(lng2 - lng1)

	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(rad(lat1))*math.Cos(rad(lat2))*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * earthRadius * math.Asin(math.Min(1, math.Sqrt(a)))
}

// ShiftWindow returns the expected start (and end) timestamps for a work date.
func ShiftWindow(workDate time.Time, startHHMM, endHHMM string, loc *time.Location) (time.Time, time.Time, bool) {
	start, ok := clockOn(workDate, startHHMM, loc)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	end, ok := clockOn(workDate, endHHMM, loc)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	if !end.After(start) { // night shift: ends the next day
		end = end.Add(24 * time.Hour)
	}
	return start, end, true
}

func clockOn(date time.Time, hhmm string, loc *time.Location) (time.Time, bool) {
	if len(hhmm) != 5 || hhmm[2] != ':' {
		return time.Time{}, false
	}
	hour := int(hhmm[0]-'0')*10 + int(hhmm[1]-'0')
	minute := int(hhmm[3]-'0')*10 + int(hhmm[4]-'0')
	if hour > 23 || minute > 59 {
		return time.Time{}, false
	}
	return time.Date(date.Year(), date.Month(), date.Day(), hour, minute, 0, 0, loc), true
}

// LateMinutes counts minutes past the shift start plus the grace period.
func LateMinutes(shiftStart time.Time, graceMinutes int, clockIn time.Time) int {
	threshold := shiftStart.Add(time.Duration(graceMinutes) * time.Minute)
	if !clockIn.After(threshold) {
		return 0
	}
	return int(clockIn.Sub(threshold).Minutes())
}

// EarlyLeaveMinutes counts minutes left before the shift end.
func EarlyLeaveMinutes(shiftEnd time.Time, clockOut time.Time) int {
	if clockOut.IsZero() || !clockOut.Before(shiftEnd) {
		return 0
	}
	return int(shiftEnd.Sub(clockOut).Minutes())
}

// Geofence is the tenant's office radius configuration.
type Geofence struct {
	Enabled bool
	Lat     float64
	Lng     float64
	RadiusM float64
	Mode    string // block | flag
}

// EvaluateGeofence returns the distance and state for a clock event.
func EvaluateGeofence(g Geofence, lat, lng *float64) (distance *float64, state string) {
	if !g.Enabled {
		return nil, "disabled"
	}
	if lat == nil || lng == nil {
		return nil, "outside" // unknown position cannot be verified
	}
	d := HaversineMeters(g.Lat, g.Lng, *lat, *lng)
	if d <= g.RadiusM {
		return &d, "inside"
	}
	return &d, "outside"
}

// Anomalies are the flags HR reviews: device clock manipulation, stale syncs,
// poor GPS and out-of-radius clock-ins.
func Anomalies(in AnomalyInput) []string {
	var flags []string

	if in.Source == "offline_sync" {
		skew := in.ReceivedAt.Sub(in.CapturedAt)
		switch {
		case skew < -2*time.Minute:
			flags = append(flags, "device_time_future")
		case skew > 30*time.Minute:
			flags = append(flags, "delayed_sync")
		}
	}
	if in.AccuracyM != nil && *in.AccuracyM > 100 {
		flags = append(flags, "low_gps_accuracy")
	}
	if in.GeofenceState == "outside" {
		flags = append(flags, "outside_geofence")
	}
	if in.DistanceM == nil && in.GeofenceState == "outside" {
		flags = append(flags, "no_location")
	}
	return flags
}

type AnomalyInput struct {
	Source        string
	CapturedAt    time.Time
	ReceivedAt    time.Time
	AccuracyM     *float64
	GeofenceState string
	DistanceM     *float64
}

// ---------------------------------------------------------------- labels

func StatusLabel(status string) string {
	switch status {
	case "present":
		return "Hadir"
	case "late":
		return "Terlambat"
	case "leave":
		return "Cuti"
	case "sick":
		return "Sakit"
	case "absent":
		return "Alfa"
	case "holiday":
		return "Libur"
	case "day_off":
		return "Bukan hari kerja"
	default:
		return status
	}
}

func StatusTone(status string) string {
	switch status {
	case "present":
		return "success"
	case "late":
		return "warning"
	case "leave", "sick":
		return "primary"
	case "absent":
		return "danger"
	default:
		return "neutral"
	}
}

func SourceLabel(source string) string {
	switch source {
	case "web":
		return "Online"
	case "offline_sync":
		return "Offline"
	case "manual":
		return "Manual"
	default:
		return source
	}
}

func FlagLabel(flag string) string {
	switch flag {
	case "device_time_future":
		return "Jam perangkat lebih maju"
	case "delayed_sync":
		return "Sinkronisasi tertunda"
	case "low_gps_accuracy":
		return "Akurasi GPS rendah"
	case "outside_geofence":
		return "Di luar radius"
	case "no_location":
		return "Lokasi tidak terbaca"
	default:
		return flag
	}
}

// ---------------------------------------------------------------- internals

type correctionRow struct {
	tenantID     int64
	attendanceID *int64
	employeeID   int64
	workDate     time.Time
	kind         string
	reason       string
	before       any
	after        any
	status       string
	requestedBy  *int64
}

func insertCorrection(ctx context.Context, q db.Querier, row correctionRow) error {
	beforeJSON, _ := json.Marshal(row.before)
	afterJSON, _ := json.Marshal(row.after)

	var before, after any
	if row.before != nil {
		before = beforeJSON
	}
	if row.after != nil {
		after = afterJSON
	}

	_, err := q.Exec(ctx, `
		INSERT INTO attendance_corrections
			(tenant_id, attendance_id, employee_id, work_date, kind, reason, before, after, status, requested_by)
		VALUES ($1, $2, $3, $4::date, $5, NULLIF($6, ''), $7, $8, $9, $10)`,
		row.tenantID, row.attendanceID, row.employeeID, row.workDate.Format("2006-01-02"),
		row.kind, row.reason, before, after, row.status, row.requestedBy)
	return err
}

func recordAudit(ctx context.Context, q db.Querier, tenantID int64, actor ActorInfo, action string, employeeID int64, status, note string) error {
	return audit.Record(ctx, q, audit.Entry{
		TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
		Action: action, EntityType: "attendance", EntityID: fmt.Sprint(employeeID),
		Summary: "Koreksi absensi " + status + ": " + note,
		IP:      actor.IP, UserAgent: actor.UserAgent,
	})
}

func recordSnapshot(r Record) map[string]any {
	return map[string]any{
		"status":       r.Status,
		"clock_in_at":  r.ClockInAt,
		"clock_out_at": r.ClockOutAt,
		"late_minutes": r.LateMinutes,
		"note":         r.Note,
	}
}

func findAttendanceID(ctx context.Context, q db.Querier, employeeID int64, workDate time.Time) (*int64, error) {
	var id int64
	err := q.QueryRow(ctx, `
		SELECT id FROM attendance WHERE employee_id = $1 AND work_date = $2::date`,
		employeeID, workDate.Format("2006-01-02")).Scan(&id)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func patchFromCorrection(raw []byte) (RecordPatch, error) {
	var payload struct {
		ClockIn  *time.Time `json:"clock_in_at"`
		ClockOut *time.Time `json:"clock_out_at"`
		Note     string     `json:"note"`
	}
	if len(raw) == 0 {
		return RecordPatch{}, nil
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return RecordPatch{}, err
	}
	return RecordPatch{ClockIn: payload.ClockIn, ClockOut: payload.ClockOut, Note: payload.Note, Status: "present"}, nil
}

func applyPatch(ctx context.Context, q db.Querier, attendanceID int64, patch RecordPatch) error {
	_, err := q.Exec(ctx, `
		UPDATE attendance
		SET clock_in_at = COALESCE($2, clock_in_at),
		    clock_out_at = COALESCE($3, clock_out_at),
		    clock_in_source = CASE WHEN $2 IS NOT NULL THEN 'manual' ELSE clock_in_source END,
		    clock_out_source = CASE WHEN $3 IS NOT NULL THEN 'manual' ELSE clock_out_source END,
		    note = COALESCE(NULLIF($4, ''), note),
		    worked_minutes = CASE WHEN COALESCE($2, clock_in_at) IS NOT NULL AND COALESCE($3, clock_out_at) IS NOT NULL
		                          THEN GREATEST(0, EXTRACT(EPOCH FROM (COALESCE($3, clock_out_at) - COALESCE($2, clock_in_at)))::int / 60)
		                          ELSE worked_minutes END,
		    updated_at = now()
		WHERE id = $1`, attendanceID, patch.ClockIn, patch.ClockOut, patch.Note)
	return err
}
