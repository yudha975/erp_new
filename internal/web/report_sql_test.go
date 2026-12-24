package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestReportSQLColumnsExist keeps the hand-written SQL in the handler layer in step
// with the schema. It exists because a CSV export named a column that does not exist
// (`kasbons.start_date`): the report then produced a header-only file with HTTP 200,
// which reads as "this month had no data" rather than as a bug. Any column referenced
// through a known table alias is now checked against the migrations.
func TestReportSQLColumnsExist(t *testing.T) {
	schema := loadSchema(t)

	dir := filepath.Join(".")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}

	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}

		for _, sql := range rawStringsContaining(string(raw), "SELECT") {
			for _, ref := range columnRefs(sql) {
				columns, known := schema[ref.table]
				if !known {
					continue // a CTE or a table this test does not model
				}
				checked++
				if !columns[ref.column] {
					t.Errorf("%s: %s refers to %s.%s, but table %s has no column %q",
						name, ref.alias, ref.alias, ref.column, ref.table, ref.column)
				}
			}
		}
	}

	if checked < 20 {
		t.Fatalf("only %d column references were checked — the SQL extraction stopped working", checked)
	}
}

// loadSchema reads the migrations and returns table → column set, including columns
// added later by ALTER TABLE.
func loadSchema(t *testing.T) map[string]map[string]bool {
	t.Helper()

	dir := filepath.Join("..", "..", "db", "migrations")
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations found in %s: %v", dir, err)
	}

	schema := map[string]map[string]bool{}
	createRe := regexp.MustCompile(`(?is)CREATE TABLE (?:IF NOT EXISTS )?([a-z_][a-z0-9_]*)\s*\((.*?)\n\);`)
	alterRe := regexp.MustCompile(`(?is)ALTER TABLE ([a-z_][a-z0-9_]*)\s+ADD COLUMN (?:IF NOT EXISTS )?([a-z_][a-z0-9_]*)`)
	skip := map[string]bool{
		"primary": true, "unique": true, "check": true, "constraint": true,
		"foreign": true, "exclude": true, "like": true,
	}

	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		sql := string(raw)

		for _, m := range createRe.FindAllStringSubmatch(sql, -1) {
			table, body := m[1], m[2]
			if schema[table] == nil {
				schema[table] = map[string]bool{}
			}
			for _, line := range strings.Split(body, "\n") {
				line = strings.TrimSpace(strings.TrimSuffix(line, ","))
				if line == "" || strings.HasPrefix(line, "--") {
					continue
				}
				fields := strings.Fields(line)
				if len(fields) == 0 {
					continue
				}
				column := strings.ToLower(fields[0])
				if skip[column] {
					continue
				}
				schema[table][column] = true
			}
		}

		for _, m := range alterRe.FindAllStringSubmatch(sql, -1) {
			table, column := m[1], strings.ToLower(m[2])
			if schema[table] == nil {
				schema[table] = map[string]bool{}
			}
			schema[table][column] = true
		}
	}

	if len(schema) < 20 {
		t.Fatalf("parsed only %d tables from the migrations — the DDL parser stopped working", len(schema))
	}
	return schema
}

// rawStringsContaining returns every Go raw string literal (backquoted) that contains
// the given substring. The handlers keep SQL in raw strings throughout.
func rawStringsContaining(src, needle string) []string {
	var out []string
	for {
		start := strings.Index(src, "`")
		if start < 0 {
			return out
		}
		src = src[start+1:]
		end := strings.Index(src, "`")
		if end < 0 {
			return out
		}
		body := src[:end]
		src = src[end+1:]
		if strings.Contains(body, needle) {
			out = append(out, body)
		}
	}
}

type columnRef struct {
	alias  string
	table  string
	column string
}

// columnRefs resolves `alias.column` references inside one SQL statement through the
// aliases it declares in FROM and JOIN clauses.
var (
	fromJoinRe = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+([a-z_][a-z0-9_]*)(?:\s+(?:AS\s+)?([a-z_][a-z0-9_]*))?`)
	dottedRe   = regexp.MustCompile(`\b([a-z_][a-z0-9_]*)\.([a-z_][a-z0-9_]*)\b`)
)

// nonAliasWords are the keywords that can follow a table name without naming an alias.
var nonAliasWords = map[string]bool{
	"where": true, "on": true, "left": true, "right": true, "inner": true, "outer": true,
	"full": true, "cross": true, "join": true, "group": true, "order": true, "limit": true,
	"union": true, "select": true, "set": true, "having": true, "window": true, "using": true,
	"and": true, "or": true, "returning": true, "from": true, "as": true, "values": true,
}

func columnRefs(sql string) []columnRef {
	aliasToTable := map[string]string{}
	for _, m := range fromJoinRe.FindAllStringSubmatch(sql, -1) {
		table, alias := m[1], m[2]
		if nonAliasWords[strings.ToLower(alias)] {
			alias = ""
		}
		if alias == "" {
			// No alias: the table refers to itself.
			aliasToTable[table] = table
			continue
		}
		aliasToTable[alias] = table
	}

	var out []columnRef
	for _, m := range dottedRe.FindAllStringSubmatch(sql, -1) {
		alias, column := m[1], m[2]
		table, ok := aliasToTable[alias]
		if !ok {
			continue
		}
		out = append(out, columnRef{alias: alias, table: table, column: strings.ToLower(column)})
	}
	return out
}
