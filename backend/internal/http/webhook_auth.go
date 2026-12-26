package http

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
	"github.com/zentrix-app/zentrix-broker/pkg/core/response"
	"github.com/zentrix-app/zentrix-broker/internal/config"
)

// MaxWebhookBodyBytes is the maximum allowed size for webhook request bodies (25MB).
const MaxWebhookBodyBytes int64 = 25 * 1024 * 1024

// The signature scheme is part of the contract (brokerv1.Sign / Verify).
const (
	HeaderWebhookTimestamp = brokerv1.HeaderTimestamp
	HeaderWebhookSignature = brokerv1.HeaderSignature
	localsWebhookTenant    = "webhook_tenant_id"
)

// SignWebhook computes the signature header value (used by tests).
var SignWebhook = brokerv1.Sign

// WebhookSources returns a broker's live tenant and secret; false when webhooks must be refused.
type WebhookSources interface {
	Webhook(code string) (config.WebhookSource, bool)
}

// VerifyWebhookSignature authenticates /webhooks/:broker. A broker without a
// configured secret is rejected, so an unconfigured broker fails closed. On
// success the broker's tenant is stored for the handler.
func VerifyWebhookSignature(sources WebhookSources, now func() time.Time) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			src, ok := sources.Webhook(strings.ToLower(c.Param("broker")))
			if !ok || len(src.Secret) == 0 {
				return response.Unauthorized(c, "unknown broker")
			}

			var reader io.Reader = c.Request().Body
			if c.Response() != nil && c.Response().Writer != nil {
				reader = http.MaxBytesReader(c.Response().Writer, c.Request().Body, MaxWebhookBodyBytes)
			} else {
				reader = http.MaxBytesReader(nil, c.Request().Body, MaxWebhookBodyBytes)
			}

			bodyBytes, err := io.ReadAll(reader)
			if err != nil {
				var maxBytesErr *http.MaxBytesError
				if errors.As(err, &maxBytesErr) {
					return response.BadRequest(c, "request body exceeds maximum limit of 25MB")
				}
				return response.BadRequest(c, "failed to read webhook body")
			}
			c.Request().Body = io.NopCloser(bytes.NewReader(bodyBytes))

			timestamp := c.Request().Header.Get(HeaderWebhookTimestamp)
			signature := c.Request().Header.Get(HeaderWebhookSignature)

			if err := brokerv1.Verify(src.Secret, timestamp, signature, bodyBytes, now()); err != nil {
				return response.Unauthorized(c, err.Error())
			}

			c.Set(localsWebhookTenant, src.TenantID)
			return next(c)
		}
	}
}

func webhookTenant(c echo.Context) (uuid.UUID, bool) {
	id, ok := c.Get(localsWebhookTenant).(uuid.UUID)
	return id, ok && id != uuid.Nil
}
