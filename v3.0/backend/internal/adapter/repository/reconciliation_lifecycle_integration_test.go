package repository

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
)

func TestReconciliationTransitionsIncludeAuditAndOutboxExactlyOnce(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_URL is not configured")
	}
	s, err := NewRegistryStore(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	tenant := "reconcile-" + auth.NewID()
	device := "device-" + auth.NewID()
	actor := auth.NewID()
	pendingTask, assignedTask, commandID := auth.NewID(), auth.NewID(), auth.NewID()
	defer func() {
		_, _ = s.DB.Exec(`DELETE FROM outbox_events WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM audit_events WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM command_attempts WHERE command_id=$1`, commandID)
		_, _ = s.DB.Exec(`DELETE FROM commands WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM device_assignments WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM tasks WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM devices WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM operator_api_keys WHERE api_key_id=$1`, actor)
		_, _ = s.DB.Exec(`DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}()
	_, err = s.DB.Exec(`INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant)
	if err == nil {
		_, err = s.DB.Exec(`INSERT INTO operator_api_keys(api_key_id,name,token_prefix,token_hash,role,status) VALUES($1,'reconciler-test',$2,$3,'PLATFORM_ADMIN','ACTIVE')`, actor, "reconcile"+actor[:8], auth.Hash("unused"))
	}
	if err == nil {
		_, err = s.DB.Exec(`INSERT INTO devices(tenant_id,device_id,device_type_id,display_name,lifecycle_status) VALUES($1,$2,'delivery_drone',$2,'ACTIVE')`, tenant, device)
	}
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	_, err = s.DB.Exec(`INSERT INTO tasks(task_id,tenant_id,task_type,priority,requirements,target,status,correlation_id,created_by,expires_at) VALUES($1,$3,'CAPTURE_IMAGE','NORMAL','{}','{}','PENDING',$5,$7,$4),($2,$3,'CAPTURE_IMAGE','NORMAL','{}','{}','ASSIGNED',$6,$7,$4)`, pendingTask, assignedTask, tenant, past, pendingTask, assignedTask, actor)
	if err == nil {
		_, err = s.DB.Exec(`INSERT INTO device_assignments(assignment_id,tenant_id,device_id,task_id,status,lease_expires_at) VALUES($1,$2,$3,$4,'ACTIVE',NOW()+INTERVAL '1 hour')`, auth.NewID(), tenant, device, assignedTask)
	}
	if err == nil {
		_, err = s.DB.Exec(`INSERT INTO commands(command_id,tenant_id,device_id,task_id,command_type,payload,status,sequence_number,correlation_id,causation_id,attempt_count,max_attempts,created_at,available_at,sent_at,expires_at) VALUES($1,$2,$3,$4,'CAPTURE_IMAGE','{}','DELIVERED',1,$5,$6,3,3,NOW(),NOW(),NOW()-INTERVAL '1 minute',NOW()+INTERVAL '1 hour')`, commandID, tenant, device, assignedTask, commandID, assignedTask)
	}
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _ = s.FailExpiredPendingTasks(ctx); _ = s.ReconcileCommands(ctx, time.Second) }()
	}
	wg.Wait()
	var pStatus, cStatus, aStatus string
	_ = s.DB.Get(&pStatus, `SELECT status FROM tasks WHERE task_id=$1`, pendingTask)
	_ = s.DB.Get(&cStatus, `SELECT status FROM commands WHERE command_id=$1`, commandID)
	_ = s.DB.Get(&aStatus, `SELECT status FROM device_assignments WHERE task_id=$1`, assignedTask)
	if pStatus != "EXPIRED" || cStatus != "FAILED" || aStatus != "RELEASED" {
		t.Fatalf("pending=%s command=%s assignment=%s", pStatus, cStatus, aStatus)
	}
	for _, resource := range []string{pendingTask, assignedTask, commandID} {
		var audits, outbox int
		_ = s.DB.Get(&audits, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=$1 AND resource_id=$2`, tenant, resource)
		_ = s.DB.Get(&outbox, `SELECT COUNT(*) FROM outbox_events WHERE tenant_id=$1 AND aggregate_id=$2`, tenant, resource)
		if audits != 1 || outbox != 1 {
			t.Fatalf("resource %s audit=%d outbox=%d", resource, audits, outbox)
		}
	}
}

func TestDueCommandRenotificationIsDuplicateSafe(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_URL is not configured")
	}
	s, err := NewRegistryStore(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	tenant := "renotify-" + auth.NewID()
	device := "device-" + auth.NewID()
	actor := auth.NewID()
	taskID, commandID := auth.NewID(), auth.NewID()
	defer func() {
		_, _ = s.DB.Exec(`DELETE FROM outbox_events WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM commands WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM tasks WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM devices WHERE tenant_id=$1`, tenant)
		_, _ = s.DB.Exec(`DELETE FROM operator_api_keys WHERE api_key_id=$1`, actor)
		_, _ = s.DB.Exec(`DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}()
	_, err = s.DB.Exec(`INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant)
	if err == nil {
		_, err = s.DB.Exec(`INSERT INTO operator_api_keys(api_key_id,name,token_prefix,token_hash,role,status) VALUES($1,'renotify-test',$2,$3,'PLATFORM_ADMIN','ACTIVE')`, actor, "renotify"+actor[:8], auth.Hash("unused"))
	}
	if err == nil {
		_, err = s.DB.Exec(`INSERT INTO devices(tenant_id,device_id,device_type_id,display_name,lifecycle_status) VALUES($1,$2,'delivery_drone',$2,'ACTIVE')`, tenant, device)
	}
	if err == nil {
		_, err = s.DB.Exec(`INSERT INTO tasks(task_id,tenant_id,task_type,priority,requirements,target,status,correlation_id,created_by,expires_at) VALUES($1,$2,'CAPTURE_IMAGE','NORMAL','{}','{}','ASSIGNED',$3,$4,NOW()+INTERVAL '1 hour')`, taskID, tenant, taskID, actor)
	}
	if err == nil {
		_, err = s.DB.Exec(`INSERT INTO commands(command_id,tenant_id,device_id,task_id,command_type,payload,status,sequence_number,correlation_id,causation_id,expires_at) VALUES($1,$2,$3,$4,'CAPTURE_IMAGE','{}','PENDING',1,$5,$6,NOW()+INTERVAL '1 hour')`, commandID, tenant, device, taskID, commandID, taskID)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RenotifyDueCommands(ctx, 100); err != nil {
		t.Fatal(err)
	}
	if err = s.RenotifyDueCommands(ctx, 100); err != nil {
		t.Fatal(err)
	}
	var count int
	_ = s.DB.Get(&count, `SELECT COUNT(*) FROM outbox_events WHERE aggregate_id=$1 AND event_id=$2`, commandID, commandID+":notify:1")
	if count != 1 {
		t.Fatalf("notifications=%d", count)
	}
}
