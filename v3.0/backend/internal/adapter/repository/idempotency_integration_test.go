package repository

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestIdempotencyClaimReplayConflictIsolationAndExpiry(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_URL is not configured")
	}
	store, err := NewRegistryStore(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	principal, tenant, operation, key := "b007-principal", "tenant-a", "create", "key"
	defer store.DB.ExecContext(ctx, `DELETE FROM idempotency_records WHERE principal_id=$1`, principal)
	claimed, _, err := store.BeginIdempotency(ctx, principal, tenant, operation, key, "hash-a", time.Hour)
	if err != nil || !claimed {
		t.Fatalf("initial claim=%v err=%v", claimed, err)
	}
	type outcome struct {
		claimed bool
		result  IdempotencyResult
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		c, r, e := store.BeginIdempotency(ctx, principal, tenant, operation, key, "hash-a", time.Hour)
		done <- outcome{c, r, e}
	}()
	time.Sleep(75 * time.Millisecond)
	if err = store.CompleteIdempotency(ctx, principal, tenant, operation, key, 201, map[string]string{"id": "durable"}, false); err != nil {
		t.Fatal(err)
	}
	replay := <-done
	var replayBody map[string]string
	decodeErr := json.Unmarshal(replay.result.ResponseBody, &replayBody)
	if replay.err != nil || replay.claimed || replay.result.ResponseStatus != 201 || decodeErr != nil || replayBody["id"] != "durable" {
		t.Fatalf("concurrent replay=%+v", replay)
	}
	if _, _, err = store.BeginIdempotency(ctx, principal, tenant, operation, key, "hash-b", time.Hour); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("different payload error=%v", err)
	}
	if isolated, _, e := store.BeginIdempotency(ctx, principal, "tenant-b", operation, key, "hash-b", time.Hour); e != nil || !isolated {
		t.Fatalf("cross-tenant claim=%v err=%v", isolated, e)
	}
	if expired, _, e := store.BeginIdempotency(ctx, principal, tenant, operation, "expired", "hash", time.Millisecond); e != nil || !expired {
		t.Fatalf("expired initial claim=%v err=%v", expired, e)
	}
	time.Sleep(10 * time.Millisecond)
	if renewed, _, e := store.BeginIdempotency(ctx, principal, tenant, operation, "expired", "hash", time.Hour); e != nil || !renewed {
		t.Fatalf("expired renewal=%v err=%v", renewed, e)
	}
	if secret, _, e := store.BeginIdempotency(ctx, principal, tenant, operation, "secret", "hash", time.Hour); e != nil || !secret {
		t.Fatal(e)
	}
	if err = store.CompleteIdempotency(ctx, principal, tenant, operation, "secret", 201, map[string]string{"id": "safe"}, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.BeginIdempotency(ctx, principal, tenant, operation, "secret", "hash", time.Hour); !errors.Is(err, ErrSecretReplay) {
		t.Fatalf("secret replay error=%v", err)
	}
}
