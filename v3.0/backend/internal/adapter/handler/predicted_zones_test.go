package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Akashpg-M/polaris/backend/internal/application/orchestrator"
	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/gin-gonic/gin"
)

type predictedZoneStub struct {
	tenant string
	err    error
	done   <-chan struct{}
}

func (s *predictedZoneStub) GetTargetZones(ctx context.Context, tenant string) ([]orchestrator.Zone, error) {
	s.tenant = tenant
	if s.done != nil {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []orchestrator.Zone{{ID: "zone", TenantID: tenant}}, s.err
}

func predictedRouter(principal auth.OperatorPrincipal, provider PredictedZoneProvider) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/zones", func(c *gin.Context) {
		c.Set(operatorPrincipalKey, principal)
		c.Next()
	}, PredictedZonesHandler(provider))
	return r
}

func TestPredictedZonesUsesAuthoritativeTenant(t *testing.T) {
	provider := &predictedZoneStub{}
	r := predictedRouter(auth.OperatorPrincipal{TenantID: "tenant-a", Role: auth.Viewer}, provider)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/zones?tenant_id=tenant-b", nil))
	if w.Code != http.StatusOK || provider.tenant != "tenant-a" {
		t.Fatalf("status=%d provider tenant=%q", w.Code, provider.tenant)
	}
	var body struct {
		Data []orchestrator.Zone `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body.Data) != 1 || body.Data[0].TenantID != "tenant-a" {
		t.Fatalf("unexpected response: %s (%v)", w.Body.String(), err)
	}
}

func TestPredictedZonesRequiresPlatformTenant(t *testing.T) {
	provider := &predictedZoneStub{}
	r := predictedRouter(auth.OperatorPrincipal{Role: auth.PlatformAdmin}, provider)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/zones", nil))
	if w.Code != http.StatusBadRequest || provider.tenant != "" {
		t.Fatalf("status=%d provider tenant=%q", w.Code, provider.tenant)
	}
}

func TestPredictedZonesPropagatesCancellation(t *testing.T) {
	provider := &predictedZoneStub{done: make(chan struct{})}
	r := predictedRouter(auth.OperatorPrincipal{TenantID: "tenant-a", Role: auth.Viewer}, provider)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/zones", nil).WithContext(ctx))
	if w.Code != http.StatusServiceUnavailable || !errors.Is(context.Canceled, context.Canceled) {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}
