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
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
	"github.com/zentrix-app/zentrix-broker/pkg/core/response"
)

// Purger deletes test data in one transaction.
type Purger interface {
	Purge(ctx context.Context, tenantID uuid.UUID, req brokerv1.PurgeRequest) (*entity.PurgeResult, error)
}

// PurgeHandler lets a test broker delete its own clients and trades; every other broker is refused.
type PurgeHandler struct {
	purger Purger
	codes  []string
	logger logger.Logger
}

func NewPurgeHandler(purger Purger, testCodes []string, log logger.Logger) *PurgeHandler {
	return &PurgeHandler{purger: purger, codes: testCodes, logger: log}
}

type purgeRefusal struct {
	Code string `json:"code"`
}

// Purge handles POST /api/v1/brokers/webhooks/:broker/purge, signed like a webhook.
func (h *PurgeHandler) Purge(ctx echo.Context) error {
	tenantID, ok := webhookTenant(ctx)
	if !ok {
		return response.Unauthorized(ctx, "webhook not authenticated")
	}
	broker := strings.ToLower(ctx.Param("broker"))
	if !slices.Contains(h.codes, broker) {
		return refusePurge(ctx, http.StatusForbidden, brokerv1.PurgeDisabled, "this is not a test broker")
	}
	var req brokerv1.PurgeRequest
	if err := decodeBody(ctx.Request().Body, &req); err != nil {
		return response.BadRequest(ctx, "invalid JSON: "+err.Error())
	}
	if err := req.Validate(); err != nil {
		return response.BadRequest(ctx, err.Error())
	}
	res, err := h.purger.Purge(ctx.Request().Context(), tenantID, req)
	var refused *entity.PurgeRefused
	if errors.As(err, &refused) {
		return refusePurge(ctx, http.StatusConflict, refused.Code, refused.Reason)
	}
	if err != nil {
		h.logger.Error("purge failed", logger.Error(err))
		return response.Error(ctx, http.StatusServiceUnavailable, "temporarily unavailable, retry later", nil)
	}
	h.logger.Warn("test data purged", logger.String("broker", broker), logger.String("client_id", req.ClientID), logger.String("account_number", req.AccountNumber))
	return response.Success(ctx, http.StatusOK, "purged", res)
}

func refusePurge(ctx echo.Context, status int, code, message string) error {
	return ctx.JSON(status, map[string]any{"success": false, "message": message, "data": purgeRefusal{Code: code}})
}
