package repository

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
)

func TestTicketsRevalidateCurrentAuthority(t *testing.T) {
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
	suffix := auth.NewID()
	tenant, device, credential, keyID := "b004-"+suffix, "device", auth.NewID(), auth.NewID()
	deviceRaw, devicePrefix, deviceHash, _ := auth.GenerateToken("dev")
	operatorRaw, operatorPrefix, operatorHash, _ := auth.GenerateToken("op")
	cleanup := func() {
		store.DB.ExecContext(ctx, `DELETE FROM operator_connection_tickets WHERE api_key_id=$1`, keyID)
		store.DB.ExecContext(ctx, `DELETE FROM connection_tickets WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM device_credentials WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM operator_api_keys WHERE api_key_id=$1`, keyID)
		store.DB.ExecContext(ctx, `DELETE FROM devices WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}
	defer cleanup()
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO devices(tenant_id,device_id,device_type_id,display_name,lifecycle_status) VALUES($1,$2,'connected_vehicle',$2,'ACTIVE')`, tenant, device); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO device_credentials(credential_id,tenant_id,device_id,token_prefix,token_hash,status) VALUES($1,$2,$3,$4,$5,'ACTIVE')`, credential, tenant, device, devicePrefix, deviceHash); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO operator_api_keys(api_key_id,tenant_id,name,token_prefix,token_hash,role,status) VALUES($1,$2,'test',$3,$4,'VIEWER','ACTIVE')`, keyID, tenant, operatorPrefix, operatorHash); err != nil {
		t.Fatal(err)
	}

	validDevice, err := store.CreateTicket(ctx, tenant, device, credential, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConsumeTicket(ctx, validDevice); err != nil {
		t.Fatalf("valid device ticket: %v", err)
	}
	if _, err = store.ConsumeTicket(ctx, validDevice); !errors.Is(err, auth.ErrInvalidCredential) {
		t.Fatalf("reused device ticket: %v", err)
	}
	revokedDevice, err := store.CreateTicket(ctx, tenant, device, credential, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `UPDATE device_credentials SET status='REVOKED',revoked_at=NOW() WHERE credential_id=$1`, credential); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConsumeTicket(ctx, revokedDevice); !errors.Is(err, auth.ErrInvalidCredential) {
		t.Fatalf("revoked device ticket: %v", err)
	}
	if _, err = store.DB.ExecContext(ctx, `UPDATE device_credentials SET status='ACTIVE',revoked_at=NULL WHERE credential_id=$1`, credential); err != nil {
		t.Fatal(err)
	}
	expiredDevice, err := store.CreateTicket(ctx, tenant, device, credential, -time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConsumeTicket(ctx, expiredDevice); !errors.Is(err, auth.ErrInvalidCredential) {
		t.Fatalf("expired device ticket: %v", err)
	}

	principal := auth.OperatorPrincipal{APIKeyID: keyID, TenantID: tenant, Role: auth.Viewer}
	validOperator, err := store.CreateOperatorTicket(ctx, principal, tenant, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConsumeOperatorTicket(ctx, validOperator); err != nil {
		t.Fatalf("valid operator ticket: %v", err)
	}
	if _, err = store.ConsumeOperatorTicket(ctx, validOperator); !errors.Is(err, auth.ErrInvalidCredential) {
		t.Fatalf("reused operator ticket: %v", err)
	}
	suspendedOperator, err := store.CreateOperatorTicket(ctx, principal, tenant, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `UPDATE tenants SET status='SUSPENDED' WHERE tenant_id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConsumeOperatorTicket(ctx, suspendedOperator); !errors.Is(err, auth.ErrInvalidCredential) {
		t.Fatalf("suspended tenant ticket: %v", err)
	}
	if _, err = store.DB.ExecContext(ctx, `UPDATE tenants SET status='ACTIVE' WHERE tenant_id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	revokedOperator, err := store.CreateOperatorTicket(ctx, principal, tenant, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `UPDATE operator_api_keys SET status='REVOKED',revoked_at=NOW() WHERE api_key_id=$1`, keyID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConsumeOperatorTicket(ctx, revokedOperator); !errors.Is(err, auth.ErrInvalidCredential) {
		t.Fatalf("revoked operator ticket: %v", err)
	}
	_ = deviceRaw
	_ = operatorRaw
}
