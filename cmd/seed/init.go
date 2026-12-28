package main

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"os"
	"strings"

	"axerp/internal/platform/auth"
	"axerp/internal/platform/db"
)

// initialise prepares a real installation. Unlike the demo seed it creates no people,
// customers or money, and no account with a known password.
//
// It also runs on every update. By then the company owns its data, so everything below
// the check for existing users is left exactly as the company made it.
func initialise(ctx context.Context, d *db.DB, tenantID int64, roleIDs map[string]int64) error {
	var users int
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE tenant_id = $1`, tenantID).Scan(&users); err != nil {
		return err
	}
	if users > 0 {
		return nil
	}

	for _, step := range []struct {
		name string
		run  func(context.Context, *db.DB, int64) error
	}{
		{"settings", seedSettings},
		{"departments, positions and shifts", seedHRMaster},
		{"approval flows", seedApprovalFlows},
		{"payroll components", seedPayrollComponents},
		{"WhatsApp templates", seedTemplates},
		{"cash categories", seedCashCategories},
	} {
		if err := step.run(ctx, d, tenantID); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	// Last, because an account is what marks the installation as finished.
	return createOwner(ctx, d, tenantID, roleIDs["owner"])
}

// createOwner makes the first account. Its password has to be changed at the first login.
func createOwner(ctx context.Context, d *db.DB, tenantID, roleID int64) error {
	username := strings.ToLower(strings.TrimSpace(os.Getenv("ADMIN_USERNAME")))
	if username == "" {
		username = "owner"
	}
	password := os.Getenv("ADMIN_PASSWORD")
	generated := password == ""
	if generated {
		b := make([]byte, 10)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		password = strings.ToLower(base32.StdEncoding.EncodeToString(b))
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}

	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, name, initials, password_hash, must_change_password)
		VALUES ($1, $2, 'Owner', 'OW', $3, true)
		RETURNING id`, tenantID, username, hash).Scan(&id); err != nil {
		return fmt.Errorf("owner account: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_roles (tenant_id, user_id, role_id) VALUES ($1, $2, $3)`,
		tenantID, id, roleID); err != nil {
		return fmt.Errorf("owner role: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	fmt.Println("==================================================")
	fmt.Println(" First login")
	fmt.Println("   username:", username)
	if generated {
		fmt.Println("   password:", password)
	} else {
		fmt.Println("   password: the one from ADMIN_PASSWORD")
	}
	fmt.Println(" A new password is asked for after signing in.")
	fmt.Println("==================================================")
	return nil
}
