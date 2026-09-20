package repository

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
)

func TestOperatorKeyIssueRotateRevokeAndTicketInvalidation(t *testing.T) {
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
	tenant := "b006-" + auth.NewID()
	actor := auth.NewID()
	defer func() {
		store.DB.ExecContext(ctx, `DELETE FROM operator_connection_tickets WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM outbox_events WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM audit_events WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM operator_api_keys WHERE tenant_id=$1 OR api_key_id=$2`, tenant, actor)
		store.DB.ExecContext(ctx, `DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}()
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	_, actorPrefix, actorHash, _ := auth.GenerateToken("op")
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO operator_api_keys(api_key_id,name,token_prefix,token_hash,role,status) VALUES($1,'platform',$2,$3,'PLATFORM_ADMIN','ACTIVE')`, actor, actorPrefix, actorHash); err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour).UTC()
	metadata, raw, err := store.IssueOperatorKey(ctx, &tenant, "viewer", auth.Viewer, &expires, actor, "request")
	if err != nil || raw == "" || metadata.TokenPrefix == "" {
		t.Fatalf("issue metadata=%+v err=%v", metadata, err)
	}
	var storedHash []byte
	if err = store.DB.GetContext(ctx, &storedHash, `SELECT token_hash FROM operator_api_keys WHERE api_key_id=$1`, metadata.APIKeyID); err != nil {
		t.Fatal(err)
	}
	if string(storedHash) == raw || !auth.Verify(raw, storedHash) {
		t.Fatal("operator secret was not stored only as a verifiable hash")
	}
	if _, err = store.ResolveOperator(ctx, raw); err != nil {
		t.Fatalf("issued key did not authenticate: %v", err)
	}
	principal := auth.OperatorPrincipal{APIKeyID: metadata.APIKeyID, TenantID: tenant, Role: auth.Viewer}
	ticket, err := store.CreateOperatorTicket(ctx, principal, tenant, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	replacement, replacementRaw, err := store.RotateOperatorKey(ctx, metadata.APIKeyID, actor, "request")
	if err != nil || replacement.APIKeyID == metadata.APIKeyID || replacementRaw == raw {
		t.Fatalf("rotate replacement=%+v err=%v", replacement, err)
	}
	if _, err = store.ResolveOperator(ctx, raw); !errors.Is(err, auth.ErrInvalidCredential) {
		t.Fatalf("old key authenticated: %v", err)
	}
	if _, err = store.ConsumeOperatorTicket(ctx, ticket); !errors.Is(err, auth.ErrInvalidCredential) {
		t.Fatalf("old key ticket survived rotation: %v", err)
	}
	if _, err = store.ResolveOperator(ctx, replacementRaw); err != nil {
		t.Fatalf("replacement key did not authenticate: %v", err)
	}
	if err = store.RevokeOperatorKey(ctx, replacement.APIKeyID, actor, "request"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ResolveOperator(ctx, replacementRaw); !errors.Is(err, auth.ErrInvalidCredential) {
		t.Fatalf("revoked key authenticated: %v", err)
	}
	keys, err := store.ListOperatorKeys(ctx, &tenant)
	if err != nil || len(keys) != 2 {
		t.Fatalf("metadata list=%d err=%v", len(keys), err)
	}
}
