package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/gin-gonic/gin"
)

func meRouter(principal auth.OperatorPrincipal) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := &RegistryAPI{}
	r.GET("/me", func(c *gin.Context) { c.Set(operatorPrincipalKey, principal) }, api.me)
	return r
}

func TestMeReturnsAuthoritativeRoleTenantAndPermissions(t *testing.T) {
	for _, role := range []auth.Role{auth.TenantAdmin, auth.Operator, auth.Viewer} {
		r := meRouter(auth.OperatorPrincipal{APIKeyID: "principal", TenantID: "tenant-a", Role: role})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/me", nil))
		var response struct {
			Data struct {
				PrincipalID string    `json:"principal_id"`
				Role        auth.Role `json:"role"`
				Scope       string    `json:"scope"`
				TenantID    string    `json:"tenant_id"`
				Permissions []string  `json:"permissions"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || response.Data.PrincipalID != "principal" || response.Data.Role != role || response.Data.Scope != "TENANT" || response.Data.TenantID != "tenant-a" || len(response.Data.Permissions) == 0 {
			t.Fatalf("role=%s response=%s", role, w.Body.String())
		}
	}
}

func TestMeKeepsPlatformTenantSelectionSeparate(t *testing.T) {
	r := meRouter(auth.OperatorPrincipal{APIKeyID: "platform", Role: auth.PlatformAdmin})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("X-Tenant-ID", "tenant-a")
	r.ServeHTTP(w, req)
	var response struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data["scope"] != "GLOBAL" || response.Data["selected_tenant_id"] != "tenant-a" {
		t.Fatalf("response=%s", w.Body.String())
	}
	if _, exists := response.Data["tenant_id"]; exists {
		t.Fatalf("platform identity claimed tenant membership: %s", w.Body.String())
	}
}
