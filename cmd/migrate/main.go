// Command migrate applies pending SQL migrations and checks RLS coverage.
//
//	go run ./cmd/migrate           # apply pending migrations
//	go run ./cmd/migrate -status   # show applied versions + RLS coverage
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"

	migrations "axerp/db"
	"axerp/internal/platform/config"
	"axerp/internal/platform/db"
)

func main() {
	statusOnly := flag.Bool("status", false, "only report migration and RLS status")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := db.New(ctx, cfg.MigrateDatabaseURL)
	if err != nil {
		slog.Error("connect (owner role)", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	if !*statusOnly {
		applied, err := db.Migrate(ctx, pool.Pool, migrations.Migrations)
		if err != nil {
			slog.Error("migrate", "err", err)
			os.Exit(1)
		}
		if len(applied) == 0 {
			fmt.Println("no pending migrations")
		}
		for _, v := range applied {
			fmt.Println("applied:", v)
		}
	}

	var count int
	if err := pool.Pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&count); err == nil {
		fmt.Printf("total migrations applied: %d\n", count)
	}

	missing, err := db.CheckRLSCoverage(ctx, pool.Pool)
	if err != nil {
		slog.Error("rls check", "err", err)
		os.Exit(1)
	}
	if len(missing) == 0 {
		fmt.Println("RLS coverage: OK (every table with tenant_id has RLS enabled + a policy)")
	} else {
		fmt.Println("RLS coverage: MISSING on", missing)
		os.Exit(1)
	}
}
