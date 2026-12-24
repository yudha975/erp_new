package main

import (
	"context"

	"axerp/internal/modules/requests"
	"axerp/internal/platform/db"
)

// seedApprovalFlows installs the default chains without overwriting edits the
// tenant has already made in Settings.
func seedApprovalFlows(ctx context.Context, d *db.DB, tenantID int64) error {
	for requestType, levels := range requests.DefaultFlows() {
		if _, err := d.Pool.Exec(ctx, `
			INSERT INTO approval_flows (tenant_id, request_type, levels)
			VALUES ($1, $2, $3)
			ON CONFLICT (tenant_id, request_type) DO NOTHING`,
			tenantID, requestType, levels); err != nil {
			return err
		}
	}
	return nil
}
