package handler

import (
	"testing"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/Akashpg-M/polaris/backend/internal/core/registry"
)

func TestOperatorKeyHierarchy(t *testing.T) {
	tenantA, tenantB := "tenant-a", "tenant-b"
	platform := auth.OperatorPrincipal{Role: auth.PlatformAdmin}
	admin := auth.OperatorPrincipal{APIKeyID: "admin", TenantID: tenantA, Role: auth.TenantAdmin}
	if !canIssueOperatorRole(platform, nil, auth.PlatformAdmin) || !canIssueOperatorRole(platform, &tenantA, auth.TenantAdmin) {
		t.Fatal("platform hierarchy rejected allowed role")
	}
	if canIssueOperatorRole(platform, nil, auth.Operator) || canIssueOperatorRole(platform, &tenantA, auth.PlatformAdmin) {
		t.Fatal("platform accepted inconsistent role scope")
	}
	if !canIssueOperatorRole(admin, &tenantA, auth.Operator) || !canIssueOperatorRole(admin, &tenantA, auth.Viewer) {
		t.Fatal("tenant admin cannot issue subordinate role")
	}
	if canIssueOperatorRole(admin, &tenantA, auth.TenantAdmin) || canIssueOperatorRole(admin, &tenantB, auth.Viewer) {
		t.Fatal("tenant admin escalation/cross-tenant issue allowed")
	}
	if !canManageOperatorKey(admin, registry.OperatorKeyMetadata{APIKeyID: "viewer", TenantID: &tenantA, Role: string(auth.Viewer)}) {
		t.Fatal("tenant admin cannot manage viewer")
	}
	if canManageOperatorKey(admin, registry.OperatorKeyMetadata{APIKeyID: "other-admin", TenantID: &tenantA, Role: string(auth.TenantAdmin)}) || canManageOperatorKey(admin, registry.OperatorKeyMetadata{APIKeyID: "viewer", TenantID: &tenantB, Role: string(auth.Viewer)}) {
		t.Fatal("tenant admin managed peer or cross-tenant key")
	}
	if !canManageOperatorKey(admin, registry.OperatorKeyMetadata{APIKeyID: "admin", TenantID: &tenantA, Role: string(auth.TenantAdmin)}) {
		t.Fatal("tenant admin cannot rotate/revoke itself")
	}
}
