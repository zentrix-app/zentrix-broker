package repository

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
)

// ingestChunk bounds the parameters of one statement; a statement may hold 200k lines.
const ingestChunk = 5000

const (
	queryIngestReady = `SELECT to_regclass('broker_statement_lines') IS NOT NULL AND to_regclass('ingest_failures') IS NOT NULL`

	// Every writer of a tenant's ingest_failures rows takes this lock first, so two batches never wait on each other's rows.
	queryIngestLock = `SELECT pg_advisory_xact_lock(hashtextextended('ingest_failures:' || $1::text, 0))`

	queryStatementLinesUpsert = `
		INSERT INTO broker_statement_lines (tenant_id, kind, ref, statement_date, amount_usd)
		SELECT $1, n.kind, n.ref, $2::date, n.amount::numeric
		FROM unnest($3::text[], $4::text[], $5::text[]) AS n(kind, ref, amount)
		ORDER BY n.kind, n.ref
		ON CONFLICT (tenant_id, kind, ref) DO UPDATE SET
			statement_date = EXCLUDED.statement_date, amount_usd = EXCLUDED.amount_usd, updated_at = NOW()
		WHERE (broker_statement_lines.statement_date, broker_statement_lines.amount_usd)
			IS DISTINCT FROM (EXCLUDED.statement_date, EXCLUDED.amount_usd)
	`

	queryIngestResolveAccepted = `
		UPDATE ingest_failures f
		SET status = 'RESOLVED', resolved_note = $4, resolved_at = NOW(), updated_at = NOW()
		FROM unnest($2::text[], $3::text[]) AS k(kind, ref)
		WHERE f.tenant_id = $1 AND f.source = ANY('{STATEMENT,WEBHOOK}') AND f.kind = k.kind AND f.ref = k.ref AND f.status = 'OPEN'
	`

	// A line an admin ignored stays closed while the broker keeps sending exactly the same data. NOT IN runs as one hash
	// lookup; NOT EXISTS became a nested loop over every ignored row.
	queryIngestFailuresUpsert = `
		INSERT INTO ingest_failures (tenant_id, source, kind, ref, statement_date, payload, reason)
		SELECT $1, $2::varchar, n.kind, n.ref, NULLIF($3::text, '')::date, n.payload::jsonb, n.reason
		FROM unnest($4::text[], $5::text[], $6::text[], $7::text[]) AS n(kind, ref, payload, reason)
		WHERE (n.kind, n.ref, n.payload::jsonb) NOT IN (
			SELECT i.kind::text, i.ref::text, i.payload FROM ingest_failures i
			WHERE i.tenant_id = $1 AND i.source = $2::varchar AND i.status = 'IGNORED' AND i.ref = ANY($5::text[])
		)
		ORDER BY n.kind, n.ref
		ON CONFLICT (tenant_id, source, kind, ref) WHERE status = 'OPEN' DO UPDATE SET
			statement_date = EXCLUDED.statement_date, payload = EXCLUDED.payload, reason = EXCLUDED.reason,
			attempts = ingest_failures.attempts + 1, updated_at = NOW()
	`

	queryIngestFailureFind = `
		SELECT id, tenant_id, source, kind, ref, COALESCE(to_char(statement_date, 'YYYY-MM-DD'), ''), payload::text, reason, status, created_at
		FROM ingest_failures WHERE id = $1
	`

	queryIngestFailureResolve = `
		UPDATE ingest_failures
		SET status = 'RESOLVED', resolved_by = $3, resolved_note = $4, resolved_at = NOW(), updated_at = NOW()
		WHERE tenant_id = $1 AND id = $2 AND status = 'OPEN'
	`

	queryIngestFailureAttempt = `
		UPDATE ingest_failures SET attempts = attempts + 1, reason = $3, updated_at = NOW()
		WHERE tenant_id = $1 AND id = $2 AND status = 'OPEN'
	`
)

// Shown to admins next to a closed failure.
const (
	noteAcceptedLater = "Sàn đã gửi lại và dòng này được nhận"
	noteRetried       = "Đã xử lý lại thành công"
)

// IngestRepository keeps what a statement contained and which lines were refused.
type IngestRepository struct {
	db    database.DBTX
	ready atomic.Bool
}

func NewIngestRepository(db database.DBTX) *IngestRepository {
	return &IngestRepository{db: db}
}

// IngestReady reports whether migration 000029 has been applied. It never fails a transaction the way a query on a missing table does.
func (r *IngestRepository) IngestReady(ctx context.Context) (bool, error) {
	if r.ready.Load() {
		return true, nil
	}
	var ok bool
	if err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryIngestReady).Scan(&ok); err != nil {
		return false, err
	}
	if ok {
		r.ready.Store(true)
	}
	return ok, nil
}

// SaveStatementLines upserts lines, whose keys must be distinct.
func (r *IngestRepository) SaveStatementLines(ctx context.Context, tenantID uuid.UUID, date string, lines []entity.StatementLine) error {
	exec := database.ResolveExecutor(ctx, r.db, nil)
	// One global order across chunks, so two statements of a tenant cannot deadlock.
	slices.SortFunc(lines, func(a, b entity.StatementLine) int { return compareKeys(a.LineKey, b.LineKey) })
	for part := range slices.Chunk(lines, ingestChunk) {
		kinds, refs, amounts := make([]string, len(part)), make([]string, len(part)), make([]string, len(part))
		for i, l := range part {
			kinds[i], refs[i], amounts[i] = l.Kind, l.Ref, l.AmountUSD.String()
		}
		if _, err := exec.Exec(ctx, queryStatementLinesUpsert, tenantID, date, kinds, refs, amounts); err != nil {
			return err
		}
	}
	return nil
}

// SettleIngest closes the open rows of accepted lines and opens or updates one row per refused line. Keys must be
// distinct and it must run inside a transaction, after every other lock of the batch.
func (r *IngestRepository) SettleIngest(ctx context.Context, tenantID uuid.UUID, source, date string, accepted []entity.LineKey, refused []entity.IngestFailure) error {
	if len(accepted)+len(refused) == 0 {
		return nil
	}
	exec := database.ResolveExecutor(ctx, r.db, nil)
	if _, err := exec.Exec(ctx, queryIngestLock, tenantID); err != nil {
		return err
	}
	for part := range slices.Chunk(accepted, ingestChunk) {
		kinds, refs := make([]string, len(part)), make([]string, len(part))
		for i, k := range part {
			kinds[i], refs[i] = k.Kind, k.Ref
		}
		if _, err := exec.Exec(ctx, queryIngestResolveAccepted, tenantID, kinds, refs, noteAcceptedLater); err != nil {
			return err
		}
	}
	for part := range slices.Chunk(refused, ingestChunk) {
		kinds, refs := make([]string, len(part)), make([]string, len(part))
		payloads, reasons := make([]string, len(part)), make([]string, len(part))
		for i, f := range part {
			kinds[i], refs[i], payloads[i], reasons[i] = f.Kind, f.Ref, string(f.Payload), f.Reason
		}
		if _, err := exec.Exec(ctx, queryIngestFailuresUpsert, tenantID, source, date, kinds, refs, payloads, reasons); err != nil {
			return err
		}
	}
	return nil
}

// FindIngestFailure returns nil, nil when the row does not exist.
func (r *IngestRepository) FindIngestFailure(ctx context.Context, id uuid.UUID) (*entity.IngestFailure, error) {
	var f entity.IngestFailure
	var payload string
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryIngestFailureFind, id).
		Scan(&f.ID, &f.TenantID, &f.Source, &f.Kind, &f.Ref, &f.StatementDate, &payload, &f.Reason, &f.Status, &f.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.Payload = []byte(payload)
	return &f, nil
}

// ResolveIngestFailure closes an open row after an admin's retry; false when it is no longer open.
func (r *IngestRepository) ResolveIngestFailure(ctx context.Context, tenantID, id, adminID uuid.UUID) (bool, error) {
	return r.updateOpen(ctx, tenantID, queryIngestFailureResolve, tenantID, id, adminID, noteRetried)
}

// CountIngestAttempt records one more refusal; false when the row is no longer open.
func (r *IngestRepository) CountIngestAttempt(ctx context.Context, tenantID, id uuid.UUID, reason string) (bool, error) {
	return r.updateOpen(ctx, tenantID, queryIngestFailureAttempt, tenantID, id, reason)
}

func (r *IngestRepository) updateOpen(ctx context.Context, tenantID uuid.UUID, query string, args ...any) (bool, error) {
	exec := database.ResolveExecutor(ctx, r.db, nil)
	if _, err := exec.Exec(ctx, queryIngestLock, tenantID); err != nil {
		return false, err
	}
	cmd, err := exec.Exec(ctx, query, args...)
	return err == nil && cmd.RowsAffected() == 1, err
}

func compareKeys(a, b entity.LineKey) int {
	return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Ref, b.Ref))
}
