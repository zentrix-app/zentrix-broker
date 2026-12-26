package http

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/internal/service"
	"github.com/zentrix-app/zentrix-broker/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
	"github.com/zentrix-app/zentrix-broker/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-broker/pkg/core/response"
	"github.com/zentrix-app/zentrix-broker/pkg/core/security"
)

// AdminAccess loads the admin's live role and tenant scope; mount it after RequireAdminToken.
// Without the tables of migrations 000006 to 000022 it cannot authorise anyone and answers 503.
func AdminAccess(db database.DBTX, log logger.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
			if caller == nil || !caller.IsAdmin {
				return response.Forbidden(c, "admin access required")
			}
			id, err := uuid.Parse(caller.AdminID)
			if err != nil {
				return response.Unauthorized(c, "Invalid token")
			}
			access, err := adminaccess.Load(c.Request().Context(), db, id)
			switch {
			case errors.Is(err, adminaccess.ErrInactive):
				return response.Unauthorized(c, "admin is not active")
			case database.IsUndefinedSchema(err):
				log.Error("admin request refused: admin access tables are missing, run the monolith's cmd/migrate (000006 to 000022)", logger.Error(err))
				return response.Error(c, http.StatusServiceUnavailable, "admin access is not available yet", nil)
			case err != nil:
				return response.InternalError(c, "load admin access failed", err)
			case access.TokenRevoked(caller.IssuedAt):
				return response.Unauthorized(c, "session was revoked, log in again")
			case !access.MayCall(c.Request().Method, c.Path()):
				return response.Forbidden(c, "this account may not use this feature")
			}
			adminaccess.Set(c, access)
			return next(c)
		}
	}
}

func tenantForbidden(c echo.Context) error {
	return response.Forbidden(c, "tenant is outside your scope")
}

// Auditor stores one admin action on the transaction in ctx.
type Auditor func(ctx context.Context, e adminaccess.Entry) error

// NewAuditor writes to admin_audit_logs.
func NewAuditor(db database.DBTX) Auditor {
	return func(ctx context.Context, e adminaccess.Entry) error {
		return adminaccess.Record(ctx, db, e)
	}
}

// maxAuditBindings bounds one audit row; further bindings continue in follow-up rows so none is lost.
const maxAuditBindings = 500

func (h *BrokerHandler) auditStatement(c echo.Context, action string) service.CommitHook {
	return h.auditStatementFrom(c, action, "broker", strings.ToLower(c.Param("broker")))
}

// auditStatementFrom also records where the statement came from.
func (h *BrokerHandler) auditStatementFrom(c echo.Context, action, originKey, origin string) service.CommitHook {
	access := adminaccess.From(c)
	return func(ctx context.Context, rec *entity.StatementRecord, res *service.Result) error {
		return h.record(ctx, access, res.Bindings, adminaccess.Entry{
			Action: action, TenantID: rec.TenantID, TargetType: "broker_statement", TargetID: rec.ID.String(),
		}, map[string]any{
			originKey: origin, "statement_date": rec.StatementDate, "status": rec.Status, "lines_total": rec.LinesTotal,
			"lines_accepted": rec.LinesAccepted, "lines_rejected": rec.LinesRejected,
		})
	}
}

func (h *BrokerHandler) auditSubmission(c echo.Context, action string) service.SubmissionHook {
	access := adminaccess.From(c)
	return func(ctx context.Context, sub *entity.Submission) error {
		return h.record(ctx, access, nil, adminaccess.Entry{
			Action: action, TenantID: sub.TenantID, TargetType: "statement_submission", TargetID: sub.ID.String(),
		}, map[string]any{
			"statement_date": sub.StatementDate, "file_name": sub.FileName, "status": sub.Status, "trade_count": sub.TradeCount,
			"clawback_count": sub.ClawbackCount, "rebate_total_usd": sub.RebateTotalUSD, "clawback_total_usd": sub.ClawbackTotalUSD,
			"reject_reason": sub.RejectReason,
		})
	}
}

func (h *BrokerHandler) auditCSV(c echo.Context, tenantID uuid.UUID, fileName string) service.CommitHook {
	access := adminaccess.From(c)
	return func(ctx context.Context, _ *entity.StatementRecord, res *service.Result) error {
		return h.record(ctx, access, res.Bindings, adminaccess.Entry{
			Action: "statement.csv_upload", TenantID: tenantID, TargetType: "tenant", TargetID: tenantID.String(),
		}, map[string]any{"file_name": fileName, "lines_accepted": res.Accepted, "lines_rejected": res.Rejected})
	}
}

func (h *BrokerHandler) record(ctx context.Context, access *adminaccess.Access, bindings []service.AccountBinding, e adminaccess.Entry, value map[string]any) error {
	if access == nil {
		return errors.New("admin access was not loaded")
	}
	e.AdminID, e.Category = access.AdminID, adminaccess.CategoryStatement
	first := bindings[:min(len(bindings), maxAuditBindings)]
	value["bindings_total"] = len(bindings)
	if len(first) > 0 {
		value["bindings"] = first
	}
	e.NewValue = value
	if err := h.audit(ctx, e); err != nil {
		return err
	}
	e.Action = "statement.account_bindings"
	for part := range slices.Chunk(bindings[len(first):], maxAuditBindings) {
		e.NewValue = map[string]any{"bindings": part}
		if err := h.audit(ctx, e); err != nil {
			return err
		}
	}
	return nil
}
