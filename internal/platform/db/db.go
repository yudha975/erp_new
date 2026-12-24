// Package db provides the connection pool and tenant-scoped transaction helper.
//
// Tenant isolation is two-layered (plan §6.1): queries are written tenant-scoped
// AND every request runs inside a transaction where app.tenant_id is set, so the
// Row-Level Security policies on each table enforce the boundary even if a query
// forgets its WHERE clause. The runtime role (erp_app) is never the table owner.
package db

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type DB struct {
	Pool *pgxpool.Pool
}

// Querier is satisfied by both *pgxpool.Pool and pgx.Tx, so services can run
// against a plain pool (global operations) or inside a tenant transaction.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func New(ctx context.Context, dsn string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = 10
	cfg.MinConns = 1
	cfg.MaxConnLifetime = time.Hour
	cfg.MaxConnIdleTime = 15 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second
	cfg.ConnConfig.RuntimeParams["application_name"] = "ax-erp"

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &DB{Pool: pool}, nil
}

func (d *DB) Close() { d.Pool.Close() }

// WithTenant runs fn inside a transaction with app.tenant_id set, so RLS
// policies filter every statement. The transaction is rolled back if fn returns
// an error and committed otherwise.
func (d *DB) WithTenant(ctx context.Context, tenantID int64, fn func(q Querier) error) error {
	_, err := InTenant(ctx, d, tenantID, func(q Querier) (struct{}, error) {
		return struct{}{}, fn(q)
	})
	return err
}

// InTenant is the value-returning form of WithTenant.
func InTenant[T any](ctx context.Context, d *DB, tenantID int64, fn func(q Querier) (T, error)) (T, error) {
	var zero T

	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// set_config(..., true) scopes the value to this transaction only.
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`,
		strconv.FormatInt(tenantID, 10)); err != nil {
		return zero, fmt.Errorf("set tenant: %w", err)
	}

	value, err := fn(tx)
	if err != nil {
		return zero, err
	}
	if err := tx.Commit(ctx); err != nil {
		return zero, err
	}
	return value, nil
}
