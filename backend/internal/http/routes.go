package http

import (
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
	"github.com/zentrix-app/zentrix-broker/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
	"github.com/zentrix-app/zentrix-broker/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-broker/pkg/core/security"
	_ "github.com/zentrix-app/zentrix-broker/docs"
)

type Handlers struct {
	BrokerHandler *BrokerHandler
}

// SetupRoutes registers broker routes. Webhooks are authenticated per broker
// with an HMAC signature (see webhook_auth.go); everything else is admin-only and
// scoped to the admin's tenants by access (see AdminAccess).
func SetupRoutes(e *echo.Echo, handler *BrokerHandler, appLogger logger.Logger, jwtManager *security.JWTManager, webhooks WebhookSources, access echo.MiddlewareFunc) {
	e.GET("/swagger/*", echoSwagger.EchoWrapHandler(echoSwagger.InstanceName("broker")))
	e.GET("/swagger/broker", func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/swagger/broker/index.html")
	})
	e.GET("/swagger/broker/*", echoSwagger.EchoWrapHandler(echoSwagger.InstanceName("broker")))

	e.GET("/health", handler.HealthCheck)

	v1 := e.Group("/api/v1")
	brokers := v1.Group("/brokers")
	admin := middleware.RequireAdminToken(jwtManager)

	brokers.GET("", handler.ListBrokers)
	brokers.GET("/", handler.ListBrokers)
	brokers.POST("/webhooks/:broker", handler.WebhookIngest, VerifyWebhookSignature(webhooks, time.Now))

	// Uploaded content becomes member balances, so only a super admin may supply it; a pull reads the configured source.
	brokers.POST("/reports/csv", handler.UploadCSVReport, admin, access, adminaccess.RequireSuperAdmin())
	brokers.POST("/:broker/statements", handler.UploadStatement, admin, access, adminaccess.RequireSuperAdmin())
	brokers.POST("/:broker/statements/pull", handler.PullStatement, admin, access)
	brokers.GET("/:broker/partners", handler.ListPartners, admin, access)
}
