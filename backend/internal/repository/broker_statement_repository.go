package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
)

const (
	queryBrokerStatementInsert = `
		INSERT INTO broker_statements (
			id, tenant_id, statement_date, source, status,
			lines_total, lines_accepted, lines_rejected, error, received_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`
	// A statement received before its UTC day was over may miss lines, so it does not count as the final one.
	queryBrokerStatementHistory = `
		SELECT
			(SELECT to_char(MIN(statement_date), 'YYYY-MM-DD') FROM broker_statements WHERE tenant_id = $1),
			ARRAY(
				SELECT to_char(statement_date, 'YYYY-MM-DD') FROM broker_statements
				WHERE tenant_id = $1 AND statement_date >= $2::date
				GROUP BY statement_date
				HAVING bool_or(status = 'PROCESSED' AND received_at >= (statement_date + 1)::timestamp AT TIME ZONE 'UTC')
				    OR (bool_or(status = 'PARTIAL') AND bool_or(received_at >= $3 AND (source = 'PULL' OR status = 'PARTIAL')))
			)
	`
)

// BrokerStatementRepository audits daily broker statement processing runs.
type BrokerStatementRepository interface {
	RecordStatement(ctx context.Context, rec *entity.StatementRecord) error
	// StatementHistory returns the tenant's earliest statement_date ("" if none) and the dates since from that need no
	// pull: those PROCESSED after their day was over, and PARTIAL ones already tried since today.
	StatementHistory(ctx context.Context, tenantID uuid.UUID, from string, today time.Time) (string, map[string]bool, error)
}

type brokerStatementRepository struct {
	db database.DBTX
}

// NewBrokerStatementRepository creates a new BrokerStatementRepository instance.
func NewBrokerStatementRepository(db database.DBTX) BrokerStatementRepository {
	return &brokerStatementRepository{db: db}
}

func (r *brokerStatementRepository) RecordStatement(ctx context.Context, rec *entity.StatementRecord) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if rec.ID == uuid.Nil {
		rec.ID = uuid.New()
	}
	if rec.ReceivedAt.IsZero() {
		rec.ReceivedAt = time.Now().UTC()
	}

	_, err := executor.Exec(ctx, queryBrokerStatementInsert,
		rec.ID,
		rec.TenantID,
		rec.StatementDate,
		rec.Source,
		rec.Status,
		rec.LinesTotal,
		rec.LinesAccepted,
		rec.LinesRejected,
		rec.Error,
		rec.ReceivedAt,
	)
	return err
}

func (r *brokerStatementRepository) StatementHistory(ctx context.Context, tenantID uuid.UUID, from string, today time.Time) (string, map[string]bool, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var earliest *string
	var dates []string
	if err := executor.QueryRow(ctx, queryBrokerStatementHistory, tenantID, from, today).Scan(&earliest, &dates); err != nil {
		return "", nil, err
	}
	done := make(map[string]bool, len(dates))
	for _, d := range dates {
		done[d] = true
	}
	if earliest == nil {
		return "", done, nil
	}
	return *earliest, done, nil
}
