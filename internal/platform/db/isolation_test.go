package db_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"axerp/internal/platform/db"
)

// The tenant-isolation suite. It needs a real database because the guarantee it checks
// — that Postgres itself hides another tenant's rows — cannot be tested in memory.
//
//	createdb axerp_test && psql -d postgres -f db/setup_test.sql
//	MIGRATE_DATABASE_URL=...axerp_test go run ./cmd/migrate && DATABASE_URL=...axerp_test go run ./cmd/seed
//	TEST_OWNER_URL=... TEST_APP_URL=... go test ./internal/platform/db/
//
// Without the two TEST_* variables the suite skips, so `go test ./...` stays green on a
// machine with no database.
const (
	envOwner = "TEST_OWNER_URL"
	envApp   = "TEST_APP_URL"
)

func TestRLSCoverage(t *testing.T) {
	owner, _, _, _ := fixture(t)

	rows, err := owner.Pool.Query(context.Background(), `
		SELECT c.relname,
		       c.relrowsecurity,
		       (SELECT count(*) FROM pg_policies p WHERE p.tablename = c.relname)
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relkind = 'r'
		  AND EXISTS (SELECT 1 FROM information_schema.columns col
		              WHERE col.table_schema = 'public' AND col.table_name = c.relname
		                AND col.column_name = 'tenant_id')
		ORDER BY c.relname`)
	if err != nil {
		t.Fatalf("list tenant tables: %v", err)
	}
	defer rows.Close()

	checked := 0
	for rows.Next() {
		var (
			table    string
			enabled  bool
			policies int
		)
		if err := rows.Scan(&table, &enabled, &policies); err != nil {
			t.Fatalf("scan: %v", err)
		}
		checked++
		if !enabled {
			t.Errorf("%s has a tenant_id column but RLS is not enabled — every tenant's rows are visible to every tenant", table)
		}
		if policies == 0 {
			t.Errorf("%s has RLS enabled but no policy, so it denies everything including the owner's own rows", table)
		}
	}
	if checked < 20 {
		t.Fatalf("only %d tenant tables found — the schema looks wrong or the query stopped working", checked)
	}
	t.Logf("%d tenant-scoped tables all have RLS enabled with a policy", checked)
}

func TestNoTenantContextSeesNothing(t *testing.T) {
	_, app, _, _ := fixture(t)
	tables := tenantTables(t, app)

	for _, table := range tables {
		var count int
		// No set_config('app.tenant_id') at all: current_tenant() is null, so every
		// policy must fail closed.
		if err := app.Pool.QueryRow(context.Background(),
			fmt.Sprintf("SELECT count(*) FROM %q", table)).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Errorf("%s returned %d rows with no tenant set — a missing tenant must see nothing", table, count)
		}
	}
	t.Logf("%d tables returned 0 rows without a tenant context", len(tables))
}

func TestCrossTenantReadsAreBlocked(t *testing.T) {
	owner, app, tenantA, tenantB := fixture(t)
	ctx := context.Background()

	for _, table := range tenantTables(t, app) {
		// Parity: with tenant A set, the app must see exactly what A owns. Without this
		// half, a policy that hid everything would also pass the isolation check.
		var mine, theirs, ownerMine int
		err := app.WithTenant(ctx, tenantA, func(q db.Querier) error {
			if err := q.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %q", table)).Scan(&mine); err != nil {
				return err
			}
			return q.QueryRow(ctx,
				fmt.Sprintf("SELECT count(*) FROM %q WHERE tenant_id = $1", table), tenantB).Scan(&theirs)
		})
		if err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if err := owner.Pool.QueryRow(ctx,
			fmt.Sprintf("SELECT count(*) FROM %q WHERE tenant_id = $1", table), tenantA).Scan(&ownerMine); err != nil {
			t.Fatalf("%s (owner count): %v", table, err)
		}

		if mine != ownerMine {
			t.Errorf("%s: tenant %d sees %d rows but owns %d — RLS is hiding rows it should show",
				table, tenantA, mine, ownerMine)
		}
		if theirs != 0 {
			t.Errorf("%s: tenant %d can read %d rows belonging to tenant %d — cross-tenant leak",
				table, tenantA, theirs, tenantB)
		}
	}
}

func TestCrossTenantWritesAreBlocked(t *testing.T) {
	_, app, tenantA, tenantB := fixture(t)
	ctx := context.Background()

	// An UPDATE or DELETE aimed at the other tenant's rows must touch nothing. The
	// values are no-ops, so a failure is a leak and a success changes no data.
	for _, table := range tenantTables(t, app) {
		var updated, deleted int64
		err := app.WithTenant(ctx, tenantA, func(q db.Querier) error {
			tag, err := q.Exec(ctx, fmt.Sprintf(
				"UPDATE %q SET tenant_id = tenant_id WHERE tenant_id = $1", table), tenantB)
			if err != nil {
				return err
			}
			updated = tag.RowsAffected()
			tag, err = q.Exec(ctx, fmt.Sprintf("DELETE FROM %q WHERE tenant_id = $1", table), tenantB)
			if err != nil {
				return err
			}
			deleted = tag.RowsAffected()
			return nil
		})
		if err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if updated != 0 || deleted != 0 {
			t.Errorf("%s: tenant %d changed %d and deleted %d rows of tenant %d",
				table, tenantA, updated, deleted, tenantB)
		}
	}
}

// ---------------------------------------------------------------- helpers

// tenantTables lists every table carrying a tenant_id, straight from the catalogue, so a
// new table is covered the moment it is migrated.
func tenantTables(t *testing.T, database *db.DB) []string {
	t.Helper()
	rows, err := database.Pool.Query(context.Background(), `
		SELECT table_name FROM information_schema.columns
		WHERE table_schema = 'public' AND column_name = 'tenant_id'
		ORDER BY table_name`)
	if err != nil {
		t.Fatalf("list tenant tables: %v", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, name)
	}
	if len(out) < 20 {
		t.Fatalf("found only %d tenant tables", len(out))
	}
	return out
}

// fixture connects both roles and guarantees a second tenant with data worth hiding.
func fixture(t *testing.T) (owner, app *db.DB, tenantA, tenantB int64) {
	t.Helper()
	ownerURL, appURL := os.Getenv(envOwner), os.Getenv(envApp)
	if ownerURL == "" || appURL == "" {
		t.Skipf("set %s and %s to run the isolation suite (see the file header)", envOwner, envApp)
	}

	ctx := context.Background()
	owner, err := db.New(ctx, ownerURL)
	if err != nil {
		t.Fatalf("connect owner: %v", err)
	}
	t.Cleanup(owner.Close)
	app, err = db.New(ctx, appURL)
	if err != nil {
		t.Fatalf("connect app: %v", err)
	}
	t.Cleanup(app.Close)

	if err := owner.Pool.QueryRow(ctx,
		`SELECT id FROM tenants ORDER BY id LIMIT 1`).Scan(&tenantA); err != nil {
		t.Fatalf("read tenant A: %v", err)
	}

	// A second tenant with a customer, so the cross-tenant checks have something real to
	// hide rather than comparing empty sets.
	if _, err := owner.Pool.Exec(ctx, `
		INSERT INTO tenants (name, slug, status) VALUES ('Isolation Tenant B', 'isolation-b', 'active')
		ON CONFLICT (slug) DO NOTHING`); err != nil {
		t.Fatalf("create tenant B: %v", err)
	}
	if err := owner.Pool.QueryRow(ctx,
		`SELECT id FROM tenants WHERE slug = 'isolation-b'`).Scan(&tenantB); err != nil {
		t.Fatalf("read tenant B: %v", err)
	}
	if _, err := owner.Pool.Exec(ctx, `
		INSERT INTO customers (tenant_id, code, name, status)
		VALUES ($1, 'ISO-B-0001', 'Pelanggan Tenant B', 'aktif')
		ON CONFLICT DO NOTHING`, tenantB); err != nil {
		t.Fatalf("create tenant B customer: %v", err)
	}
	if tenantA == tenantB {
		t.Fatalf("fixture is broken: both tenants resolved to %d", tenantA)
	}
	return owner, app, tenantA, tenantB
}
