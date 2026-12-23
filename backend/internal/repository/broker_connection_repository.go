package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
)

const (
	flagStatementAutoPull = "statement_auto_pull"

	queryBrokerConnections = `
		SELECT t.id, LOWER(t.code), t.status, c.tenant_id IS NOT NULL, COALESCE(c.enabled, TRUE),
		       COALESCE(c.webhook_secret_enc, ''), COALESCE(c.statement_url, ''), COALESCE(c.statement_token_enc, '')
		FROM tenants t LEFT JOIN broker_connections c ON c.tenant_id = t.id
	`
	queryFeatureFlag = `
		SELECT f.enabled AND COALESCE(o.enabled, TRUE)
		FROM feature_flags f
		LEFT JOIN feature_flag_overrides o ON o.flag_key = f.key AND o.tenant_id = $2
		WHERE f.key = $1
	`
)

// BrokerConnectionRepository reads the connection settings and flags the admin API writes.
type BrokerConnectionRepository struct {
	db database.DBTX
}

func NewBrokerConnectionRepository(db database.DBTX) *BrokerConnectionRepository {
	return &BrokerConnectionRepository{db: db}
}

// ListBrokerConnections returns every tenant, with its connection when it has one.
func (r *BrokerConnectionRepository) ListBrokerConnections(ctx context.Context) ([]entity.BrokerConnectionRow, error) {
	rows, err := r.db.Query(ctx, queryBrokerConnections)
	if err != nil {
		return nil, fmt.Errorf("list broker connections: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (entity.BrokerConnectionRow, error) {
		var c entity.BrokerConnectionRow
		err := row.Scan(&c.TenantID, &c.Code, &c.Status, &c.HasConnection, &c.Enabled,
			&c.WebhookSecretEnc, &c.StatementURL, &c.StatementTokenEnc)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("list broker connections: %w", err)
	}
	return out, nil
}

// StatementAutoPull reads the flag: global off wins, then the tenant override. A missing table or key means enabled.
func (r *BrokerConnectionRepository) StatementAutoPull(ctx context.Context, tenantID uuid.UUID) (bool, error) {
	var on bool
	err := r.db.QueryRow(ctx, queryFeatureFlag, flagStatementAutoPull, tenantID).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) || database.IsUndefinedSchema(err) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read feature flag %s: %w", flagStatementAutoPull, err)
	}
	return on, nil
}
