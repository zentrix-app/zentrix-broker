package http

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-broker/internal/config"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/internal/registry"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
)

type fakePurger struct {
	tenants []uuid.UUID
	err     error
}

func (f *fakePurger) Purge(_ context.Context, tenant uuid.UUID, _ brokerv1.PurgeRequest) (*entity.PurgeResult, error) {
	f.tenants = append(f.tenants, tenant)
	return &entity.PurgeResult{}, f.err
}

func TestPurgeIsOnlyForSignedTestBrokers(t *testing.T) {
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "error"}))
	purger := &fakePurger{}
	h := NewPurgeHandler(purger, []string{"exness"}, log)
	e := echo.New()
	e.POST("/:broker/purge", h.Purge, VerifyWebhookSignature(registry.New(&config.Config{
		Webhooks: testWebhooks, Tenants: map[string]uuid.UUID{"exness": exnessTenant, "xm": xmTenant},
	}, nil, nil, log), time.Now))
	call := func(broker string, secret []byte, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/"+broker+"/purge", bytes.NewBufferString(body))
		ts, sig := brokerv1.SignNow(secret, []byte(body), time.Now())
		req.Header.Set(HeaderWebhookTimestamp, ts)
		req.Header.Set(HeaderWebhookSignature, sig)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	version := `{"schema_version":"` + brokerv1.SchemaVersion + `"`
	ok := version + `,"client_id":"c"}`

	require.Equal(t, http.StatusUnauthorized, call("exness", xmSecret, ok).Code)
	res := call("xm", xmSecret, ok)
	require.Equal(t, http.StatusForbidden, res.Code)
	require.Contains(t, res.Body.String(), brokerv1.PurgeDisabled)
	for _, bad := range []string{version + `}`, version + `,"client_id":"c","account_number":"1"}`, `{"client_id":"c"}`, version + `,"events":[]}`} {
		require.Equal(t, http.StatusBadRequest, call("exness", exnessSecret, bad).Code, bad)
	}
	require.Empty(t, purger.tenants)

	require.Equal(t, http.StatusOK, call("exness", exnessSecret, ok).Code)
	require.Equal(t, []uuid.UUID{exnessTenant}, purger.tenants)
	purger.err = &entity.PurgeRefused{Code: brokerv1.PurgeReleased, Reason: "x"}
	res = call("exness", exnessSecret, ok)
	require.Equal(t, http.StatusConflict, res.Code)
	require.Contains(t, res.Body.String(), brokerv1.PurgeReleased)
}
