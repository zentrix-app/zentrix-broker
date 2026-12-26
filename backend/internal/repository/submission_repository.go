package repository

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
)

const (
	submissionSelect = `
		SELECT s.id, s.tenant_id, to_char(s.statement_date, 'YYYY-MM-DD'), s.file_name, s.trade_count, s.clawback_count,
		       s.rebate_total_usd, s.clawback_total_usd, s.status, s.reject_reason, a.email, s.created_at, s.reviewed_at
		FROM statement_submissions s JOIN admins a ON a.id = s.submitted_by
	`
	querySubmissionInsert = `
		INSERT INTO statement_submissions (id, tenant_id, statement_date, file_name, payload, trade_count, clawback_count,
			rebate_total_usd, clawback_total_usd, submitted_by)
		VALUES ($1, $2, $3::date, $4, $5::jsonb, $6, $7, $8, $9, $10)
	`
	// Serialises a tenant's inserts, so the count below cannot be overtaken by a concurrent one.
	querySubmissionLock = `SELECT pg_advisory_xact_lock(hashtextextended('statement_submissions:' || $1::text, 0))`

	querySubmissionPending = `
		SELECT COUNT(*), COALESCE(bool_or(statement_date = $2::date), FALSE)
		FROM statement_submissions WHERE tenant_id = $1 AND status = 'PENDING'
	`
	querySubmissionReview = `
		UPDATE statement_submissions SET status = $2, reject_reason = $3, reviewed_by = $4, reviewed_at = NOW()
		WHERE id = $1 AND status = 'PENDING'
	`
)

// MaxPendingSubmissions bounds how many statements of one tenant may wait for review; each may hold 64 MB.
const MaxPendingSubmissions = 10

var (
	// ErrSubmissionExists means the date already has a pending submission.
	ErrSubmissionExists   = errors.New("submission_already_pending")
	ErrTooManySubmissions = errors.New("too_many_pending_submissions")
)

// SubmissionRepository stores statements waiting for a super admin.
type SubmissionRepository struct {
	db database.DBTX
}

func NewSubmissionRepository(db database.DBTX) *SubmissionRepository {
	return &SubmissionRepository{db: db}
}

// CreateSubmission returns ErrSubmissionExists when the date already has a pending one and ErrTooManySubmissions when
// the tenant reached its limit. It must run inside a transaction.
func (r *SubmissionRepository) CreateSubmission(ctx context.Context, s *entity.Submission, payload []byte, adminID uuid.UUID) error {
	exec := database.ResolveExecutor(ctx, r.db, nil)
	if _, err := exec.Exec(ctx, querySubmissionLock, s.TenantID); err != nil {
		return err
	}
	var pending int
	var sameDate bool
	if err := exec.QueryRow(ctx, querySubmissionPending, s.TenantID, s.StatementDate).Scan(&pending, &sameDate); err != nil {
		return err
	}
	switch {
	case sameDate:
		return ErrSubmissionExists
	case pending >= MaxPendingSubmissions:
		return ErrTooManySubmissions
	}
	_, err := exec.Exec(ctx, querySubmissionInsert, s.ID, s.TenantID, s.StatementDate, s.FileName,
		string(payload), s.TradeCount, s.ClawbackCount, s.RebateTotalUSD, s.ClawbackTotalUSD, adminID)
	return err
}

// FindSubmission returns nil, nil when the row does not exist.
func (r *SubmissionRepository) FindSubmission(ctx context.Context, id uuid.UUID) (*entity.Submission, error) {
	s, err := scanSubmission(database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, submissionSelect+` WHERE s.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return s, err
}

// SubmissionPayload returns the submitted statement as JSON; it never changes after the insert.
func (r *SubmissionRepository) SubmissionPayload(ctx context.Context, id uuid.UUID) ([]byte, error) {
	var payload string
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, `SELECT payload::text FROM statement_submissions WHERE id = $1`, id).Scan(&payload)
	return []byte(payload), err
}

// ReviewSubmission moves a PENDING row to status and locks it until the transaction ends; false when it was already reviewed.
func (r *SubmissionRepository) ReviewSubmission(ctx context.Context, id uuid.UUID, status, reason string, adminID uuid.UUID) (bool, error) {
	cmd, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, querySubmissionReview, id, status, reason, adminID)
	return err == nil && cmd.RowsAffected() == 1, err
}

// ListSubmissions returns one page, newest first, and the total.
func (r *SubmissionRepository) ListSubmissions(ctx context.Context, tenantID uuid.UUID, limit, offset int) ([]entity.Submission, int64, error) {
	exec := database.ResolveExecutor(ctx, r.db, nil)
	var total int64
	if err := exec.QueryRow(ctx, `SELECT COUNT(*) FROM statement_submissions WHERE tenant_id = $1`, tenantID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := exec.Query(ctx, submissionSelect+` WHERE s.tenant_id = $1 ORDER BY s.created_at DESC, s.id LIMIT $2 OFFSET $3`, tenantID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []entity.Submission{}
	for rows.Next() {
		s, err := scanSubmission(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *s)
	}
	return out, total, rows.Err()
}

func scanSubmission(row rowScanner) (*entity.Submission, error) {
	var s entity.Submission
	if err := row.Scan(&s.ID, &s.TenantID, &s.StatementDate, &s.FileName, &s.TradeCount, &s.ClawbackCount,
		&s.RebateTotalUSD, &s.ClawbackTotalUSD, &s.Status, &s.RejectReason, &s.SubmittedByEmail, &s.CreatedAt, &s.ReviewedAt); err != nil {
		return nil, err
	}
	return &s, nil
}
