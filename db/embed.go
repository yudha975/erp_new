// Package db holds the SQL migrations so they can be embedded in the binary.
package db

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
