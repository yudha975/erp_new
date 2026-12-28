TEST_DB_URL  ?= postgres://erp_owner:erp_owner_dev@localhost:5432/axerp_test?sslmode=disable
TEST_APP_URL ?= postgres://erp_app:erp_app_dev@localhost:5432/axerp_test?sslmode=disable

.PHONY: dev generate build-assets build run test tidy db-setup migrate seed init reset-db test-isolation backup restore-drill

BIN := bin/ax-erp

## generate: compile templ views to Go
generate:
	~/go/bin/templ generate

## build-assets: bundle Tailwind CSS + Alpine + ApexCharts into web/dist
build-assets:
	npm run build

## build: full production build (views + assets + binary)
build: generate build-assets
	go build -o $(BIN) ./cmd/server

## run: run the server (expects web/dist to exist)
run:
	go run ./cmd/server

## dev: Vite dev server with HMR (run alongside templ generate --watch)
dev:
	npm run dev

## db-setup: create roles + database (once, as the Postgres superuser)
db-setup:
	psql -d postgres -f db/setup_local.sql

## migrate: apply SQL migrations and verify RLS coverage
migrate:
	go run ./cmd/migrate

## seed: tenant, permission catalog, roles, demo users, settings
seed:
	go run ./cmd/seed

## init: what a real installation needs (roles, settings, one owner), without demo data
init:
	go run ./cmd/seed -init

## test-isolation: create the throwaway test database, seed it, and prove tenant
## isolation and permissions (RLS coverage, cross-tenant reads/writes, route × role matrix)
test-isolation:
	psql -d postgres -f db/setup_test.sql
	MIGRATE_DATABASE_URL=$(TEST_DB_URL) go run ./cmd/migrate
	DATABASE_URL=$(TEST_DB_URL) go run ./cmd/seed
	TEST_OWNER_URL=$(TEST_DB_URL) TEST_APP_URL=$(TEST_APP_URL) go test ./internal/platform/db/ -run 'RLS|Tenant|NoTenant' -v
	TEST_OWNER_URL=$(TEST_DB_URL) TEST_DATABASE_URL=$(TEST_APP_URL) go test ./internal/web/ -run Permissions -v

## backup: dump the database (owner role) + uploads, with retention
backup:
	./scripts/backup.sh

## restore-drill: restore the newest backup into a scratch database and verify it
restore-drill:
	./scripts/restore_drill.sh

## reset-db: drop and recreate the public schema (destructive), then migrate + seed
reset-db:
	PGPASSWORD=erp_owner_dev psql -h localhost -U erp_owner -d axerp -c "DROP SCHEMA public CASCADE; CREATE SCHEMA public;"
	$(MAKE) migrate seed

## test: go tests
test:
	go test ./...

tidy:
	go mod tidy
