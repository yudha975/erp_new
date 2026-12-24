package customers

import (
	"errors"
	"strings"
	"testing"
)

func parse(t *testing.T, csv string) []ImportRow {
	t.Helper()
	rows, err := ParseCSV(strings.NewReader(csv))
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}
	return rows
}

func TestParseIndonesianHeaders(t *testing.T) {
	rows := parse(t, "Nama,No. HP,Alamat,Paket,Status\n"+
		"Budi Santoso,+62 812-3456-7890,Jl. Merdeka 10,Home 20 Mbps,Aktif\n")

	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Name != "Budi Santoso" {
		t.Errorf("name = %q", row.Name)
	}
	if row.Phone != "+6281234567890" {
		t.Errorf("phone = %q, want normalised +6281234567890", row.Phone)
	}
	if row.Address != "Jl. Merdeka 10" {
		t.Errorf("address = %q", row.Address)
	}
	if row.Package != "Home 20 Mbps" {
		t.Errorf("package = %q", row.Package)
	}
	if row.Status != "aktif" {
		t.Errorf("status = %q", row.Status)
	}
	if !row.Valid() {
		t.Errorf("expected row to be valid, errors: %v", row.Errors)
	}
}

func TestParseHandlesBOMAndSemicolonDelimiter(t *testing.T) {
	// Excel in an Indonesian locale exports semicolons, usually with a BOM.
	rows := parse(t, "\ufeffNama;Telepon;Alamat\nSiti Nurhaliza;081100000007;Jl. Kartini 5\n")

	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].Name != "Siti Nurhaliza" {
		t.Fatalf("name = %q", rows[0].Name)
	}
	if rows[0].Phone != "081100000007" {
		t.Fatalf("phone = %q", rows[0].Phone)
	}
	if rows[0].Address != "Jl. Kartini 5" {
		t.Fatalf("address = %q", rows[0].Address)
	}
}

func TestParseToleratesMissingTrailingColumns(t *testing.T) {
	rows := parse(t, "nama,telepon,alamat\nAndi,0812\n")
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].Name != "Andi" || rows[0].Phone != "0812" || rows[0].Address != "" {
		t.Fatalf("row = %+v", rows[0])
	}
}

func TestMissingNameIsAnError(t *testing.T) {
	rows := parse(t, "nama,telepon\n,081200000000\n")

	if rows[0].Valid() {
		t.Fatal("row without a name must be invalid")
	}
	if !containsValue(rows[0].Errors, "nama wajib diisi") {
		t.Fatalf("errors = %v", rows[0].Errors)
	}
}

func TestMissingNameColumnIsRejected(t *testing.T) {
	_, err := ParseCSV(strings.NewReader("telepon,alamat\n0812,Jl. X\n"))
	if err == nil {
		t.Fatal("expected an error when the name column is absent")
	}
	if !strings.Contains(err.Error(), "nama") {
		t.Fatalf("error should mention the name column: %v", err)
	}
}

func TestEmptyFileIsRejected(t *testing.T) {
	if _, err := ParseCSV(strings.NewReader("")); !errors.Is(err, ErrEmptyFile) {
		t.Fatalf("err = %v, want ErrEmptyFile", err)
	}
	if _, err := ParseCSV(strings.NewReader("nama,telepon\n")); !errors.Is(err, ErrEmptyFile) {
		t.Fatalf("header-only file: err = %v, want ErrEmptyFile", err)
	}
}

func TestDuplicateCodesAreFlagged(t *testing.T) {
	rows := parse(t, "kode,nama\nCUST-1,Andi\ncust-1,Budi\n,Citra\n")

	rows = MarkDuplicates(rows, map[string]bool{"CUST-9": true})

	if !rows[0].Valid() {
		t.Fatalf("first row should be valid: %v", rows[0].Errors)
	}
	if rows[1].Valid() {
		t.Fatal("second row with the same code must be flagged")
	}
	if rows[2].Valid() != true {
		t.Fatalf("row without a code is allowed: %v", rows[2].Errors)
	}
}

func TestExistingCodeIsFlagged(t *testing.T) {
	rows := parse(t, "kode,nama\nCUST-9,Andi\n")
	rows = MarkDuplicates(rows, map[string]bool{"CUST-9": true})

	if rows[0].Valid() {
		t.Fatal("code already in the database must be flagged")
	}
}

func TestSharelocParsing(t *testing.T) {
	cases := []struct {
		value   string
		lat     float64
		lng     float64
		wantNil bool
	}{
		{"-6.9147,107.6098", -6.9147, 107.6098, false},
		{"https://maps.google.com/?q=-6.9147,107.6098", -6.9147, 107.6098, false},
		{"https://www.google.com/maps/@-6.2,106.816666,15z", -6.2, 106.816666, false},
		{"-6.9147, 107.6098", -6.9147, 107.6098, false},
		{"depan pasar", 0, 0, true},
		{"", 0, 0, true},
	}

	for _, c := range cases {
		lat, lng := extractCoords(c.value)
		if c.wantNil {
			if lat != nil || lng != nil {
				t.Errorf("extractCoords(%q) = %v,%v, want nil", c.value, lat, lng)
			}
			continue
		}
		if lat == nil || lng == nil {
			t.Errorf("extractCoords(%q) returned nil", c.value)
			continue
		}
		if *lat != c.lat || *lng != c.lng {
			t.Errorf("extractCoords(%q) = %v,%v want %v,%v", c.value, *lat, *lng, c.lat, c.lng)
		}
	}
}

func TestStatusAndCoverageNormalisation(t *testing.T) {
	rows := parse(t, "nama,status,coverage\n"+
		"A,Isolir,Tercover\n"+
		"B,Bongkar,belum\n"+
		"C,aktif,\n")

	if rows[0].Status != "suspend" {
		t.Errorf("Isolir → %q, want suspend", rows[0].Status)
	}
	if rows[1].Status != "berhenti" {
		t.Errorf("Bongkar → %q, want berhenti", rows[1].Status)
	}
	if rows[0].Coverage != "covered" {
		t.Errorf("Tercover → %q, want covered", rows[0].Coverage)
	}
	if rows[1].Coverage != "prospect" {
		t.Errorf("belum → %q, want prospect", rows[1].Coverage)
	}
	if rows[2].Coverage != "covered" {
		t.Errorf("blank coverage should default to covered, got %q", rows[2].Coverage)
	}
}

func TestTechnicalColumnsAndWarnings(t *testing.T) {
	rows := parse(t, "nama,IP Address,PPPoE User,SN Modem\nAndi,10.10.10.2,andis@axnet,SN123\n")

	if rows[0].IP != "10.10.10.2" || rows[0].PPPoEUser != "andis@axnet" || rows[0].ModemSN != "SN123" {
		t.Fatalf("technical columns not mapped: %+v", rows[0])
	}

	empty := parse(t, "nama\nTanpa Teknis\n")
	if len(empty[0].Warnings) == 0 {
		t.Fatal("expected a warning when technical data is missing")
	}
	if !empty[0].Valid() {
		t.Fatal("missing technical data must not block the import")
	}
}
