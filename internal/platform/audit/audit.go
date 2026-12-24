// Package audit records every critical write with actor, before/after and
// request metadata (plan §6.5).
package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"axerp/internal/platform/db"
)

type Entry struct {
	TenantID   int64
	ActorID    *int64
	ActorName  string
	Action     string // e.g. "user.create"
	EntityType string // e.g. "user"
	EntityID   string
	Summary    string
	Before     any
	After      any
	IP         string
	UserAgent  string
}

// Record writes an audit row inside the caller's tenant transaction, so the
// audit entry and the change it describes commit or roll back together.
func Record(ctx context.Context, q db.Querier, e Entry) error {
	before, err := jsonBytes(e.Before)
	if err != nil {
		return err
	}
	after, err := jsonBytes(e.After)
	if err != nil {
		return err
	}

	_, err = q.Exec(ctx, `
		INSERT INTO audit_logs
			(tenant_id, actor_id, actor_name, action, entity_type, entity_id, summary, before, after, ip, user_agent)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		e.TenantID, e.ActorID, e.ActorName, e.Action, e.EntityType, e.EntityID, e.Summary, before, after, e.IP, e.UserAgent)
	return err
}

// FromRequest fills IP and User-Agent from the HTTP request.
func FromRequest(e *Entry, r *http.Request) {
	e.IP = ClientIP(r)
	e.UserAgent = r.UserAgent()
}

func ClientIP(r *http.Request) string {
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		if first, _, ok := strings.Cut(fwd, ","); ok {
			return strings.TrimSpace(first)
		}
		return strings.TrimSpace(fwd)
	}
	if ip, _, err := splitHostPort(r.RemoteAddr); err == nil {
		return ip
	}
	return r.RemoteAddr
}

func splitHostPort(addr string) (string, string, error) {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return addr, "", nil
	}
	return strings.Trim(addr[:i], "[]"), addr[i+1:], nil
}

func jsonBytes(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("audit: marshal payload", "err", err)
		return nil, nil
	}
	return b, nil
}
