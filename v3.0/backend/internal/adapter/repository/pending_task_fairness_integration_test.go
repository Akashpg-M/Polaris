package repository

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	taskcore "github.com/Akashpg-M/polaris/backend/internal/core/task"
)

func TestPendingTaskDeferralPreventsBoundedPageStarvation(t *testing.T) {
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
	tenant, actor := "fair-"+auth.NewID(), auth.NewID()
	defer func() {
		_, _ = store.DB.Exec(`DELETE FROM outbox_events WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM audit_events WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM tasks WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM operator_api_keys WHERE api_key_id=$1`, actor)
		_, _ = store.DB.Exec(`DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}()
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO operator_api_keys(api_key_id,name,token_prefix,token_hash,role,status) VALUES($1,'fairness',$2,$3,'PLATFORM_ADMIN','ACTIVE')`, actor, "fair"+actor[:8], auth.Hash("unused")); err != nil {
		t.Fatal(err)
	}
	criticalIDs := make([]string, 0, 50)
	for index := 0; index < 50; index++ {
		id := auth.NewID()
		criticalIDs = append(criticalIDs, id)
		if err = store.CreateTask(ctx, taskcore.Task{TaskID: id, TenantID: tenant, TaskType: "CAPTURE_IMAGE", Priority: "CRITICAL", Requirements: json.RawMessage(`{}`), Target: json.RawMessage(`{}`), CorrelationID: auth.NewID(), CreatedBy: actor, ExpiresAt: time.Now().Add(time.Hour)}, actor, ""); err != nil {
			t.Fatal(err)
		}
	}
	eligibleLaterID := auth.NewID()
	if err = store.CreateTask(ctx, taskcore.Task{TaskID: eligibleLaterID, TenantID: tenant, TaskType: "CAPTURE_IMAGE", Priority: "NORMAL", Requirements: json.RawMessage(`{}`), Target: json.RawMessage(`{}`), CorrelationID: auth.NewID(), CreatedBy: actor, ExpiresAt: time.Now().Add(time.Hour)}, actor, ""); err != nil {
		t.Fatal(err)
	}

	first, err := store.PendingTasks(ctx, 50)
	if err != nil || len(first) != 50 {
		t.Fatalf("first page len=%d err=%v", len(first), err)
	}
	for _, pending := range first {
		if pending.Priority != "CRITICAL" {
			t.Fatalf("priority ordering lost: %+v", pending)
		}
		if err = store.DeferPendingTask(ctx, tenant, pending.TaskID, "NO_ELIGIBLE_DEVICE"); err != nil {
			t.Fatal(err)
		}
	}
	second, err := store.PendingTasks(ctx, 50)
	if err != nil || len(second) == 0 || second[0].TaskID != eligibleLaterID {
		t.Fatalf("later eligible task remained starved: first=%+v err=%v", second, err)
	}
	deferred, err := store.GetTask(ctx, tenant, criticalIDs[0])
	if err != nil || deferred.SchedulingAttempts != 1 || deferred.SchedulingReason == nil || deferred.NextEvaluationAt.Before(time.Now()) {
		t.Fatalf("deferral diagnostics not persisted: %+v err=%v", deferred, err)
	}
	if _, err = store.DB.ExecContext(ctx, `UPDATE tasks SET next_evaluation_at=NOW()-INTERVAL '1 second' WHERE tenant_id=$1 AND task_id=$2`, tenant, criticalIDs[0]); err != nil {
		t.Fatal(err)
	}
	dueAgain, err := store.PendingTasks(ctx, 1)
	if err != nil || len(dueAgain) != 1 || dueAgain[0].TaskID != criticalIDs[0] {
		t.Fatalf("deferred task was not reconsidered: %+v err=%v", dueAgain, err)
	}
	if _, err = store.DB.ExecContext(ctx, `UPDATE tasks SET expires_at=NOW()-INTERVAL '1 second',next_evaluation_at=NOW()-INTERVAL '1 second' WHERE tenant_id=$1 AND task_id=$2`, tenant, criticalIDs[0]); err != nil {
		t.Fatal(err)
	}
	dueAgain, err = store.PendingTasks(ctx, 1)
	if err != nil || (len(dueAgain) == 1 && dueAgain[0].TaskID == criticalIDs[0]) {
		t.Fatalf("expired task remained schedulable: %+v err=%v", dueAgain, err)
	}
}
