package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/internal/repository"
)

var (
	ErrSubmissionExists     = repository.ErrSubmissionExists
	ErrTooManySubmissions   = repository.ErrTooManySubmissions
	ErrSubmissionNotPending = errors.New("submission_not_pending")
	ErrSubmissionTooOld     = errors.New("statement_date_too_old")
)

const (
	maxFileName = 255
	// maxSubmissionAgeDays is how far back a broker may hand in a statement itself; older days go through a super admin.
	maxSubmissionAgeDays = 90
)

// maxSubmissionTotal is the first amount NUMERIC(20,6) cannot hold.
var maxSubmissionTotal = decimal.New(1, 14)

// Submissions holds statements a broker uploads itself until a super admin approves or rejects them.
type Submissions struct {
	repo      *repository.SubmissionRepository
	processor *Processor
}

// SubmissionHook runs in the transaction that changes a submission; an error rolls it back.
type SubmissionHook func(ctx context.Context, sub *entity.Submission) error

func NewSubmissions(repo *repository.SubmissionRepository, processor *Processor) *Submissions {
	return &Submissions{repo: repo, processor: processor}
}

// Submit stores a statement as PENDING after the same envelope and totals checks as an upload. It credits nothing.
func (s *Submissions) Submit(ctx context.Context, tenantID, adminID uuid.UUID, st *entity.Statement, fileName string, hook SubmissionHook) (*entity.Submission, error) {
	if err := st.ValidateHeader(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if st.StatementDate < s.processor.now().UTC().AddDate(0, 0, -maxSubmissionAgeDays).Format(time.DateOnly) {
		return nil, ErrSubmissionTooOld
	}
	if st.Totals.RebateTotalUsd.Abs().GreaterThanOrEqual(maxSubmissionTotal) || st.Totals.ClawbackTotalUsd.Abs().GreaterThanOrEqual(maxSubmissionTotal) {
		return nil, fmt.Errorf("%w: totals are out of range", ErrInvalidEnvelope)
	}
	payload, err := json.Marshal(st)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if !storableJSON(payload) {
		return nil, fmt.Errorf("%w: the statement contains invalid characters", ErrInvalidEnvelope)
	}

	sub := &entity.Submission{
		ID: uuid.New(), TenantID: tenantID, StatementDate: st.StatementDate, FileName: clipText(fileName, maxFileName),
		TradeCount: len(st.Trades), ClawbackCount: len(st.Clawbacks),
		RebateTotalUSD: st.Totals.RebateTotalUsd, ClawbackTotalUSD: st.Totals.ClawbackTotalUsd,
	}
	err = s.processor.inTx(ctx, func(ctx context.Context) error {
		if err := s.repo.CreateSubmission(ctx, sub, payload, adminID); err != nil {
			return err
		}
		if sub, err = s.repo.FindSubmission(ctx, sub.ID); err != nil {
			return err
		}
		return hook(ctx, sub)
	})
	if err != nil {
		return nil, err
	}
	return sub, nil
}

// List returns one page of a tenant's submissions, newest first, and the total.
func (s *Submissions) List(ctx context.Context, tenantID uuid.UUID, limit, offset int) ([]entity.Submission, int64, error) {
	return s.repo.ListSubmissions(ctx, tenantID, limit, offset)
}

// Find returns nil, nil when the submission does not exist.
func (s *Submissions) Find(ctx context.Context, id uuid.UUID) (*entity.Submission, error) {
	return s.repo.FindSubmission(ctx, id)
}

// Approve processes the submission as an uploaded statement. The status change and the money commit together.
func (s *Submissions) Approve(ctx context.Context, sub *entity.Submission, adminID uuid.UUID, hooks ...CommitHook) (*Result, error) {
	if sub.Status != entity.SubmissionPending {
		return nil, ErrSubmissionNotPending
	}
	payload, err := s.repo.SubmissionPayload(ctx, sub.ID)
	if err != nil {
		return nil, err
	}
	var st entity.Statement
	if err := json.Unmarshal(payload, &st); err != nil {
		return nil, fmt.Errorf("stored submission %s: %w", sub.ID, err)
	}
	// Handed in before its day was over it may miss lines, however late it is approved.
	receivedAt := s.processor.now()
	if day, err := entity.ParseStatementDate(st.StatementDate); err == nil && sub.CreatedAt.Before(day.AddDate(0, 0, 1)) {
		receivedAt = sub.CreatedAt
	}
	return s.processor.processStatement(ctx, sub.TenantID, &st, entity.StatementSourceUpload, receivedAt, func(ctx context.Context) error {
		return s.review(ctx, sub.ID, entity.SubmissionApproved, "", adminID)
	}, hooks)
}

// Reject closes the submission without processing it, so the broker can hand in a corrected one.
func (s *Submissions) Reject(ctx context.Context, sub *entity.Submission, adminID uuid.UUID, reason string, hook SubmissionHook) (*entity.Submission, error) {
	var out *entity.Submission
	err := s.processor.inTx(ctx, func(ctx context.Context) error {
		if err := s.review(ctx, sub.ID, entity.SubmissionRejected, reason, adminID); err != nil {
			return err
		}
		var err error
		if out, err = s.repo.FindSubmission(ctx, sub.ID); err != nil {
			return err
		}
		return hook(ctx, out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Submissions) review(ctx context.Context, id uuid.UUID, status, reason string, adminID uuid.UUID) error {
	ok, err := s.repo.ReviewSubmission(ctx, id, status, reason, adminID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrSubmissionNotPending
	}
	return nil
}
