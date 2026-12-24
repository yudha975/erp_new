package attendance

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/db"
)

var (
	ErrNotFound    = errors.New("attendance: not found")
	ErrAlreadyDone = errors.New("attendance: already recorded")
	ErrNoShift     = errors.New("attendance: no shift assigned")
)

// Record is one day of attendance for one employee.
type Record struct {
	ID         int64
	EmployeeID int64
	EmployeeNo string
	EmployeeNm string
	Department string
	WorkDate   time.Time

	ShiftName  string
	ShiftStart string
	ShiftEnd   string

	Status           string
	ClockInAt        *time.Time
	ClockInDistance  *float64
	ClockInAccuracy  *float64
	ClockInSource    string
	ClockInSelfieID  *int64
	ClockOutAt       *time.Time
	ClockOutDistance *float64
	ClockOutSource   *string // NULL until the record is closed
	ClockOutSelfieID *int64

	LateMinutes        int
	EarlyLeaveMinutes  int
	WorkedMinutes      *int
	GeofenceState      string
	AnomalyFlags       []string
	ReviewState        string
	ReviewNote         string
	Note               string
	ClockInCapturedAt  *time.Time
	ClockInReceivedAt  *time.Time
	ClockOutCapturedAt *time.Time
}

type Correction struct {
	ID           int64
	AttendanceID *int64
	EmployeeID   int64
	EmployeeNm   string
	WorkDate     time.Time
	Kind         string
	Reason       string
	Status       string
	RequestedBy  string
	DecidedNote  string
	CreatedAt    time.Time
	Before       []byte
	After        []byte
}

type Store struct{ DB *db.DB }

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

// ClockInput carries everything the handler resolved (shift, geofence distance,
// lateness) so the store only has to persist it atomically.
type ClockInput struct {
	EmployeeID        int64
	WorkDate          time.Time
	ShiftID           *int64
	Status            string
	At                time.Time // server time
	CapturedAt        time.Time // device time (differs for offline sync)
	Lat               *float64
	Lng               *float64
	AccuracyM         *float64
	DistanceM         *float64
	GeofenceState     string
	SelfieFileID      *int64
	Source            string
	LateMinutes       int
	EarlyLeaveMinutes int
	Anomalies         []string
	Note              string
}

const recordSelect = `
	SELECT a.id, a.employee_id, e.employee_no, e.name, coalesce(d.name, ''), a.work_date,
	       coalesce(sh.name, ''), coalesce(to_char(sh.start_time, 'HH24:MI'), ''),
	       coalesce(to_char(sh.end_time, 'HH24:MI'), ''),
	       a.status,
	       a.clock_in_at, a.clock_in_distance_m, a.clock_in_accuracy_m, a.clock_in_source, a.clock_in_selfie_id,
	       a.clock_out_at, a.clock_out_distance_m, a.clock_out_source, a.clock_out_selfie_id,
	       a.late_minutes, a.early_leave_minutes, a.worked_minutes, coalesce(a.geofence_state, ''),
	       a.anomaly_flags, a.review_state, coalesce(a.review_note, ''), coalesce(a.note, ''),
	       a.clock_in_captured_at, a.clock_in_received_at, a.clock_out_captured_at
	FROM attendance a
	JOIN employees e ON e.id = a.employee_id
	LEFT JOIN departments d ON d.id = e.department_id
	LEFT JOIN shifts sh ON sh.id = a.shift_id`

func scanRecord(row pgx.Row) (Record, error) {
	var r Record
	err := row.Scan(&r.ID, &r.EmployeeID, &r.EmployeeNo, &r.EmployeeNm, &r.Department, &r.WorkDate,
		&r.ShiftName, &r.ShiftStart, &r.ShiftEnd, &r.Status,
		&r.ClockInAt, &r.ClockInDistance, &r.ClockInAccuracy, &r.ClockInSource, &r.ClockInSelfieID,
		&r.ClockOutAt, &r.ClockOutDistance, &r.ClockOutSource, &r.ClockOutSelfieID,
		&r.LateMinutes, &r.EarlyLeaveMinutes, &r.WorkedMinutes, &r.GeofenceState,
		&r.AnomalyFlags, &r.ReviewState, &r.ReviewNote, &r.Note,
		&r.ClockInCapturedAt, &r.ClockInReceivedAt, &r.ClockOutCapturedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	return r, err
}

// ForDate returns the employee's record for one work date.
func (s *Store) ForDate(ctx context.Context, tenantID, employeeID int64, date time.Time) (Record, bool, error) {
	var (
		rec   Record
		found bool
	)
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var err error
		rec, err = scanRecord(q.QueryRow(ctx, recordSelect+`
			WHERE a.employee_id = $1 AND a.work_date = $2::date`, employeeID, date.Format("2006-01-02")))
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	return rec, found, err
}

// OpenRecord finds an unclosed record (clocked in, not yet out) within 24 hours —
// this is what a clock-out closes, including shifts that cross midnight.
func (s *Store) OpenRecord(ctx context.Context, tenantID, employeeID int64) (Record, bool, error) {
	var (
		rec   Record
		found bool
	)
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var err error
		rec, err = scanRecord(q.QueryRow(ctx, recordSelect+`
			WHERE a.employee_id = $1
			  AND a.clock_in_at IS NOT NULL AND a.clock_out_at IS NULL
			  AND a.clock_in_at > now() - INTERVAL '24 hours'
			ORDER BY a.clock_in_at DESC
			LIMIT 1`, employeeID))
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	return rec, found, err
}

// ClockIn creates or updates today's record. Re-clocking in after an offline
// sync simply fills in the missing side.
func (s *Store) ClockIn(ctx context.Context, tenantID int64, in ClockInput) (Record, error) {
	// anomaly_flags is NOT NULL: an empty result must be an empty array, not NULL.
	if in.Anomalies == nil {
		in.Anomalies = []string{}
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Record, error) {
		_, err := q.Exec(ctx, `
			INSERT INTO attendance (
				tenant_id, employee_id, work_date, shift_id, status,
				clock_in_at, clock_in_captured_at, clock_in_received_at,
				clock_in_lat, clock_in_lng, clock_in_accuracy_m, clock_in_distance_m,
				clock_in_selfie_id, clock_in_source, late_minutes, geofence_state, anomaly_flags, note)
			VALUES ($1, $2, $3::date, $4, $5,
			        $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, NULLIF($16, ''), $17, NULLIF($18, ''))
			ON CONFLICT (tenant_id, employee_id, work_date) DO UPDATE
			SET clock_in_at = COALESCE(attendance.clock_in_at, EXCLUDED.clock_in_at),
			    clock_in_captured_at = COALESCE(attendance.clock_in_captured_at, EXCLUDED.clock_in_captured_at),
			    clock_in_received_at = COALESCE(attendance.clock_in_received_at, EXCLUDED.clock_in_received_at),
			    clock_in_lat = COALESCE(attendance.clock_in_lat, EXCLUDED.clock_in_lat),
			    clock_in_lng = COALESCE(attendance.clock_in_lng, EXCLUDED.clock_in_lng),
			    clock_in_accuracy_m = COALESCE(attendance.clock_in_accuracy_m, EXCLUDED.clock_in_accuracy_m),
			    clock_in_distance_m = COALESCE(attendance.clock_in_distance_m, EXCLUDED.clock_in_distance_m),
			    clock_in_selfie_id = COALESCE(attendance.clock_in_selfie_id, EXCLUDED.clock_in_selfie_id),
			    clock_in_source = EXCLUDED.clock_in_source,
			    shift_id = COALESCE(attendance.shift_id, EXCLUDED.shift_id),
			    late_minutes = EXCLUDED.late_minutes,
			    status = CASE WHEN attendance.status = 'day_off' THEN EXCLUDED.status ELSE attendance.status END,
			    geofence_state = COALESCE(EXCLUDED.geofence_state, attendance.geofence_state),
			    anomaly_flags = (
					SELECT coalesce(array_agg(DISTINCT f), '{}')
					FROM unnest(attendance.anomaly_flags || EXCLUDED.anomaly_flags) AS f
				),
			    updated_at = now()`,
			tenantID, in.EmployeeID, in.WorkDate.Format("2006-01-02"), in.ShiftID, in.Status,
			in.At, in.CapturedAt, in.At, in.Lat, in.Lng, in.AccuracyM, in.DistanceM,
			in.SelfieFileID, in.Source, in.LateMinutes, in.GeofenceState, in.Anomalies, in.Note)
		if err != nil {
			return Record{}, err
		}
		return scanRecord(q.QueryRow(ctx, recordSelect+`
			WHERE a.employee_id = $1 AND a.work_date = $2::date`, in.EmployeeID, in.WorkDate.Format("2006-01-02")))
	})
}

// ClockOut closes the given record.
func (s *Store) ClockOut(ctx context.Context, tenantID, recordID int64, in ClockInput) (Record, error) {
	if in.Anomalies == nil {
		in.Anomalies = []string{}
	}
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Record, error) {
		tag, err := q.Exec(ctx, `
			UPDATE attendance
			SET clock_out_at = $2, clock_out_captured_at = $3, clock_out_received_at = $2,
			    clock_out_lat = $4, clock_out_lng = $5, clock_out_accuracy_m = $6, clock_out_distance_m = $7,
			    clock_out_selfie_id = $8, clock_out_source = $9,
			    early_leave_minutes = $10,
			    worked_minutes = GREATEST(0, EXTRACT(EPOCH FROM ($2 - clock_in_at))::int / 60),
			    geofence_state = COALESCE(geofence_state, NULLIF($11, '')),
			    anomaly_flags = (
					SELECT coalesce(array_agg(DISTINCT f), '{}')
					FROM unnest(anomaly_flags || $12::text[]) AS f
				),
			    updated_at = now()
			WHERE id = $1 AND clock_out_at IS NULL`,
			recordID, in.At, in.CapturedAt, in.Lat, in.Lng, in.AccuracyM, in.DistanceM,
			in.SelfieFileID, in.Source, in.EarlyLeaveMinutes, in.GeofenceState, in.Anomalies)
		if err != nil {
			return Record{}, err
		}
		if tag.RowsAffected() == 0 {
			return Record{}, ErrAlreadyDone
		}
		return scanRecord(q.QueryRow(ctx, recordSelect+` WHERE a.id = $1`, recordID))
	})
}

// ListForEmployee is the self-service history.
func (s *Store) ListForEmployee(ctx context.Context, tenantID, employeeID int64, from, to time.Time) ([]Record, error) {
	return s.list(ctx, tenantID, `WHERE a.employee_id = $1 AND a.work_date BETWEEN $2::date AND $3::date
		ORDER BY a.work_date DESC`,
		employeeID, from.Format("2006-01-02"), to.Format("2006-01-02"))
}

type RecapFilter struct {
	From         time.Time
	To           time.Time
	EmployeeID   int64
	DepartmentID int64
	Status       string
	Limit        int
	Offset       int
}

// Recap lists records for the HR view.
func (s *Store) Recap(ctx context.Context, tenantID int64, f RecapFilter) ([]Record, error) {
	return s.list(ctx, tenantID, `
		WHERE a.work_date BETWEEN $1::date AND $2::date
		  AND ($3 = 0 OR a.employee_id = $3)
		  AND ($4 = 0 OR e.department_id = $4)
		  AND ($5 = '' OR a.status = $5)
		ORDER BY a.work_date DESC, e.name
		LIMIT CASE WHEN $6 > 0 THEN $6 ELSE NULL END OFFSET $7`,
		f.From.Format("2006-01-02"), f.To.Format("2006-01-02"), f.EmployeeID, f.DepartmentID, f.Status,
		f.Limit, f.Offset)
}

// CountRecap mirrors Recap so the pager's total matches the filter.
func (s *Store) CountRecap(ctx context.Context, tenantID int64, f RecapFilter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM attendance a
			JOIN employees e ON e.id = a.employee_id
			WHERE a.work_date BETWEEN $1::date AND $2::date
			  AND ($3 = 0 OR a.employee_id = $3)
			  AND ($4 = 0 OR e.department_id = $4)
			  AND ($5 = '' OR a.status = $5)`,
			f.From.Format("2006-01-02"), f.To.Format("2006-01-02"), f.EmployeeID, f.DepartmentID, f.Status).
			Scan(&total)
		return total, err
	})
}

func (s *Store) list(ctx context.Context, tenantID int64, where string, args ...any) ([]Record, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Record, error) {
		rows, err := q.Query(ctx, recordSelect+" "+where, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Record
		for rows.Next() {
			rec, err := scanRecord(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, rec)
		}
		return out, rows.Err()
	})
}

// GetRecord loads one record (HR correction page + file authorisation).
func (s *Store) GetRecord(ctx context.Context, tenantID, id int64) (Record, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Record, error) {
		return scanRecord(q.QueryRow(ctx, recordSelect+` WHERE a.id = $1`, id))
	})
}

// UpdateByHR applies a manual correction and stores the before/after trail.
func (s *Store) UpdateByHR(ctx context.Context, tenantID, id int64, actor ActorInfo, patch RecordPatch) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		before, err := scanRecord(q.QueryRow(ctx, recordSelect+` WHERE a.id = $1`, id))
		if err != nil {
			return err
		}

		tag, err := q.Exec(ctx, `
			UPDATE attendance
			SET clock_in_at = $2, clock_out_at = $3, status = $4, note = NULLIF($5, ''),
			    late_minutes = $6, clock_in_source = CASE WHEN $2 IS NOT NULL THEN 'manual' ELSE clock_in_source END,
			    clock_out_source = CASE WHEN $3 IS NOT NULL THEN 'manual' ELSE clock_out_source END,
			    worked_minutes = CASE WHEN $2 IS NOT NULL AND $3 IS NOT NULL
			                          THEN GREATEST(0, EXTRACT(EPOCH FROM ($3 - $2))::int / 60)
			                          ELSE worked_minutes END,
			    updated_at = now()
			WHERE id = $1`,
			id, patch.ClockIn, patch.ClockOut, patch.Status, patch.Note, patch.LateMinutes)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}

		after, err := scanRecord(q.QueryRow(ctx, recordSelect+` WHERE a.id = $1`, id))
		if err != nil {
			return err
		}
		return insertCorrection(ctx, q, correctionRow{
			tenantID:     tenantID,
			attendanceID: &id,
			employeeID:   before.EmployeeID,
			workDate:     before.WorkDate,
			kind:         "hr_edit",
			reason:       patch.Reason,
			before:       recordSnapshot(before),
			after:        recordSnapshot(after),
			status:       "applied",
			requestedBy:  actor.ID,
		})
	})
}

type RecordPatch struct {
	ClockIn     *time.Time
	ClockOut    *time.Time
	Status      string
	LateMinutes int
	Note        string
	Reason      string
}

// ---------------------------------------------------------------- corrections

func (s *Store) RequestCorrection(ctx context.Context, tenantID, employeeID, userID int64, workDate time.Time, reason, note string, clockIn, clockOut *time.Time) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		attendanceID, err := findAttendanceID(ctx, q, employeeID, workDate)
		if err != nil {
			return err
		}
		requested := map[string]any{"clock_in_at": clockIn, "clock_out_at": clockOut, "note": note}
		requestedUser := userID
		return insertCorrection(ctx, q, correctionRow{
			tenantID:     tenantID,
			attendanceID: attendanceID,
			employeeID:   employeeID,
			workDate:     workDate,
			kind:         "request",
			reason:       reason,
			after:        requested,
			status:       "pending",
			requestedBy:  &requestedUser,
		})
	})
}

func (s *Store) ListCorrections(ctx context.Context, tenantID int64, status string) ([]Correction, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Correction, error) {
		rows, err := q.Query(ctx, `
			SELECT c.id, c.attendance_id, c.employee_id, e.name, c.work_date, c.kind,
			       coalesce(c.reason, ''), c.status, coalesce(u.name, 'Sistem'), coalesce(c.decided_note, ''),
			       c.created_at, c.before, c.after
			FROM attendance_corrections c
			JOIN employees e ON e.id = c.employee_id
			LEFT JOIN users u ON u.id = c.requested_by
			WHERE ($1 = '' OR c.status = $1)
			ORDER BY c.status, c.created_at DESC
			LIMIT 100`, status)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Correction
		for rows.Next() {
			var c Correction
			if err := rows.Scan(&c.ID, &c.AttendanceID, &c.EmployeeID, &c.EmployeeNm, &c.WorkDate, &c.Kind,
				&c.Reason, &c.Status, &c.RequestedBy, &c.DecidedNote, &c.CreatedAt, &c.Before, &c.After); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	})
}

// DecideCorrection approves (applying the requested times) or rejects a request.
func (s *Store) DecideCorrection(ctx context.Context, tenantID, id int64, actor ActorInfo, approve bool, note string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			employeeID   int64
			workDate     time.Time
			status       string
			attendanceID *int64
			afterRaw     []byte
		)
		if err := q.QueryRow(ctx, `
			SELECT employee_id, work_date, status, attendance_id, after
			FROM attendance_corrections WHERE id = $1 AND kind = 'request' FOR UPDATE`, id).
			Scan(&employeeID, &workDate, &status, &attendanceID, &afterRaw); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status != "pending" {
			return ErrAlreadyDone
		}

		if approve {
			patch, err := patchFromCorrection(afterRaw)
			if err != nil {
				return err
			}
			if attendanceID == nil {
				// No record yet for that day: create a manual one.
				if _, err := q.Exec(ctx, `
					INSERT INTO attendance (tenant_id, employee_id, work_date, status, clock_in_at, clock_out_at,
					                        clock_in_source, clock_out_source, note)
					VALUES ($1, $2, $3::date, 'present', $4, $5, 'manual', 'manual', $6)
					ON CONFLICT (tenant_id, employee_id, work_date) DO UPDATE
					SET clock_in_at = EXCLUDED.clock_in_at, clock_out_at = EXCLUDED.clock_out_at,
					    clock_in_source = 'manual', clock_out_source = 'manual', note = EXCLUDED.note,
					    updated_at = now()`,
					tenantID, employeeID, workDate.Format("2006-01-02"), patch.ClockIn, patch.ClockOut, patch.Note); err != nil {
					return err
				}
			} else {
				if err := applyPatch(ctx, q, *attendanceID, patch); err != nil {
					return err
				}
			}
		}

		finalStatus := "rejected"
		if approve {
			finalStatus = "approved"
		}
		if _, err := q.Exec(ctx, `
			UPDATE attendance_corrections
			SET status = $2, decided_by = $3, decided_at = now(), decided_note = NULLIF($4, '')
			WHERE id = $1`, id, finalStatus, actor.ID, note); err != nil {
			return err
		}
		return recordAudit(ctx, q, tenantID, actor, "hr.attendance.correct", employeeID, finalStatus, note)
	})
}

func (s *Store) PendingCorrections(ctx context.Context, tenantID int64) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var count int
		err := q.QueryRow(ctx, `SELECT count(*) FROM attendance_corrections WHERE status = 'pending'`).Scan(&count)
		return count, err
	})
}

// MarkLeaveInTx stamps an approved leave/sick day inside the caller's
// transaction. A day with a real clock-in is never overwritten — approved leave
// must not erase work the employee actually did.
func (s *Store) MarkLeaveInTx(ctx context.Context, q db.Querier, tenantID, employeeID int64, date time.Time, status string) error {
	_, err := q.Exec(ctx, `
		INSERT INTO attendance (tenant_id, employee_id, work_date, status, note)
		VALUES ($1, $2, $3::date, $4, 'Dari pengajuan cuti yang disetujui')
		ON CONFLICT (tenant_id, employee_id, work_date) DO UPDATE
		SET status = EXCLUDED.status, updated_at = now()
		WHERE attendance.clock_in_at IS NULL`,
		tenantID, employeeID, date.Format("2006-01-02"), status)
	return err
}

// ---------------------------------------------------------------- files

// CreateFile registers an uploaded binary and returns its id.
func (s *Store) CreateFile(ctx context.Context, tenantID int64, userID int64, key, name, mime, kind string, size int64) (int64, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		var id int64
		err := q.QueryRow(ctx, `
			INSERT INTO files (tenant_id, storage_key, original_name, mime, size_bytes, kind, uploaded_by)
			VALUES ($1, $2, NULLIF($3, ''), $4, $5, $6, $7)
			RETURNING id`, tenantID, key, name, mime, size, kind, userID).Scan(&id)
		return id, err
	})
}

type FileInfo struct {
	ID         int64
	StorageKey string
	Mime       string
	Name       string
	Kind       string
	Size       int64
	UploadedBy *int64
}

func (s *Store) GetFile(ctx context.Context, tenantID, id int64) (FileInfo, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (FileInfo, error) {
		var f FileInfo
		err := q.QueryRow(ctx, `
			SELECT id, storage_key, mime, coalesce(original_name, ''), kind, size_bytes, uploaded_by
			FROM files WHERE id = $1`, id).
			Scan(&f.ID, &f.StorageKey, &f.Mime, &f.Name, &f.Kind, &f.Size, &f.UploadedBy)
		if errors.Is(err, pgx.ErrNoRows) {
			return FileInfo{}, ErrNotFound
		}
		return f, err
	})
}

// FileBelongsToEmployee reports whether the file is attached to that employee's
// attendance record (self-service access without HR permissions).
func (s *Store) FileBelongsToEmployee(ctx context.Context, tenantID, fileID, employeeID int64) (bool, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (bool, error) {
		var exists bool
		err := q.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM attendance
				WHERE employee_id = $1
				  AND (clock_in_selfie_id = $2 OR clock_out_selfie_id = $2)
			)`, employeeID, fileID).Scan(&exists)
		return exists, err
	})
}
