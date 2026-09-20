package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/Akashpg-M/polaris/backend/internal/core/extension"
	taskcore "github.com/Akashpg-M/polaris/backend/internal/core/task"
)

type failingCandidateProvider struct{ err error }

func (p failingCandidateProvider) Name() string                             { return "failure" }
func (p failingCandidateProvider) Supports(extension.CandidateRequest) bool { return true }
func (p failingCandidateProvider) Candidates(context.Context, extension.CandidateRequest) ([]extension.Candidate, error) {
	return nil, p.err
}

func TestDurableTaskReturnsDeferredWhenCandidateProviderFails(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_URL is not configured")
	}
	store, err := repository.NewRegistryStore(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	tenant, actor := "b008-"+auth.NewID(), auth.NewID()
	defer func() {
		store.DB.ExecContext(ctx, `DELETE FROM outbox_events WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM audit_events WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM tasks WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM device_capabilities WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM devices WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM operator_api_keys WHERE api_key_id=$1`, actor)
		store.DB.ExecContext(ctx, `DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}()
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO operator_api_keys(api_key_id,name,token_prefix,token_hash,role,status) VALUES($1,'test',$2,$3,'PLATFORM_ADMIN','ACTIVE')`, actor, "b008"+actor[:8], auth.Hash("unused")); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO devices(tenant_id,device_id,device_type_id,display_name,lifecycle_status) VALUES($1,'device','connected_vehicle','device','ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO device_capabilities(tenant_id,device_id,capability_id) VALUES($1,'device','capture_image')`, tenant); err != nil {
		t.Fatal(err)
	}
	extensions := extension.NewRegistry()
	extensions.RegisterCandidateProvider(failingCandidateProvider{err: errors.New("provider unavailable")})
	extensions.RegisterTaskPlanner(extension.DefaultTaskPlanner{})
	service := NewServiceWithRegistry(store, nil, 3, NewMetrics(), extensions)
	result, err := service.CreateTask(ctx, tenant, auth.OperatorPrincipal{APIKeyID: actor, Role: auth.PlatformAdmin}, "request", CreateTaskInput{TaskType: "CAPTURE_IMAGE", Priority: "NORMAL", Target: json.RawMessage(`{}`), ExpiresAt: time.Now().Add(time.Minute), Requirements: taskcore.Requirements{}})
	if err != nil || result.Task.TaskID == "" || result.Task.Status != string(taskcore.Pending) || result.Scheduling == nil || result.Scheduling.Status != "DEFERRED" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	var count int
	if err = store.DB.GetContext(ctx, &count, `SELECT COUNT(*) FROM tasks WHERE tenant_id=$1`, tenant); err != nil || count != 1 {
		t.Fatalf("task count=%d err=%v", count, err)
	}
}

func TestPolarisPlanningRejectsInvalidTargetBeforePersistence(t *testing.T) {
	service := &Service{}
	_, err := service.CreateTask(context.Background(), "tenant", auth.OperatorPrincipal{}, "request", CreateTaskInput{TaskType: "NAVIGATE", Priority: "NORMAL", Target: json.RawMessage(`{"lat":91,"lon":0}`), ExpiresAt: time.Now().Add(time.Minute), Requirements: taskcore.Requirements{PlanningMode: taskcore.PlanningPolarisRequired}})
	if !errors.Is(err, ErrInvalidTask) {
		t.Fatalf("invalid target error=%v", err)
	}
}
