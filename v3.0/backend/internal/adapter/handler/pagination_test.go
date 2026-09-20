package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCursorIsOpaqueTenantBoundAndTamperEvident(t *testing.T) {
	t.Setenv("PAGINATION_CURSOR_SECRET", "test-secret")
	raw := encodeCursor("devices", "tenant-a", "device-2")
	if raw == "" || raw == "device-2" {
		t.Fatal("cursor is not opaque")
	}
	value, err := decodeCursor(raw, "devices", "tenant-a")
	if err != nil || value != "device-2" {
		t.Fatalf("value=%s err=%v", value, err)
	}
	for _, test := range []struct{ raw, kind, tenant string }{{raw + "x", "devices", "tenant-a"}, {raw, "tasks", "tenant-a"}, {raw, "devices", "tenant-b"}} {
		if _, err = decodeCursor(test.raw, test.kind, test.tenant); err == nil {
			t.Fatalf("accepted invalid cursor %+v", test)
		}
	}
}
func TestStrictLimitRejectsInvalidValues(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, value := range []string{"0", "101", "abc", "-1"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/?limit="+value, nil)
		if _, err := strictLimit(c, 50, 100); err == nil || w.Code != 400 {
			t.Fatalf("value=%s code=%d err=%v", value, w.Code, err)
		}
	}
}
