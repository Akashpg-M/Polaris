package auth

import "testing"

func TestPermissionNamesFollowAuthorizationPolicy(t *testing.T) {
	for _, role := range []Role{PlatformAdmin, TenantAdmin, Operator, Viewer} {
		if len(PermissionNames(role)) == 0 {
			t.Fatalf("role %s has no read permissions", role)
		}
	}
	if hasPermission(PermissionNames(Viewer), "registry:write") || hasPermission(PermissionNames(Operator), "command:retry") {
		t.Fatal("least-privileged role received administrative permissions")
	}
	if !hasPermission(PermissionNames(TenantAdmin), "registry:write") || !hasPermission(PermissionNames(PlatformAdmin), "audit:read") {
		t.Fatal("administrator permission mapping is incomplete")
	}
}

func hasPermission(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}
