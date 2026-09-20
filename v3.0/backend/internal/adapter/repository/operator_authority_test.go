package repository

import (
	"database/sql"
	"testing"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
)

func TestOperatorTenantLifecycleAuthority(t *testing.T) {
	statuses := []string{"ACTIVE", "SUSPENDED", "DEACTIVATED"}
	roles := []auth.Role{auth.TenantAdmin, auth.Operator, auth.Viewer}
	for _, role := range roles {
		for _, status := range statuses {
			got := operatorTenantActive(role, sql.NullString{String: "tenant-a", Valid: true}, sql.NullString{String: status, Valid: true})
			if got != (status == "ACTIVE") {
				t.Fatalf("role=%s status=%s active=%v", role, status, got)
			}
		}
	}
	for _, status := range statuses {
		if !operatorTenantActive(auth.PlatformAdmin, sql.NullString{}, sql.NullString{String: status, Valid: true}) {
			t.Fatalf("global platform admin rejected for tenant status %s", status)
		}
	}
	if operatorTenantActive(auth.Operator, sql.NullString{}, sql.NullString{}) {
		t.Fatal("tenant-scoped operator accepted without tenant")
	}
}
