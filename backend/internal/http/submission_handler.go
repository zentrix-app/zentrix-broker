package http

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/internal/service"
	"github.com/zentrix-app/zentrix-broker/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-broker/pkg/core/response"
)

const (
	// maxSubmissionBytes equals the limit of a pulled statement.
	maxSubmissionBytes int64 = 64 << 20
	maxReviewBytes     int64 = 16 << 10
	maxRejectReason          = 500

	defaultPageSize = 20
	maxPageSize     = 100
	maxPage         = 1_000_000
)

// SubmitStatement handles POST /api/v1/brokers/{broker}/submissions
// @Summary Hand In a Daily Statement For Approval
// @Description Any admin of the tenant, including the broker's own TENANT account. The totals must match the lines. Nothing is credited until a SUPER_ADMIN approves it.
// @Tags Brokers
// @Accept json
// @Produce json
// @Param broker path string true "Broker Identifier" default(exness)
// @Param file_name query string false "Name of the uploaded file, shown to the reviewer"
// @Param request body entity.Statement true "Daily statement"
// @Success 201 {object} response.ResponseModel{data=entity.Submission} "waiting for approval"
// @Failure 400 {object} response.ResponseModel "Invalid statement or totals mismatch"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Unknown broker"
// @Failure 409 {object} response.ResponseModel "submission_already_pending or too_many_pending_submissions (10 per broker)"
// @Failure 422 {object} response.ResponseModel "statement_date_too_old (more than 90 days)"
// @Security BearerAuth
// @Router /brokers/{broker}/submissions [post]
func (h *BrokerHandler) SubmitStatement(ctx echo.Context) error {
	tenantID, ok, err := h.brokerTenant(ctx)
	if !ok {
		return err
	}
	var st entity.Statement
	if err := decodeBody(http.MaxBytesReader(ctx.Response().Writer, ctx.Request().Body, maxSubmissionBytes), &st); err != nil {
		return response.BadRequest(ctx, "invalid JSON statement: "+err.Error())
	}
	sub, err := h.submissions.Submit(ctx.Request().Context(), tenantID, adminaccess.From(ctx).AdminID, &st, ctx.QueryParam("file_name"),
		h.auditSubmission(ctx, "statement.submit"))
	if err != nil {
		return h.fail(ctx, err)
	}
	return response.Created(ctx, "statement submitted", sub)
}

// ListSubmissions handles GET /api/v1/brokers/{broker}/submissions
// @Summary List Statement Submissions
// @Tags Brokers
// @Produce json
// @Param broker path string true "Broker Identifier" default(exness)
// @Param page query int false "Page" default(1)
// @Param page_size query int false "Page size, at most 100" default(20)
// @Success 200 {object} response.ResponsePaginationModel{data=[]entity.Submission} "newest first"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Unknown broker"
// @Security BearerAuth
// @Router /brokers/{broker}/submissions [get]
func (h *BrokerHandler) ListSubmissions(ctx echo.Context) error {
	tenantID, ok, err := h.brokerTenant(ctx)
	if !ok {
		return err
	}
	page, size := queryInt(ctx, "page", 1, maxPage), queryInt(ctx, "page_size", defaultPageSize, maxPageSize)
	subs, total, err := h.submissions.List(ctx.Request().Context(), tenantID, size, (page-1)*size)
	if err != nil {
		return h.fail(ctx, err)
	}
	return response.SuccessPagination(ctx, http.StatusOK, "statement submissions", response.NewPagination(page, size, total), subs)
}

// ApproveSubmission handles POST /api/v1/brokers/submissions/{id}/approve
// @Summary Approve a Submitted Statement
// @Description SUPER_ADMIN only: processes the statement as an upload, which credits member balances. A submission is processed at most once.
// @Tags Brokers
// @Produce json
// @Param id path string true "Submission UUID"
// @Success 200 {object} response.ResponseModel{data=service.Result} "statement processed"
// @Failure 404 {object} response.ResponseModel "Unknown submission"
// @Failure 409 {object} response.ResponseModel "Already reviewed"
// @Failure 503 {object} response.ResponseModel "Database unavailable, still pending, retry"
// @Security BearerAuth
// @Router /brokers/submissions/{id}/approve [post]
func (h *BrokerHandler) ApproveSubmission(ctx echo.Context) error {
	sub, err := h.findSubmission(ctx)
	if sub == nil {
		return err
	}
	res, err := h.submissions.Approve(ctx.Request().Context(), sub, adminaccess.From(ctx).AdminID,
		h.auditStatementFrom(ctx, "statement.submission_approve", "submission_id", sub.ID.String()))
	if err != nil {
		return h.fail(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "statement processed", res)
}

type rejectSubmissionRequest struct {
	Reason string `json:"reason"`
}

// RejectSubmission handles POST /api/v1/brokers/submissions/{id}/reject
// @Summary Reject a Submitted Statement
// @Description SUPER_ADMIN only. Nothing is processed; the broker sees the reason and may submit the date again.
// @Tags Brokers
// @Accept json
// @Produce json
// @Param id path string true "Submission UUID"
// @Param request body rejectSubmissionRequest true "Reason, 1 to 500 characters"
// @Success 200 {object} response.ResponseModel{data=entity.Submission} "rejected"
// @Failure 400 {object} response.ResponseModel "Missing reason"
// @Failure 404 {object} response.ResponseModel "Unknown submission"
// @Failure 409 {object} response.ResponseModel "Already reviewed"
// @Security BearerAuth
// @Router /brokers/submissions/{id}/reject [post]
func (h *BrokerHandler) RejectSubmission(ctx echo.Context) error {
	var body rejectSubmissionRequest
	if err := decodeBody(http.MaxBytesReader(ctx.Response().Writer, ctx.Request().Body, maxReviewBytes), &body); err != nil {
		return response.BadRequest(ctx, "invalid JSON body: "+err.Error())
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" || utf8.RuneCountInString(reason) > maxRejectReason || strings.ContainsRune(reason, 0) {
		return response.BadRequest(ctx, "reason must have 1 to 500 characters")
	}
	sub, err := h.findSubmission(ctx)
	if sub == nil {
		return err
	}
	out, err := h.submissions.Reject(ctx.Request().Context(), sub, adminaccess.From(ctx).AdminID, reason, h.auditSubmission(ctx, "statement.submission_reject"))
	if err != nil {
		return h.fail(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "submission rejected", out)
}

// findSubmission writes the response itself and returns nil when the caller may not go on.
func (h *BrokerHandler) findSubmission(ctx echo.Context) (*entity.Submission, error) {
	id, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return nil, response.BadRequest(ctx, "id must be a UUID")
	}
	sub, err := h.submissions.Find(ctx.Request().Context(), id)
	switch {
	case err != nil:
		return nil, h.fail(ctx, err)
	case sub == nil:
		return nil, response.NotFound(ctx, "submission not found")
	case !adminaccess.From(ctx).CanAccessTenant(sub.TenantID):
		return nil, tenantForbidden(ctx)
	}
	return sub, nil
}

type retryIngestResponse struct {
	ID     uuid.UUID `json:"id"`
	Status string    `json:"status" example:"RESOLVED"`
}

// RetryIngestFailure handles POST /api/v1/brokers/ingest-failures/{id}/retry
// @Summary Process a Refused Line Again
// @Description SUPER_ADMIN, or an OPERATOR with access to the tenant. Runs the stored statement line or webhook event again; the caller cannot change its content.
// @Tags Brokers
// @Produce json
// @Param id path string true "Ingest failure UUID"
// @Success 200 {object} response.ResponseModel{data=retryIngestResponse} "accepted"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Unknown failure"
// @Failure 409 {object} response.ResponseModel "Already resolved or ignored"
// @Failure 422 {object} response.ResponseModel "Still refused, with the reason"
// @Security BearerAuth
// @Router /brokers/ingest-failures/{id}/retry [post]
func (h *BrokerHandler) RetryIngestFailure(ctx echo.Context) error {
	id, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return response.BadRequest(ctx, "id must be a UUID")
	}
	access := adminaccess.From(ctx)
	f, err := h.processor.FindIngestFailure(ctx.Request().Context(), id)
	switch {
	case err != nil:
		return h.fail(ctx, err)
	case f == nil:
		return response.NotFound(ctx, "ingest failure not found")
	case !access.CanAccessTenant(f.TenantID):
		return tenantForbidden(ctx)
	}
	res, err := h.processor.RetryIngestFailure(ctx.Request().Context(), f, access.AdminID, func(txCtx context.Context, res *service.Result) error {
		value := map[string]any{"source": f.Source, "kind": f.Kind, "ref": f.Ref, "accepted": res.Rejected == 0}
		if res.Rejected > 0 {
			value["reason"] = res.Errors[0].Reason
		}
		return h.record(txCtx, access, res.Bindings, adminaccess.Entry{
			Action: "statement.failure_retry", TenantID: f.TenantID, TargetType: "ingest_failure", TargetID: f.ID.String(),
		}, value)
	})
	if err != nil {
		return h.fail(ctx, err)
	}
	if res.Rejected > 0 {
		return response.UnprocessableEntity(ctx, res.Errors[0].Reason)
	}
	return response.Success(ctx, http.StatusOK, "line accepted", retryIngestResponse{ID: f.ID, Status: entity.IngestResolved})
}

func queryInt(ctx echo.Context, name string, fallback, limit int) int {
	n, err := strconv.Atoi(ctx.QueryParam(name))
	if err != nil && !errors.Is(err, strconv.ErrRange) || n < 1 {
		return fallback
	}
	return min(n, limit)
}
