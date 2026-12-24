// Package config loads runtime configuration from the environment, with an
// optional .env file for local development.
package config

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

type Config struct {
	Env                string
	Port               string
	DatabaseURL        string // runtime role (erp_app) — subject to RLS
	MigrateDatabaseURL string // owner role — migrations and seeding only
	SessionSecret      string
	CSRFSecret         string
	StorageRoot        string // local disk root for uploaded files
	// BackupAlertToken authorises the backup script's result callback. Empty disables the
	// endpoint entirely, so an installation that does not want it exposes nothing.
	BackupAlertToken string
}

func Load() (Config, error) {
	loadDotEnv(".env")

	c := Config{
		Env:                envOr("APP_ENV", "development"),
		Port:               envOr("PORT", "8080"),
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		MigrateDatabaseURL: os.Getenv("MIGRATE_DATABASE_URL"),
		SessionSecret:      os.Getenv("SESSION_SECRET"),
		CSRFSecret:         os.Getenv("CSRF_SECRET"),
		StorageRoot:        envOr("STORAGE_ROOT", "storage/uploads"),
		BackupAlertToken:   os.Getenv("BACKUP_ALERT_TOKEN"),
	}

	var missing []string
	for name, v := range map[string]string{
		"DATABASE_URL":         c.DatabaseURL,
		"MIGRATE_DATABASE_URL": c.MigrateDatabaseURL,
		"SESSION_SECRET":       c.SessionSecret,
		"CSRF_SECRET":          c.CSRFSecret,
	} {
		if strings.TrimSpace(v) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required env vars: %s (copy .env.example to .env)", strings.Join(missing, ", "))
	}
	if len(c.CSRFSecret) < 32 || len(c.SessionSecret) < 32 {
		return Config{}, fmt.Errorf("SESSION_SECRET and CSRF_SECRET must be at least 32 bytes")
	}
	return c, nil
}

func (c Config) IsDev() bool { return c.Env == "development" }

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// loadDotEnv applies KEY=VALUE lines from path without overwriting real env vars.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, value)
		}
	}
}
