package repository

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
)

const (
	queryBrokerClientUpsert = `
		INSERT INTO broker_clients (
			tenant_id, external_client_id, is_partner, partner_code, reported_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id, external_client_id) DO UPDATE SET
			is_partner = CASE WHEN EXCLUDED.reported_at >= broker_clients.reported_at THEN EXCLUDED.is_partner ELSE broker_clients.is_partner END,
			partner_code = CASE WHEN EXCLUDED.reported_at >= broker_clients.reported_at THEN EXCLUDED.partner_code ELSE broker_clients.partner_code END,
			reported_at = GREATEST(EXCLUDED.reported_at, broker_clients.reported_at),
			updated_at = $7
	`

	// Runs after the upsert, which locked the row: reported_at = $3 means this line is the newest report.
	// $8 is the rank of the tree report. A repeated position without its own tier_since ($7) keeps the stored one. An F0
	// named again after another client took the place is a change, although his own row reads the same. A new name of a placed
	// client is sent on too; an F0 claim is not made again by a line that has no tier.
	queryBrokerClientPlace = `
		UPDATE broker_clients c SET
			display_name     = CASE WHEN c.reported_at = $3 THEN COALESCE($4::varchar, c.display_name) ELSE c.display_name END,
			tier             = CASE WHEN n.changed THEN $5 ELSE c.tier END,
			parent_client_id = CASE WHEN n.changed THEN $6 ELSE c.parent_client_id END,
			tier_since       = CASE WHEN n.changed THEN COALESCE($7, LEAST($3, NOW())) ELSE c.tier_since END,
			tier_reported_at = CASE WHEN n.newest THEN $8 ELSE c.tier_reported_at END,
			tier_pending     = c.tier_pending OR n.changed OR n.renamed,
			tier_problem     = CASE WHEN n.changed THEN NULL ELSE c.tier_problem END
		FROM (
			SELECT newest, newest AND (
				tier IS DISTINCT FROM $5 OR parent_client_id IS DISTINCT FROM $6
				OR ($7::timestamptz IS NOT NULL AND tier_since IS DISTINCT FROM $7)
				OR ($5 = 'F0' AND EXISTS (
					SELECT 1 FROM broker_clients o
					WHERE o.tenant_id = $1 AND o.tier = 'F0' AND o.external_client_id <> $2
					  AND o.tier_reported_at >= stored.tier_reported_at AND o.tier_reported_at < $8
				))
			) AS changed,
			$4::varchar IS NOT NULL AND reported_at = $3 AND display_name IS DISTINCT FROM $4 AND tier IS NOT NULL AND (newest OR tier <> 'F0') AS renamed
			FROM (
				SELECT tier, parent_client_id, tier_since, tier_reported_at, reported_at, display_name,
				       $5::varchar IS NOT NULL AND COALESCE(tier_reported_at <= $8, TRUE) AS newest
				FROM broker_clients WHERE tenant_id = $1 AND external_client_id = $2
			) stored
		) n
		WHERE c.tenant_id = $1 AND c.external_client_id = $2
		RETURNING n.changed OR n.renamed
	`
)

// BrokerClientRepository stores what the broker reports about its clients.
type BrokerClientRepository interface {
	UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) (treeChanged bool, err error)
}

type brokerClientRepository struct {
	db database.DBTX
}

// NewBrokerClientRepository creates a new BrokerClientRepository instance.
func NewBrokerClientRepository(db database.DBTX) BrokerClientRepository {
	return &brokerClientRepository{db: db}
}

// UpsertClient must run in a transaction.
func (r *brokerClientRepository) UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) (treeChanged bool, err error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	if _, err := executor.Exec(ctx, queryBrokerClientUpsert,
		tenantID, c.ClientID, c.IsPartner, textOrNull(c.PartnerCode), reportedAt, now, now,
	); err != nil {
		return false, err
	}

	name := strings.TrimSpace(c.Name)
	if name == "" && c.Tier == "" {
		return false, nil
	}
	err = executor.QueryRow(ctx, queryBrokerClientPlace,
		tenantID, c.ClientID, reportedAt, textOrNull(name),
		textOrNull(c.Tier), textOrNull(c.ParentClientID), c.TierSince, entity.TreeReportRank(c, reportedAt),
	).Scan(&treeChanged)
	return treeChanged, err
}

func textOrNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
