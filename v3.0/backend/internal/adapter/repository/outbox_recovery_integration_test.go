package repository

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
)

func TestFailedOutboxIsVisibleAndRetryIsAtomicAndAudited(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" { t.Skip("TEST_POSTGRES_URL is not configured") }
	store, err := NewRegistryStore(dsn); if err != nil { t.Fatal(err) }
	defer store.Close()
	ctx := context.Background(); tenant, id, eventID := "outbox-"+auth.NewID(), auth.NewID(), auth.NewID()
	defer func() {
		_, _ = store.DB.Exec(`DELETE FROM outbox_events WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM audit_events WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}()
	if _, err = store.DB.Exec(`INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant); err != nil { t.Fatal(err) }
	if _, err = store.DB.Exec(`INSERT INTO outbox_events(outbox_id,aggregate_type,aggregate_id,tenant_id,event_id,event_type,schema_version,payload,status,attempt_count,last_error,last_failed_at) VALUES($1,'device','d',$2,$3,'device.updated.v1',1,'{}','FAILED',10,'broker unavailable',NOW())`, id, tenant, eventID); err != nil { t.Fatal(err) }
	status, err := store.OutboxStatus(ctx, tenant); if err != nil || status.FailedCount != 1 || status.LastFailedAt == nil { t.Fatalf("status=%+v err=%v", status, err) }

	results := make(chan error, 2); var wg sync.WaitGroup
	for range 2 { wg.Add(1); go func(){ defer wg.Done(); results <- store.RetryFailedOutbox(ctx, tenant, id, "admin", "request") }() }
	wg.Wait(); close(results)
	successes := 0; for retryErr := range results { if retryErr == nil { successes++ } }
	if successes != 1 { t.Fatalf("concurrent retries succeeded %d times", successes) }
	var rowStatus string; var attempts int
	if err = store.DB.QueryRow(`SELECT status,attempt_count FROM outbox_events WHERE outbox_id=$1`, id).Scan(&rowStatus,&attempts); err != nil || rowStatus != "PENDING" || attempts != 0 { t.Fatalf("row status=%s attempts=%d err=%v", rowStatus, attempts, err) }
	var audits int; _ = store.DB.Get(&audits, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=$1 AND action='OUTBOX_RETRY_REQUESTED' AND resource_id=$2`, tenant,id)
	if audits != 1 { t.Fatalf("audit count=%d", audits) }
}
