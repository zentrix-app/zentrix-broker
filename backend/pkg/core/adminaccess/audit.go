package adminaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
	"github.com/zentrix-app/zentrix-broker/pkg/core/middleware"
)

// CategoryStatement is the audit category the admin UI filters statement actions by.
const CategoryStatement = "STATEMENT"

const (
	maxIPAddress = 64
	maxUserAgent = 500
)

// Entry is one admin action. Never put secrets in NewValue.
type Entry struct {
	AdminID    uuid.UUID
	Action     string
	Category   string
	TenantID   uuid.UUID
	TargetType string
	TargetID   string
	NewValue   any
}

// Record writes the entry on the transaction in ctx when there is one, so the action and its log commit together.
func Record(ctx context.Context, db database.DBTX, e Entry) error {
	if e.AdminID == uuid.Nil || e.Action == "" || e.Category == "" || e.TargetType == "" || e.TargetID == "" {
		return errors.New("audit entry needs admin, action, category and target")
	}
	newJSON, err := json.Marshal(e.NewValue)
	if err != nil {
		return fmt.Errorf("marshal audit value: %w", err)
	}
	ip, _ := ctx.Value(middleware.IPAddressKey).(string)
	ua, _ := ctx.Value(middleware.UserAgentKey).(string)
	_, err = database.ResolveExecutor(ctx, db, nil).Exec(ctx, `
		INSERT INTO admin_audit_logs
			(admin_id, action, category, tenant_id, target_type, target_id, new_value, ip_address, user_agent)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), NULLIF($9, ''))`,
		e.AdminID, e.Action, e.Category, e.TenantID, e.TargetType, e.TargetID, string(newJSON),
		clip(ip, maxIPAddress), clip(ua, maxUserAgent))
	if err != nil {
		return fmt.Errorf("record admin audit log: %w", err)
	}
	return nil
}

// clip keeps caller-controlled header values storable.
func clip(s string, n int) string {
	r := []rune(strings.ToValidUTF8(s, "?"))
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}
