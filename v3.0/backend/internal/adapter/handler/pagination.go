package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

type cursorPayload struct {
	Kind   string `json:"k"`
	Tenant string `json:"t"`
	Value  string `json:"v"`
	MAC    string `json:"m"`
}

func cursorKey() []byte {
	v := os.Getenv("PAGINATION_CURSOR_SECRET")
	if v == "" {
		v = "polaris-local-cursor-v1"
	}
	return []byte(v)
}
func signCursor(kind, tenant, value string) string {
	m := hmac.New(sha256.New, cursorKey())
	_, _ = m.Write([]byte(kind + "\x00" + tenant + "\x00" + value))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}
func encodeCursor(kind, tenant, value string) string {
	if value == "" {
		return ""
	}
	v := cursorPayload{Kind: kind, Tenant: tenant, Value: value, MAC: signCursor(kind, tenant, value)}
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}
func decodeCursor(raw, kind, tenant string) (string, error) {
	if raw == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return "", err
	}
	var v cursorPayload
	if json.Unmarshal(b, &v) != nil || v.Kind != kind || v.Tenant != tenant || !hmac.Equal([]byte(v.MAC), []byte(signCursor(v.Kind, v.Tenant, v.Value))) {
		return "", errors.New("invalid cursor")
	}
	return v.Value, nil
}
func strictLimit(c *gin.Context, def, max int) (int, error) {
	raw := c.DefaultQuery("limit", strconv.Itoa(def))
	v, err := strconv.Atoi(raw)
	if err != nil || v < 1 || v > max {
		apiError(c, http.StatusBadRequest, "INVALID_LIMIT", "limit must be between 1 and "+strconv.Itoa(max))
		return 0, errors.New("invalid limit")
	}
	return v, nil
}
func requestedCursor(c *gin.Context, kind, tenant string) (string, error) {
	v, err := decodeCursor(c.Query("cursor"), kind, tenant)
	if err != nil {
		apiError(c, http.StatusBadRequest, "INVALID_CURSOR", "cursor is invalid for this collection and tenant")
	}
	return v, err
}
func collection(items interface{}, kind, tenant, last string, hasMore bool) gin.H {
	next := ""
	if hasMore {
		next = encodeCursor(kind, tenant, last)
	}
	return gin.H{"items": items, "next_cursor": next, "has_more": hasMore}
}
func mapID(v interface{}) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return ""
	}
}
func auditCursor(v map[string]interface{}) string {
	var at string
	switch x := v["created_at"].(type) {
	case time.Time:
		at = x.UTC().Format(time.RFC3339Nano)
	case string:
		at = x
	}
	if at == "" {
		return ""
	}
	return at + "|" + mapID(v["audit_id"])
}
