package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/gin-gonic/gin"
)

var idempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

type idempotencyGuard struct {
	store                             *repository.RegistryStore
	principal, tenant, operation, key string
	secret, claimed, completed        bool
}

func beginIdempotency(c *gin.Context, store *repository.RegistryStore, tenant, operation string, request any, secret bool) (*idempotencyGuard, bool) {
	key := c.GetHeader("Idempotency-Key")
	guard := &idempotencyGuard{store: store, tenant: tenant, operation: operation, key: key, secret: secret}
	if key == "" {
		return guard, true
	}
	if !idempotencyKeyPattern.MatchString(key) {
		apiError(c, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", "Idempotency-Key must contain 1-128 safe characters")
		return nil, false
	}
	principal, ok := Principal(c)
	if !ok {
		apiError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "Operator API key is required")
		return nil, false
	}
	guard.principal = principal.APIKeyID
	canonical, err := json.Marshal(request)
	if err != nil {
		apiError(c, 400, "INVALID_REQUEST", "Request cannot be canonicalized")
		return nil, false
	}
	digest := sha256.Sum256(canonical)
	claimed, replay, err := store.BeginIdempotency(c.Request.Context(), guard.principal, tenant, operation, key, hex.EncodeToString(digest[:]), 24*time.Hour)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrIdempotencyConflict):
			apiError(c, 409, "IDEMPOTENCY_CONFLICT", err.Error())
		case errors.Is(err, repository.ErrIdempotencyInProgress):
			apiError(c, 409, "REQUEST_IN_PROGRESS", err.Error())
		case errors.Is(err, repository.ErrSecretReplay):
			apiError(c, 409, "SECRET_ALREADY_ISSUED", "The one-time secret was already issued and cannot be replayed")
		default:
			apiError(c, 500, "IDEMPOTENCY_ERROR", "Idempotency state could not be established")
		}
		return nil, false
	}
	guard.claimed = claimed
	if !claimed {
		var data any
		if len(replay.ResponseBody) > 0 && json.Unmarshal(replay.ResponseBody, &data) != nil {
			apiError(c, 500, "IDEMPOTENCY_ERROR", "Stored response is invalid")
			return nil, false
		}
		apiData(c, replay.ResponseStatus, data)
		return nil, false
	}
	return guard, true
}

func (g *idempotencyGuard) Complete(c *gin.Context, status int, data any) bool {
	if g == nil || g.key == "" {
		return true
	}
	if err := g.store.CompleteIdempotency(c.Request.Context(), g.principal, g.tenant, g.operation, g.key, status, data, g.secret); err != nil {
		apiError(c, 500, "IDEMPOTENCY_ERROR", "Mutation succeeded but its replay record could not be finalized")
		return false
	}
	g.completed = true
	return true
}

func (g *idempotencyGuard) Abort() {
	if g == nil || g.key == "" || !g.claimed || g.completed {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	g.store.AbortIdempotency(ctx, g.principal, g.tenant, g.operation, g.key)
}
