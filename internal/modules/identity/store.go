// Package identity owns tenants, users, roles, permissions and the audit trail.
package identity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"axerp/internal/platform/audit"
	"axerp/internal/platform/authz"
	"axerp/internal/platform/db"
)

var (
	ErrNotFound  = errors.New("identity: not found")
	ErrConflict  = errors.New("identity: conflict")
	ErrSystemRow = errors.New("identity: system role is protected")
)

type Store struct{ DB *db.DB }

type User struct {
	ID                 int64
	TenantID           int64
	Username           string
	Email              string
	Phone              string
	Name               string
	Initials           string
	IsActive           bool
	MustChangePassword bool
	LastLoginAt        *time.Time
	CreatedAt          time.Time
	RoleIDs            []int64
	RoleNames          []string
	RoleCodes          []string
	GrantKeys          []string
	DenyKeys           []string
}

type AuthRecord struct {
	ID                 int64
	TenantID           int64
	Username           string
	Name               string
	Initials           string
	PasswordHash       string
	IsActive           bool
	MustChangePassword bool
}

type Role struct {
	ID             int64
	Code           string
	Name           string
	Description    string
	IsSystem       bool
	PermissionKeys []string
	UserCount      int
}

type AuditRow struct {
	ID         int64
	CreatedAt  time.Time
	ActorName  string
	Action     string
	EntityType string
	EntityID   string
	Summary    string
	IP         string
}

type CreateUserInput struct {
	Username string
	Email    string
	Phone    string
	Name     string
	Password string // plaintext; hashed by the caller
	RoleIDs  []int64
}

type UpdateUserInput struct {
	Email    string
	Phone    string
	Name     string
	IsActive bool
	RoleIDs  []int64
}

// ---------------------------------------------------------------- auth (global)

// LookupForAuth runs the SECURITY DEFINER function, the only pre-auth read of
// the users table (RLS would otherwise hide it).
func (s *Store) LookupForAuth(ctx context.Context, username string) (AuthRecord, bool, error) {
	var rec AuthRecord
	err := s.DB.Pool.QueryRow(ctx, `
		SELECT id, tenant_id, username, name, initials, password_hash, is_active, must_change_password
		FROM auth_lookup_user($1)`, username).
		Scan(&rec.ID, &rec.TenantID, &rec.Username, &rec.Name, &rec.Initials,
			&rec.PasswordHash, &rec.IsActive, &rec.MustChangePassword)
	if errors.Is(err, pgx.ErrNoRows) {
		return AuthRecord{}, false, nil
	}
	if err != nil {
		return AuthRecord{}, false, err
	}
	return rec, true, nil
}

func (s *Store) RecordLoginAttempt(ctx context.Context, username, ip string, success bool) error {
	_, err := s.DB.Pool.Exec(ctx,
		`INSERT INTO login_attempts (username, ip, success) VALUES ($1, $2, $3)`,
		username, ip, success)
	return err
}

// RecentFailures counts failed attempts for a username or an IP inside the window.
func (s *Store) RecentFailures(ctx context.Context, username, ip string, window time.Duration) (int, error) {
	var count int
	err := s.DB.Pool.QueryRow(ctx, `
		SELECT count(*) FROM login_attempts
		WHERE success = false
		  AND created_at > now() - $3::interval
		  AND (lower(username) = lower($1) OR ($2 <> '' AND ip = $2))`,
		username, ip, fmt.Sprintf("%d seconds", int(window.Seconds()))).Scan(&count)
	return count, err
}

// TouchLogin stamps last_login_at; needs a tenant transaction because of RLS.
func (s *Store) TouchLogin(ctx context.Context, tenantID, userID int64) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		_, err := q.Exec(ctx, `UPDATE users SET last_login_at = now(), updated_at = now() WHERE id = $1`, userID)
		return err
	})
}

// EffectivePermissions loads the resolved permission set for a user.
func (s *Store) EffectivePermissions(ctx context.Context, tenantID, userID int64) (authz.Set, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (authz.Set, error) {
		return authz.Resolve(ctx, q, userID)
	})
}

// ---------------------------------------------------------------- users

const userSelect = `
	SELECT u.id, u.tenant_id, u.username, coalesce(u.email, ''), coalesce(u.phone, ''), u.name,
	       coalesce(u.initials, ''), u.is_active, u.must_change_password, u.last_login_at, u.created_at,
	       coalesce(array_agg(DISTINCT ur.role_id) FILTER (WHERE ur.role_id IS NOT NULL), '{}'),
	       coalesce(array_agg(DISTINCT r.name) FILTER (WHERE r.id IS NOT NULL), '{}'),
	       coalesce(array_agg(DISTINCT r.code) FILTER (WHERE r.code IS NOT NULL), '{}')
	FROM users u
	LEFT JOIN user_roles ur ON ur.user_id = u.id
	LEFT JOIN roles r ON r.id = ur.role_id
	WHERE u.deleted_at IS NULL`

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.TenantID, &u.Username, &u.Email, &u.Phone, &u.Name, &u.Initials,
		&u.IsActive, &u.MustChangePassword, &u.LastLoginAt, &u.CreatedAt, &u.RoleIDs, &u.RoleNames, &u.RoleCodes)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func (s *Store) ListUsers(ctx context.Context, tenantID int64, search string, limit, offset int) ([]User, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]User, error) {
		rows, err := q.Query(ctx, userSelect+`
			AND ($1 = '' OR u.name ILIKE '%' || $1 || '%' OR u.username ILIKE '%' || $1 || '%'
			     OR coalesce(u.email, '') ILIKE '%' || $1 || '%')
			GROUP BY u.id
			ORDER BY u.is_active DESC, u.name
			LIMIT CASE WHEN $2 > 0 THEN $2 ELSE NULL END OFFSET $3`, search, limit, offset)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var users []User
		for rows.Next() {
			u, err := scanUser(rows)
			if err != nil {
				return nil, err
			}
			users = append(users, u)
		}
		return users, rows.Err()
	})
}

// CountUsers mirrors ListUsers so the pager's total matches the search.
func (s *Store) CountUsers(ctx context.Context, tenantID int64, search string) (int, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int, error) {
		var total int
		err := q.QueryRow(ctx, `
			SELECT count(*) FROM users u
			WHERE ($1 = '' OR u.name ILIKE '%' || $1 || '%' OR u.username ILIKE '%' || $1 || '%'
			     OR coalesce(u.email, '') ILIKE '%' || $1 || '%')`, search).Scan(&total)
		return total, err
	})
}

func (s *Store) GetUser(ctx context.Context, tenantID, id int64) (User, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (User, error) {
		u, err := scanUser(q.QueryRow(ctx, userSelect+` AND u.id = $1 GROUP BY u.id`, id))
		if err != nil {
			return User{}, err
		}
		grants, denies, err := listOverrides(ctx, q, id)
		if err != nil {
			return User{}, err
		}
		u.GrantKeys, u.DenyKeys = grants, denies
		return u, nil
	})
}

func (s *Store) CreateUser(ctx context.Context, tenantID int64, actor ActorInfo, in CreateUserInput, passwordHash string) (int64, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		var id int64
		err := q.QueryRow(ctx, `
			INSERT INTO users (tenant_id, username, email, phone, name, initials, password_hash, must_change_password)
			VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5, $6, $7, true)
			RETURNING id`,
			tenantID, in.Username, in.Email, in.Phone, in.Name, initialsOf(in.Name), passwordHash).Scan(&id)
		if err != nil {
			if isUniqueViolation(err) {
				return 0, ErrConflict
			}
			return 0, err
		}
		if err := replaceUserRoles(ctx, q, tenantID, id, in.RoleIDs); err != nil {
			return 0, err
		}
		return id, audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "user.create", EntityType: "user", EntityID: fmt.Sprint(id),
			Summary: "Menambah pengguna " + in.Name + " (@" + in.Username + ")",
			After:   map[string]any{"username": in.Username, "name": in.Name, "roles": in.RoleIDs},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) UpdateUser(ctx context.Context, tenantID, id int64, actor ActorInfo, in UpdateUserInput) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		before, err := scanUser(q.QueryRow(ctx, userSelect+` AND u.id = $1 GROUP BY u.id`, id))
		if err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			UPDATE users SET email = NULLIF($2, ''), phone = NULLIF($3, ''), name = $4,
			                 is_active = $5, updated_at = now()
			WHERE id = $1`, id, in.Email, in.Phone, in.Name, in.IsActive); err != nil {
			return err
		}
		if err := replaceUserRoles(ctx, q, tenantID, id, in.RoleIDs); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "user.update", EntityType: "user", EntityID: fmt.Sprint(id),
			Summary: "Memperbarui pengguna " + in.Name,
			Before:  map[string]any{"name": before.Name, "email": before.Email, "phone": before.Phone, "is_active": before.IsActive, "roles": before.RoleIDs},
			After:   map[string]any{"name": in.Name, "email": in.Email, "phone": in.Phone, "is_active": in.IsActive, "roles": in.RoleIDs},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) SetPassword(ctx context.Context, tenantID, id int64, actor ActorInfo, hash string, mustChange bool, summary string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `
			UPDATE users SET password_hash = $2, must_change_password = $3, updated_at = now()
			WHERE id = $1`, id, hash, mustChange)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "user.password", EntityType: "user", EntityID: fmt.Sprint(id),
			Summary: summary, IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) SetUserOverrides(ctx context.Context, tenantID, userID int64, actor ActorInfo, grants, denies []string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if _, err := q.Exec(ctx, `DELETE FROM user_permissions WHERE user_id = $1`, userID); err != nil {
			return err
		}
		for _, key := range grants {
			if _, err := q.Exec(ctx, `
				INSERT INTO user_permissions (tenant_id, user_id, permission_key, effect)
				VALUES ($1, $2, $3, 'grant')`, tenantID, userID, key); err != nil {
				return err
			}
		}
		for _, key := range denies {
			if _, err := q.Exec(ctx, `
				INSERT INTO user_permissions (tenant_id, user_id, permission_key, effect)
				VALUES ($1, $2, $3, 'deny')`, tenantID, userID, key); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "user.permissions", EntityType: "user", EntityID: fmt.Sprint(userID),
			Summary: fmt.Sprintf("Mengubah hak akses khusus (%d tambahan, %d pengecualian)", len(grants), len(denies)),
			After:   map[string]any{"grants": grants, "denies": denies},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func replaceUserRoles(ctx context.Context, q db.Querier, tenantID, userID int64, roleIDs []int64) error {
	if _, err := q.Exec(ctx, `DELETE FROM user_roles WHERE user_id = $1`, userID); err != nil {
		return err
	}
	for _, roleID := range roleIDs {
		if _, err := q.Exec(ctx, `
			INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`,
			tenantID, userID, roleID); err != nil {
			return err
		}
	}
	return nil
}

func listOverrides(ctx context.Context, q db.Querier, userID int64) (grants, denies []string, err error) {
	rows, err := q.Query(ctx, `SELECT permission_key, effect FROM user_permissions WHERE user_id = $1 ORDER BY permission_key`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, effect string
		if err := rows.Scan(&key, &effect); err != nil {
			return nil, nil, err
		}
		if effect == "deny" {
			denies = append(denies, key)
		} else {
			grants = append(grants, key)
		}
	}
	return grants, denies, rows.Err()
}

// ---------------------------------------------------------------- roles

func (s *Store) ListRoles(ctx context.Context, tenantID int64) ([]Role, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) ([]Role, error) {
		rows, err := q.Query(ctx, `
			SELECT r.id, r.code, r.name, coalesce(r.description, ''), r.is_system,
			       coalesce(array_agg(rp.permission_key) FILTER (WHERE rp.permission_key IS NOT NULL), '{}'),
			       (SELECT count(*) FROM user_roles ur WHERE ur.role_id = r.id)
			FROM roles r
			LEFT JOIN role_permissions rp ON rp.role_id = r.id
			GROUP BY r.id
			ORDER BY r.is_system DESC, r.id`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var roles []Role
		for rows.Next() {
			var r Role
			if err := rows.Scan(&r.ID, &r.Code, &r.Name, &r.Description, &r.IsSystem, &r.PermissionKeys, &r.UserCount); err != nil {
				return nil, err
			}
			roles = append(roles, r)
		}
		return roles, rows.Err()
	})
}

func (s *Store) CreateRole(ctx context.Context, tenantID int64, actor ActorInfo, code, name, description string) (int64, error) {
	return db.InTenant(ctx, s.DB, tenantID, func(q db.Querier) (int64, error) {
		var id int64
		err := q.QueryRow(ctx, `
			INSERT INTO roles (tenant_id, code, name, description) VALUES ($1, $2, $3, NULLIF($4, ''))
			RETURNING id`, tenantID, code, name, description).Scan(&id)
		if err != nil {
			if isUniqueViolation(err) {
				return 0, ErrConflict
			}
			return 0, err
		}
		return id, audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "role.create", EntityType: "role", EntityID: fmt.Sprint(id),
			Summary: "Menambah peran " + name + " (" + code + ")",
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) UpdateRole(ctx context.Context, tenantID, id int64, actor ActorInfo, name, description string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `
			UPDATE roles SET name = $2, description = NULLIF($3, ''), updated_at = now() WHERE id = $1`,
			id, name, description)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "role.update", EntityType: "role", EntityID: fmt.Sprint(id),
			Summary: "Memperbarui peran " + name, IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) DeleteRole(ctx context.Context, tenantID, id int64, actor ActorInfo) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var isSystem bool
		var name string
		if err := q.QueryRow(ctx, `SELECT is_system, name FROM roles WHERE id = $1`, id).Scan(&isSystem, &name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if isSystem {
			return ErrSystemRow
		}
		var inUse int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM user_roles WHERE role_id = $1`, id).Scan(&inUse); err != nil {
			return err
		}
		if inUse > 0 {
			return fmt.Errorf("%w: peran masih dipakai %d pengguna", ErrConflict, inUse)
		}
		if _, err := q.Exec(ctx, `DELETE FROM roles WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "role.delete", EntityType: "role", EntityID: fmt.Sprint(id),
			Summary: "Menghapus peran " + name, IP: actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

func (s *Store) SetRolePermissions(ctx context.Context, tenantID, roleID int64, actor ActorInfo, keys []string) error {
	return s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		var name string
		var isSystem bool
		if err := q.QueryRow(ctx, `SELECT name, is_system FROM roles WHERE id = $1`, roleID).Scan(&name, &isSystem); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if isSystem && strings.EqualFold(name, "owner") {
			return ErrSystemRow
		}
		if _, err := q.Exec(ctx, `DELETE FROM role_permissions WHERE role_id = $1`, roleID); err != nil {
			return err
		}
		for _, key := range keys {
			if _, err := q.Exec(ctx, `
				INSERT INTO role_permissions (tenant_id, role_id, permission_key) VALUES ($1, $2, $3)`,
				tenantID, roleID, key); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, audit.Entry{
			TenantID: tenantID, ActorID: actor.ID, ActorName: actor.Name,
			Action: "role.permissions", EntityType: "role", EntityID: fmt.Sprint(roleID),
			Summary: fmt.Sprintf("Mengubah hak akses peran %s (%d izin)", name, len(keys)),
			After:   map[string]any{"permissions": keys},
			IP:      actor.IP, UserAgent: actor.UserAgent,
		})
	})
}

// ---------------------------------------------------------------- audit

type AuditFilter struct {
	Search   string
	Page     int
	PageSize int
}

func (s *Store) AuditPage(ctx context.Context, tenantID int64, f AuditFilter) (rows []AuditRow, total int, err error) {
	if f.PageSize <= 0 {
		f.PageSize = 25
	}
	if f.Page < 1 {
		f.Page = 1
	}
	err = s.DB.WithTenant(ctx, tenantID, func(q db.Querier) error {
		if err := q.QueryRow(ctx, `
			SELECT count(*) FROM audit_logs
			WHERE ($1 = '' OR action ILIKE '%' || $1 || '%' OR entity_type ILIKE '%' || $1 || '%'
			       OR coalesce(summary, '') ILIKE '%' || $1 || '%' OR coalesce(actor_name, '') ILIKE '%' || $1 || '%')`,
			f.Search).Scan(&total); err != nil {
			return err
		}
		res, err := q.Query(ctx, `
			SELECT id, created_at, coalesce(actor_name, 'Sistem'), action, entity_type,
			       coalesce(entity_id, ''), coalesce(summary, ''), coalesce(ip, '')
			FROM audit_logs
			WHERE ($1 = '' OR action ILIKE '%' || $1 || '%' OR entity_type ILIKE '%' || $1 || '%'
			       OR coalesce(summary, '') ILIKE '%' || $1 || '%' OR coalesce(actor_name, '') ILIKE '%' || $1 || '%')
			ORDER BY created_at DESC, id DESC
			LIMIT $2 OFFSET $3`, f.Search, f.PageSize, (f.Page-1)*f.PageSize)
		if err != nil {
			return err
		}
		defer res.Close()
		for res.Next() {
			var a AuditRow
			if err := res.Scan(&a.ID, &a.CreatedAt, &a.ActorName, &a.Action, &a.EntityType, &a.EntityID, &a.Summary, &a.IP); err != nil {
				return err
			}
			rows = append(rows, a)
		}
		return res.Err()
	})
	return rows, total, err
}

// ---------------------------------------------------------------- helpers

type ActorInfo struct {
	ID        *int64
	Name      string
	IP        string
	UserAgent string
}

func initialsOf(name string) string {
	fields := strings.Fields(name)
	switch len(fields) {
	case 0:
		return ""
	case 1:
		runes := []rune(fields[0])
		if len(runes) >= 2 {
			return strings.ToUpper(string(runes[:2]))
		}
		return strings.ToUpper(fields[0])
	default:
		first := []rune(fields[0])
		last := []rune(fields[len(fields)-1])
		return strings.ToUpper(string(first[:1]) + string(last[:1]))
	}
}

func isUniqueViolation(err error) bool {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		return pgErr.SQLState() == "23505"
	}
	return false
}
