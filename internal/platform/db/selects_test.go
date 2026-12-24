package db_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestSelectConstantsCarryWhere guards a bug that is invisible from the outside: a
// list query that appends its filters as
//
//	rows := q.Query(ctx, thingSelect+"\n  AND ($1 = '' ...)")
//
// only filters correctly when thingSelect already ends in a WHERE. Without one, the
// appended conditions become part of the final LEFT JOIN's ON clause, so the rows come
// back unfiltered while the companion Count query — which writes its own WHERE —
// filters correctly. The page then shows a pager that disagrees with the table, and
// search silently does nothing. That happened to the work-order and sales-order lists.
func TestSelectConstantsCarryWhere(t *testing.T) {
	root := filepath.Join("..", "..", "modules")
	files, err := filepath.Glob(filepath.Join(root, "*", "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no module sources under %s: %v", root, err)
	}

	constRe := regexp.MustCompile("const ([A-Za-z0-9_]+) = `([^`]*)`")
	type constInfo struct {
		file     string
		hasWhere bool
	}
	consts := map[string]constInfo{}
	count := 0

	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, m := range constRe.FindAllStringSubmatch(string(raw), -1) {
			name, body := m[1], m[2]
			if !strings.Contains(strings.ToUpper(body), "SELECT") {
				continue
			}
			consts[name] = constInfo{file: file, hasWhere: hasTopLevelWhere(body)}
			count++
		}
	}

	if count < 10 {
		t.Fatalf("found only %d SELECT constants — the extractor stopped working", count)
	}

	// A usage that appends "AND ..." right after the constant relies on the constant
	// supplying a WHERE.
	usage := regexp.MustCompile("([A-Za-z0-9_]+)\\+`\\s*\n\\s*AND\\b")
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, m := range usage.FindAllStringSubmatch(string(raw), -1) {
			info, ok := consts[m[1]]
			if !ok {
				continue
			}
			if !info.hasWhere {
				t.Errorf("%s: %s is used with an appended \"AND ...\", but the constant in %s has no WHERE clause "+
					"(the condition would join the last LEFT JOIN's ON clause and filter nothing)",
					filepath.Base(file), m[1], filepath.Base(info.file))
			}
		}
	}
}

// hasTopLevelWhere reports whether the statement has a WHERE outside any parentheses,
// so a WHERE inside a subquery does not count.
func hasTopLevelWhere(sql string) bool {
	depth := 0
	upper := strings.ToUpper(sql)
	for i := 0; i < len(upper); i++ {
		switch upper[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		}
		if depth != 0 {
			continue
		}
		if strings.HasPrefix(upper[i:], "WHERE") &&
			(i == 0 || !isWordByte(upper[i-1])) &&
			(i+5 == len(upper) || !isWordByte(upper[i+5])) {
			return true
		}
	}
	return false
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
