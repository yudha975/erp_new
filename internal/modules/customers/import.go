package customers

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ImportRow is one parsed CSV line. Errors block the row; warnings do not.
type ImportRow struct {
	Line      int      `json:"line"`
	Code      string   `json:"code"`
	Name      string   `json:"name"`
	Phone     string   `json:"phone"`
	Email     string   `json:"email"`
	Address   string   `json:"address"`
	Village   string   `json:"village"`
	City      string   `json:"city"`
	Package   string   `json:"package"`
	Status    string   `json:"status"`
	Shareloc  string   `json:"shareloc"`
	Lat       *float64 `json:"lat"`
	Lng       *float64 `json:"lng"`
	IP        string   `json:"ip"`
	PPPoEUser string   `json:"pppoe_user"`
	PPPoEPass string   `json:"pppoe_pass"`
	Router    string   `json:"router"`
	ModemSN   string   `json:"modem_sn"`
	Coverage  string   `json:"coverage"`
	Errors    []string `json:"errors"`
	Warnings  []string `json:"warnings"`
}

// Valid reports whether the row can be imported.
func (r ImportRow) Valid() bool { return len(r.Errors) == 0 }

// headerAliases maps a normalised header to the field it fills. Lower-case and
// without separators, so "No. HP", "no_hp" and "NoHP" all match.
var headerAliases = map[string]string{
	"kode": "code", "code": "code", "idpelanggan": "code", "customerid": "code",
	"nama": "name", "namapelanggan": "name", "name": "name", "customername": "name",
	"telepon": "phone", "nohp": "phone", "hp": "phone", "phone": "phone", "whatsapp": "phone", "wa": "phone",
	"email":  "email",
	"alamat": "address", "address": "address",
	"desa": "village", "kelurahan": "village", "village": "village",
	"kota": "city", "kabupaten": "city", "city": "city",
	"paket": "package", "package": "package", "paketlayanan": "package",
	"status":   "status",
	"shareloc": "shareloc", "sharelock": "shareloc", "lokasi": "shareloc", "koordinat": "shareloc", "maps": "shareloc",
	"ip": "ip", "ipaddress": "ip", "ipaddresspelanggan": "ip",
	"pppoe": "pppoe_user", "pppoeuser": "pppoe_user", "userpppoe": "pppoe_user", "username": "pppoe_user",
	"pppoepass": "pppoe_pass", "password": "pppoe_pass", "passpppoe": "pppoe_pass",
	"router": "router",
	"sn":     "modem_sn", "snmodem": "modem_sn", "modemsn": "modem_sn", "serialnumber": "modem_sn",
	"coverage": "coverage", "tercover": "coverage",
}

// MaxImportRows guards against a runaway upload.
const MaxImportRows = 5000

// maxImportBytes caps the upload size (the row limit is the real guard).
const maxImportBytes = 24 << 20

// sniffDelimiter picks the delimiter from the header line.
func sniffDelimiter(raw []byte) rune {
	line := raw
	if idx := bytes.IndexByte(raw, '\n'); idx >= 0 {
		line = raw[:idx]
	}
	if bytes.Count(line, []byte(";")) > bytes.Count(line, []byte(",")) {
		return ';'
	}
	return ','
}

var ErrEmptyFile = errors.New("berkas CSV kosong atau tidak memiliki baris data")

// ParseCSV reads a customer CSV. Headers are matched loosely and the delimiter is
// sniffed (comma or semicolon — Excel in an Indonesian locale exports
// semicolons). The first row must contain at least a name column.
func ParseCSV(r io.Reader) ([]ImportRow, error) {
	raw, readErr := io.ReadAll(io.LimitReader(r, maxImportBytes))
	if readErr != nil {
		return nil, fmt.Errorf("gagal membaca berkas: %w", readErr)
	}

	reader := csv.NewReader(bytes.NewReader(raw))
	reader.Comma = sniffDelimiter(raw)
	reader.FieldsPerRecord = -1 // rows with missing trailing columns are common
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, ErrEmptyFile
		}
		return nil, fmt.Errorf("gagal membaca header: %w", err)
	}

	columns := make([]string, len(header))
	for i, h := range header {
		columns[i] = headerAliases[normaliseHeader(h)]
	}
	if !containsValue(columns, "name") {
		return nil, errors.New("kolom 'nama' tidak ditemukan pada baris pertama (header). Contoh header: nama, telepon, alamat, paket, status")
	}

	var rows []ImportRow
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("baris %d tidak dapat dibaca: %w", len(rows)+2, err)
		}
		if len(rows) >= MaxImportRows {
			return nil, fmt.Errorf("berkas melebihi batas %d baris", MaxImportRows)
		}

		row := ImportRow{Line: len(rows) + 2} // 1-based, header is line 1
		for i, value := range record {
			if i >= len(columns) {
				break
			}
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			switch columns[i] {
			case "code":
				row.Code = value
			case "name":
				row.Name = value
			case "phone":
				row.Phone = normalisePhone(value)
			case "email":
				row.Email = value
			case "address":
				row.Address = value
			case "village":
				row.Village = value
			case "city":
				row.City = value
			case "package":
				row.Package = value
			case "status":
				row.Status = normaliseStatus(value)
			case "shareloc":
				row.Shareloc = value
				row.Lat, row.Lng = extractCoords(value)
			case "ip":
				row.IP = value
			case "pppoe_user":
				row.PPPoEUser = value
			case "pppoe_pass":
				row.PPPoEPass = value
			case "router":
				row.Router = value
			case "modem_sn":
				row.ModemSN = value
			case "coverage":
				row.Coverage = normaliseCoverage(value)
			}
		}

		if row.Status == "" {
			row.Status = "aktif"
		}
		if row.Coverage == "" {
			row.Coverage = "covered"
		}
		if row.Name == "" {
			row.Errors = append(row.Errors, "nama wajib diisi")
		}
		if row.Shareloc != "" && row.Lat == nil {
			row.Warnings = append(row.Warnings, "shareloc tidak dapat dibaca sebagai koordinat")
		}
		if row.IP == "" && row.PPPoEUser == "" {
			row.Warnings = append(row.Warnings, "data teknis (IP/PPPoE) kosong")
		}

		rows = append(rows, row)
	}

	if len(rows) == 0 {
		return nil, ErrEmptyFile
	}
	return rows, nil
}

// MarkDuplicates flags codes repeated inside the file or already in the database.
func MarkDuplicates(rows []ImportRow, existingCodes map[string]bool) []ImportRow {
	seen := map[string]int{}
	for i := range rows {
		code := strings.ToUpper(strings.TrimSpace(rows[i].Code))
		if code == "" {
			continue
		}
		if existingCodes[code] {
			rows[i].Errors = append(rows[i].Errors, "kode "+code+" sudah dipakai pelanggan lain")
			continue
		}
		if first, ok := seen[code]; ok {
			rows[i].Errors = append(rows[i].Errors, fmt.Sprintf("kode %s duplikat dengan baris %d", code, first))
			continue
		}
		seen[code] = rows[i].Line
	}
	return rows
}

func normaliseHeader(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	h = strings.TrimPrefix(h, "\ufeff") // Excel BOM
	replacer := strings.NewReplacer(".", "", "_", "", "-", "", " ", "", "/", "")
	return replacer.Replace(h)
}

func normaliseStatus(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "aktif", "active", "a", "terpasang":
		return "aktif"
	case "suspend", "suspended", "isolir", "isolate", "nonaktif", "inactive":
		return "suspend"
	case "berhenti", "stop", "dismantle", "bongkar", "cancel", "cancelled", "terminated":
		return "berhenti"
	default:
		return ""
	}
}

func normaliseCoverage(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "covered", "tercover", "ya", "yes", "1", "true":
		return "covered"
	case "prospect", "prospek", "belum", "tidak", "no", "0", "false":
		return "prospect"
	default:
		return ""
	}
}

// normalisePhone keeps digits and a leading +, so "+62 812-345" and "0812 345"
// stay comparable.
func normalisePhone(value string) string {
	var b strings.Builder
	for i, r := range value {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// extractCoords pulls a coordinate pair out of either "lat,lng" or a Google Maps
// URL such as https://maps.google.com/?q=-6.9147,107.6098
func extractCoords(value string) (*float64, *float64) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}

	// Keep only the coordinates-looking part of a URL. Both Google Maps shapes
	// occur in the wild: "?q=lat,lng" and "/maps/@lat,lng,zoom".
	candidate := value
	if idx := strings.Index(value, "q="); idx >= 0 {
		candidate = value[idx+2:]
	} else if idx := strings.Index(value, "@"); idx >= 0 {
		candidate = value[idx+1:]
	}
	candidate = strings.TrimSpace(strings.SplitN(candidate, "&", 2)[0])
	candidate = strings.TrimPrefix(candidate, "loc:")
	candidate = strings.ReplaceAll(candidate, " ", "+")

	parts := strings.Split(candidate, ",")
	if len(parts) < 2 {
		return nil, nil
	}
	lat, errLat := strconv.ParseFloat(cleanCoordinate(parts[0]), 64)
	lng, errLng := strconv.ParseFloat(cleanCoordinate(parts[1]), 64)
	if errLat != nil || errLng != nil {
		return nil, nil
	}
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return nil, nil
	}
	return &lat, &lng
}

// cleanCoordinate strips the decorations Google Maps adds (leading "+",
// trailing "z" on zoom levels, stray spaces).
func cleanCoordinate(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "+")
	value = strings.TrimSuffix(value, "z")
	return value
}

func containsValue(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
