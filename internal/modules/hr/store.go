// Package hr owns employees, departments, positions and shift assignments.
package hr

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/db"
)

var (
	ErrNotFound = errors.New("hr: not found")
	ErrConflict = errors.New("hr: conflict")
	ErrInUse    = errors.New("hr: still in use")
)

type Store struct{ DB *db.DB }

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

type Department struct {
	ID   int64
	Name string
	Code string
}

type Position struct {
	ID             int64
	Name           string
	DepartmentID   *int64
	DepartmentName string
}

type Shift struct {
	ID           int64
	Name         string
	StartTime    string // HH:MM
	EndTime      string // HH:MM
	GraceMinutes int
	WorkDays     string // ISO weekdays CSV, e.g. "1,2,3,4,5"
	Active       bool
}

type Employee struct {
	ID             int64
	UserID         *int64
	Username       string
	EmployeeNo     string
	Name           string
	Nickname       string
	Email          string
	Phone          string
	PositionID     *int64
	PositionName   string
	DepartmentID   *int64
	DepartmentName string
	Type           string
	JoinDate       time.Time
	EndDate        *time.Time
	BaseSalary     int64
	BankAccount    string
	NPWP           string
	Status         string
	Notes          string
	ShiftID        *int64
	ShiftName      string
	ShiftStart     string
	ShiftEnd       string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type EmployeeFilter struct {
	Search       string
	DepartmentID int64
	Status       string
	Type         string
	Limit        int
	Offset       int
}

type EmployeeInput struct {
	UserID       *int64
	Name         string
	Nickname     string
	Email        string
	Phone        string
	PositionID   *int64
	DepartmentID *int64
	Type         string
	JoinDate     string // YYYY-MM-DD
	EndDate      string
	BaseSalary   int64
	BankAccount  string
	NPWP         string
	Status       string
	Notes        string
}

// EmployeeTypeLabel maps the stored enum to Indonesian labels.
func EmployeeTypeLabel(t string) string {
	switch t {
	case "permanent":
		return "Karyawan Tetap"
	case "contract":
		return "Kontrak"
	case "freelance":
		return "Freelance"
	case "intern":
		return "Magang"
	default:
		return t
	}
}

func StatusLabel(s string) string {
	switch s {
	case "active":
		return "Aktif"
	case "inactive":
		return "Nonaktif"
	case "resigned":
		return "Resign"
	default:
		return s
	}
}

func StatusTone(s string) string {
	switch s {
	case "active":
		return "success"
	case "inactive":
		return "neutral"
	case "resigned":
		return "warning"
	default:
		return "neutral"
	}
}

// WorkDaysLabel renders the CSV of ISO weekdays as a readable range.
func WorkDaysLabel(csv string) string {
	names := map[string]string{"1": "Sen", "2": "Sel", "3": "Rab", "4": "Kam", "5": "Jum", "6": "Sab", "7": "Min"}
	if csv == "1,2,3,4,5" {
		return "Sen–Jum"
	}
	if csv == "1,2,3,4,5,6" {
		return "Sen–Sab"
	}
	if csv == "1,2,3,4,5,6,7" {
		return "Setiap hari"
	}
	out := ""
	for i, part := range splitCSV(csv) {
		if i > 0 {
			out += ", "
		}
		out += names[part]
	}
	if out == "" {
		return "—"
	}
	return out
}

func splitCSV(s string) []string {
	var out []string
	current := ""
	for _, r := range s {
		if r == ',' {
			if current != "" {
				out = append(out, current)
			}
			current = ""
			continue
		}
		current += string(r)
	}
	if current != "" {
		out = append(out, current)
	}
	return out
}

// ---------------------------------------------------------------- departments

func (s *Store) ListDepartments(ctx context.Context, tenantID int64) ([]Department, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Department, error) {
		rows, err := q.Query(ctx, `SELECT id, name, coalesce(code, '') FROM departments ORDER BY name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Department
		for rows.Next() {
			var d Department
			if err := rows.Scan(&d.ID, &d.Name, &d.Code); err != nil {
				return nil, err
			}
			out = append(out, d)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveDepartment(ctx context.Context, tenantID int64, actor ActorInfo, id int64, name, code string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if id == 0 {
			if err := q.QueryRow(ctx, `
				INSERT INTO departments (tenant_id, name, code) VALUES ($1, $2, NULLIF($3, ''))
				RETURNING id`, tenantID, name, code).Scan(&id); err != nil {
				return mapConflict(err)
			}
			return audit.Record(ctx, q, audit.Entry{
				TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
				Action: "hr.department.create", EntityType: "department", EntityID: fmt.Sprint(id),
				Summary: "Menambah departemen " + name, IP: actor.IP, UserAgent: actor.UserAgent,
			})
		}
		tag, err := q.Exec(ctx, `
			UPDATE departments SET name = $2, code = NULLIF($3, ''), updated_at = now() WHERE id = $1`,
			id, name, code)
		if err != nil {
			return mapConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.department.update", EntityType: "department", EntityID: fmt.Sprint(id),
			Summary: "Memperbarui departemen " + name, IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) DeleteDepartment(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var employees int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM employees WHERE department_id = $1 AND deleted_at IS NULL`, id).Scan(&employees); err != nil {
			return err
		}
		if employees > 0 {
			return fmt.Errorf("%w: departemen dipakai %d karyawan", ErrInUse, employees)
		}
		tag, err := q.Exec(ctx, `DELETE FROM departments WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.department.delete", EntityType: "department", EntityID: fmt.Sprint(id),
			Summary: "Menghapus departemen", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ---------------------------------------------------------------- positions

func (s *Store) ListPositions(ctx context.Context, tenantID int64) ([]Position, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Position, error) {
		rows, err := q.Query(ctx, `
			SELECT p.id, p.name, p.department_id, coalesce(d.name, '')
			FROM positions p
			LEFT JOIN departments d ON d.id = p.department_id
			ORDER BY p.name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Position
		for rows.Next() {
			var p Position
			if err := rows.Scan(&p.ID, &p.Name, &p.DepartmentID, &p.DepartmentName); err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, rows.Err()
	})
}

func (s *Store) SavePosition(ctx context.Context, tenantID int64, actor ActorInfo, id int64, name string, departmentID *int64) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if id == 0 {
			if err := q.QueryRow(ctx, `
				INSERT INTO positions (tenant_id, name, department_id) VALUES ($1, $2, $3)
				RETURNING id`, tenantID, name, departmentID).Scan(&id); err != nil {
				return mapConflict(err)
			}
			return audit.Record(ctx, q, audit.Entry{
				TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
				Action: "hr.position.create", EntityType: "position", EntityID: fmt.Sprint(id),
				Summary: "Menambah jabatan " + name, IP: actor.IP, UserAgent: actor.UserAgent,
			})
		}
		tag, err := q.Exec(ctx, `
			UPDATE positions SET name = $2, department_id = $3, updated_at = now() WHERE id = $1`,
			id, name, departmentID)
		if err != nil {
			return mapConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.position.update", EntityType: "position", EntityID: fmt.Sprint(id),
			Summary: "Memperbarui jabatan " + name, IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) DeletePosition(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var employees int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM employees WHERE position_id = $1 AND deleted_at IS NULL`, id).Scan(&employees); err != nil {
			return err
		}
		if employees > 0 {
			return fmt.Errorf("%w: jabatan dipakai %d karyawan", ErrInUse, employees)
		}
		tag, err := q.Exec(ctx, `DELETE FROM positions WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.position.delete", EntityType: "position", EntityID: fmt.Sprint(id),
			Summary: "Menghapus jabatan", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ---------------------------------------------------------------- shifts

func (s *Store) ListShifts(ctx context.Context, tenantID int64) ([]Shift, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Shift, error) {
		rows, err := q.Query(ctx, `
			SELECT id, name, to_char(start_time, 'HH24:MI'), to_char(end_time, 'HH24:MI'),
			       grace_minutes, work_days, active
			FROM shifts ORDER BY start_time, name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Shift
		for rows.Next() {
			var sh Shift
			if err := rows.Scan(&sh.ID, &sh.Name, &sh.StartTime, &sh.EndTime, &sh.GraceMinutes, &sh.WorkDays, &sh.Active); err != nil {
				return nil, err
			}
			out = append(out, sh)
		}
		return out, rows.Err()
	})
}

func (s *Store) SaveShift(ctx context.Context, tenantID int64, actor ActorInfo, sh Shift) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if sh.ID == 0 {
			if err := q.QueryRow(ctx, `
				INSERT INTO shifts (tenant_id, name, start_time, end_time, grace_minutes, work_days, active)
				VALUES ($1, $2, $3::time, $4::time, $5, $6, $7)
				RETURNING id`,
				tenantID, sh.Name, sh.StartTime, sh.EndTime, sh.GraceMinutes, sh.WorkDays, sh.Active).Scan(&sh.ID); err != nil {
				return mapConflict(err)
			}
			return audit.Record(ctx, q, audit.Entry{
				TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
				Action: "hr.shift.create", EntityType: "shift", EntityID: fmt.Sprint(sh.ID),
				Summary: "Menambah shift " + sh.Name, After: sh, IP: actor.IP, UserAgent: actor.UserAgent,
			})
		}
		tag, err := q.Exec(ctx, `
			UPDATE shifts SET name = $2, start_time = $3::time, end_time = $4::time,
			                  grace_minutes = $5, work_days = $6, active = $7, updated_at = now()
			WHERE id = $1`,
			sh.ID, sh.Name, sh.StartTime, sh.EndTime, sh.GraceMinutes, sh.WorkDays, sh.Active)
		if err != nil {
			return mapConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.shift.update", EntityType: "shift", EntityID: fmt.Sprint(sh.ID),
			Summary: "Memperbarui shift " + sh.Name, After: sh, IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) DeleteShift(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var assignments int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM employee_shifts WHERE shift_id = $1`, id).Scan(&assignments); err != nil {
			return err
		}
		if assignments > 0 {
			return fmt.Errorf("%w: shift masih dipakai %d penugasan", ErrInUse, assignments)
		}
		tag, err := q.Exec(ctx, `DELETE FROM shifts WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.shift.delete", EntityType: "shift", EntityID: fmt.Sprint(id),
			Summary: "Menghapus shift", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ---------------------------------------------------------------- employees

const employeeSelect = `
	SELECT e.id, e.user_id, coalesce(u.username, ''), e.employee_no, e.name, coalesce(e.nickname, ''),
	       coalesce(e.email, ''), coalesce(e.phone, ''),
	       e.position_id, coalesce(p.name, ''), e.department_id, coalesce(d.name, ''),
	       e.type, e.join_date, e.end_date, e.base_salary::bigint, coalesce(e.bank_account, ''),
	       coalesce(e.npwp, ''), e.status, coalesce(e.notes, ''),
	       es.shift_id, coalesce(sh.name, ''), coalesce(to_char(sh.start_time, 'HH24:MI'), ''),
	       coalesce(to_char(sh.end_time, 'HH24:MI'), ''),
	       e.created_at, e.updated_at
	FROM employees e
	LEFT JOIN users u ON u.id = e.user_id
	LEFT JOIN positions p ON p.id = e.position_id
	LEFT JOIN departments d ON d.id = e.department_id
	LEFT JOIN LATERAL (
		SELECT shift_id FROM employee_shifts
		WHERE employee_id = e.id AND effective_from <= CURRENT_DATE
		  AND (effective_to IS NULL OR effective_to >= CURRENT_DATE)
		ORDER BY effective_from DESC LIMIT 1
	) es ON true
	LEFT JOIN shifts sh ON sh.id = es.shift_id`

func scanEmployee(row pgx.Row) (Employee, error) {
	var e Employee
	err := row.Scan(&e.ID, &e.UserID, &e.Username, &e.EmployeeNo, &e.Name, &e.Nickname,
		&e.Email, &e.Phone, &e.PositionID, &e.PositionName, &e.DepartmentID, &e.DepartmentName,
		&e.Type, &e.JoinDate, &e.EndDate, &e.BaseSalary, &e.BankAccount, &e.NPWP, &e.Status, &e.Notes,
		&e.ShiftID, &e.ShiftName, &e.ShiftStart, &e.ShiftEnd, &e.CreatedAt, &e.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Employee{}, ErrNotFound
	}
	return e, err
}

func (s *Store) ListEmployees(ctx context.Context, tenantID int64, f EmployeeFilter) ([]Employee, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Employee, error) {
		rows, err := q.Query(ctx, employeeSelect+`
			WHERE e.deleted_at IS NULL
			  AND ($1 = '' OR e.name ILIKE '%' || $1 || '%' OR e.employee_no ILIKE '%' || $1 || '%'
			       OR coalesce(e.phone, '') ILIKE '%' || $1 || '%')
			  AND ($2 = 0 OR e.department_id = $2)
			  AND ($3 = '' OR e.status = $3)
			  AND ($4 = '' OR e.type = $4)
			ORDER BY e.name
			LIMIT CASE WHEN $5 > 0 THEN $5 ELSE NULL END OFFSET $6`, f.Search, f.DepartmentID, f.Status, f.Type, f.Limit, f.Offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []Employee
		for rows.Next() {
			e, err := scanEmployee(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, rows.Err()
	})
}

// CountEmployees mirrors ListEmployees so the pager's total matches the filter.
func (s *Store) CountEmployees(ctx context.Context, tenantID int64, f EmployeeFilter) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM employees e
			WHERE e.deleted_at IS NULL
			  AND ($1 = '' OR e.name ILIKE '%' || $1 || '%' OR e.employee_no ILIKE '%' || $1 || '%'
			       OR coalesce(e.phone, '') ILIKE '%' || $1 || '%')
			  AND ($2 = 0 OR e.department_id = $2)
			  AND ($3 = '' OR e.status = $3)
			  AND ($4 = '' OR e.type = $4)`,
			f.Search, f.DepartmentID, f.Status, f.Type).Scan(&total)
		return total, err
	})
}

func (s *Store) GetEmployee(ctx context.Context, tenantID, id int64) (Employee, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Employee, error) {
		return scanEmployee(q.QueryRow(ctx, employeeSelect+` WHERE e.id = $1 AND e.deleted_at IS NULL`, id))
	})
}

// GetEmployeeByUser powers the self-service view on the profile page.
func (s *Store) GetEmployeeByUser(ctx context.Context, tenantID, userID int64) (Employee, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (Employee, error) {
		return scanEmployee(q.QueryRow(ctx, employeeSelect+` WHERE e.user_id = $1 AND e.deleted_at IS NULL`, userID))
	})
}

// EnsureEmployeeForUser returns the employee record linked to a user account,
// creating a minimal one when there is none.
//
// Every user may submit leave, claims and kasbon (client rule), so a missing
// employee record must not be a dead end. The record is created with today's join
// date and the account's name, flagged in the notes so HR knows to complete it.
func (s *Store) EnsureEmployeeForUser(ctx context.Context, tenantID, userID int64, employeeType string, actor ActorInfo) (Employee, error) {
	existing, err := s.GetEmployeeByUser(ctx, tenantID, userID)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Employee{}, err
	}

	switch employeeType {
	case "contract", "freelance", "intern":
	default:
		employeeType = "permanent"
	}

	var newID int64
	err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var (
			name  string
			email string
			phone string
		)
		if err := q.QueryRow(ctx, `
			SELECT name, coalesce(email, ''), coalesce(phone, '')
			FROM users WHERE id = $1 AND tenant_id = $2`, userID, tenantID).
			Scan(&name, &email, &phone); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		employeeNo, err := nextEmployeeNo(ctx, q, tenantID)
		if err != nil {
			return err
		}

		if err := q.QueryRow(ctx, `
			INSERT INTO employees (tenant_id, user_id, employee_no, name, email, phone, type,
			                       join_date, status, notes)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7, CURRENT_DATE, 'active',
			        'Dibuat otomatis saat pengajuan pertama; mohon dilengkapi HR.')
			RETURNING id`,
			tenantID, userID, employeeNo, name, email, phone, employeeType).Scan(&newID); err != nil {
			return mapConflict(err)
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.employee.autocreate", EntityType: "employee", EntityID: fmt.Sprint(newID),
			Summary: fmt.Sprintf("Membuat data karyawan otomatis untuk akun %s (%s)", name, employeeNo),
			After:   map[string]any{"employee_no": employeeNo, "user_id": userID, "type": employeeType},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
	if err != nil {
		return Employee{}, err
	}
	return s.GetEmployee(ctx, tenantID, newID)
}

// ShiftForDate resolves the shift that was effective on a given date — the
// assignment attendance (M3) and payroll (M5) must both respect.
func (s *Store) ShiftForDate(ctx context.Context, tenantID, employeeID int64, date time.Time) (Shift, bool, error) {
	var (
		sh    Shift
		found bool
	)
	err := s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		err := q.QueryRow(ctx, `
			SELECT sh.id, sh.name, to_char(sh.start_time, 'HH24:MI'), to_char(sh.end_time, 'HH24:MI'),
			       sh.grace_minutes, sh.work_days, sh.active
			FROM employee_shifts es
			JOIN shifts sh ON sh.id = es.shift_id
			WHERE es.employee_id = $1
			  AND es.effective_from <= $2::date
			  AND (es.effective_to IS NULL OR es.effective_to >= $2::date)
			ORDER BY es.effective_from DESC, es.id DESC
			LIMIT 1`, employeeID, date.Format("2006-01-02")).
			Scan(&sh.ID, &sh.Name, &sh.StartTime, &sh.EndTime, &sh.GraceMinutes, &sh.WorkDays, &sh.Active)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	return sh, found, err
}

// IsWorkday reports whether the ISO weekday of date is in the shift's work_days.
func IsWorkday(workDaysCSV string, date time.Time) bool {
	iso := int(date.Weekday())
	if iso == 0 {
		iso = 7 // Go: Sunday=0, ISO: Sunday=7
	}
	return containsString(splitCSV(workDaysCSV), strconv.Itoa(iso))
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func (s *Store) CreateEmployee(ctx context.Context, tenantID int64, actor ActorInfo, in EmployeeInput) (int64, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		employeeNo, err := nextEmployeeNo(ctx, q, tenantID)
		if err != nil {
			return 0, err
		}

		var id int64
		if err := q.QueryRow(ctx, `
			INSERT INTO employees (tenant_id, user_id, employee_no, name, nickname, email, phone,
			                       position_id, department_id, type, join_date, end_date,
			                       base_salary, bank_account, npwp, status, notes)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''),
			        $8, $9, $10, $11::date, NULLIF($12, '')::date,
			        $13::numeric, NULLIF($14, ''), NULLIF($15, ''), $16, NULLIF($17, ''))
			RETURNING id`,
			tenantID, in.UserID, employeeNo, in.Name, in.Nickname, in.Email, in.Phone,
			in.PositionID, in.DepartmentID, in.Type, in.JoinDate, in.EndDate,
			in.BaseSalary, in.BankAccount, in.NPWP, in.Status, in.Notes).Scan(&id); err != nil {
			return 0, mapConflict(err)
		}

		return id, audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.employee.create", EntityType: "employee", EntityID: fmt.Sprint(id),
			Summary: "Menambah karyawan " + in.Name + " (" + employeeNo + ")",
			After:   map[string]any{"employee_no": employeeNo, "name": in.Name, "type": in.Type, "base_salary": in.BaseSalary},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) UpdateEmployee(ctx context.Context, tenantID, id int64, actor ActorInfo, in EmployeeInput) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		before, err := scanEmployee(q.QueryRow(ctx, employeeSelect+` WHERE e.id = $1 AND e.deleted_at IS NULL`, id))
		if err != nil {
			return err
		}

		tag, err := q.Exec(ctx, `
			UPDATE employees
			SET user_id = $2, name = $3, nickname = NULLIF($4, ''), email = NULLIF($5, ''),
			    phone = NULLIF($6, ''), position_id = $7, department_id = $8, type = $9,
			    join_date = $10::date, end_date = NULLIF($11, '')::date, base_salary = $12::numeric,
			    bank_account = NULLIF($13, ''), npwp = NULLIF($14, ''), status = $15,
			    notes = NULLIF($16, ''), updated_at = now()
			WHERE id = $1 AND deleted_at IS NULL`,
			id, in.UserID, in.Name, in.Nickname, in.Email, in.Phone, in.PositionID, in.DepartmentID,
			in.Type, in.JoinDate, in.EndDate, in.BaseSalary, in.BankAccount, in.NPWP, in.Status, in.Notes)
		if err != nil {
			return mapConflict(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}

		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.employee.update", EntityType: "employee", EntityID: fmt.Sprint(id),
			Summary: "Memperbarui karyawan " + in.Name,
			Before:  map[string]any{"name": before.Name, "type": before.Type, "status": before.Status, "base_salary": before.BaseSalary, "position_id": before.PositionID, "department_id": before.DepartmentID},
			After:   map[string]any{"name": in.Name, "type": in.Type, "status": in.Status, "base_salary": in.BaseSalary, "position_id": in.PositionID, "department_id": in.DepartmentID},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ArchiveEmployee soft-deletes (the record stays for payroll history).
func (s *Store) ArchiveEmployee(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `
			UPDATE employees SET deleted_at = now(), status = 'resigned', updated_at = now()
			WHERE id = $1 AND deleted_at IS NULL`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.employee.archive", EntityType: "employee", EntityID: fmt.Sprint(id),
			Summary: "Mengarsipkan karyawan", IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// SetEmployeeShift assigns a shift effective today, closing any open assignment.
func (s *Store) SetEmployeeShift(ctx context.Context, tenantID, employeeID, shiftID int64, effectiveFrom string, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if _, err := q.Exec(ctx, `
			UPDATE employee_shifts SET effective_to = ($2::date - INTERVAL '1 day')::date
			WHERE employee_id = $1 AND (effective_to IS NULL OR effective_to >= $2::date)`,
			employeeID, effectiveFrom); err != nil {
			return err
		}
		if shiftID == 0 {
			return audit.Record(ctx, q, audit.Entry{
				TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
				Action: "hr.employee.shift", EntityType: "employee", EntityID: fmt.Sprint(employeeID),
				Summary: "Menghentikan penugasan shift", IP: actor.IP, UserAgent: actor.UserAgent,
			})
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO employee_shifts (tenant_id, employee_id, shift_id, effective_from)
			VALUES ($1, $2, $3, $4::date)`, tenantID, employeeID, shiftID, effectiveFrom); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "hr.employee.shift", EntityType: "employee", EntityID: fmt.Sprint(employeeID),
			Summary: "Menetapkan shift baru", After: map[string]any{"shift_id": shiftID, "effective_from": effectiveFrom},
			IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ShiftHistory lists recent shift assignments for the employee detail page.
type ShiftAssignment struct {
	ID            int64
	ShiftName     string
	StartTime     string
	EndTime       string
	EffectiveFrom time.Time
	EffectiveTo   *time.Time
}

func (s *Store) ShiftHistory(ctx context.Context, tenantID, employeeID int64) ([]ShiftAssignment, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]ShiftAssignment, error) {
		rows, err := q.Query(ctx, `
			SELECT es.id, sh.name, to_char(sh.start_time, 'HH24:MI'), to_char(sh.end_time, 'HH24:MI'),
			       es.effective_from, es.effective_to
			FROM employee_shifts es
			JOIN shifts sh ON sh.id = es.shift_id
			WHERE es.employee_id = $1
			ORDER BY es.effective_from DESC, es.id DESC
			LIMIT 12`, employeeID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []ShiftAssignment
		for rows.Next() {
			var a ShiftAssignment
			if err := rows.Scan(&a.ID, &a.ShiftName, &a.StartTime, &a.EndTime, &a.EffectiveFrom, &a.EffectiveTo); err != nil {
				return nil, err
			}
			out = append(out, a)
		}
		return out, rows.Err()
	})
}

// ---------------------------------------------------------------- helpers

// nextEmployeeNo pulls the next number from the tenant's 'employee' sequence.
func nextEmployeeNo(ctx context.Context, q db.Querier, tenantID int64) (string, error) {
	var prefix string
	var padding int
	var number int64
	err := q.QueryRow(ctx, `
		UPDATE number_sequences SET next_number = next_number + 1
		WHERE tenant_id = $1 AND code = 'employee'
		RETURNING prefix, padding, next_number - 1`, tenantID).Scan(&prefix, &padding, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		// Sequence missing: fall back to a count-based number.
		if err := q.QueryRow(ctx, `SELECT count(*) + 1 FROM employees`).Scan(&number); err != nil {
			return "", err
		}
		prefix, padding = "EMP", 4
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
