package orchestration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/Akashpg-M/polaris/backend/internal/core/extension"
	taskcore "github.com/Akashpg-M/polaris/backend/internal/core/task"
	"github.com/redis/go-redis/v9"
)

type orderedCandidateProvider struct{}

func (orderedCandidateProvider) Name() string                             { return "ordered-test" }
func (orderedCandidateProvider) Supports(extension.CandidateRequest) bool { return true }
func (orderedCandidateProvider) Candidates(_ context.Context, request extension.CandidateRequest) ([]extension.Candidate, error) {
	result := make([]extension.Candidate, 0, len(request.EligibleDeviceIDs))
	for _, id := range request.EligibleDeviceIDs {
		result = append(result, extension.Candidate{DeviceID: id})
	}
	return result, nil
}

func TestCandidateEvaluationContinuesPastFirstFifty(t *testing.T) {
	dsn, redisAddress := os.Getenv("TEST_POSTGRES_URL"), os.Getenv("TEST_REDIS_ADDR")
	if dsn == "" || redisAddress == "" {
		t.Skip("TEST_POSTGRES_URL and TEST_REDIS_ADDR are required")
	}
	store, err := repository.NewRegistryStore(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	client := redis.NewClient(&redis.Options{Addr: redisAddress, DB: 12})
	defer client.Close()
	ctx := context.Background()
	tenant, actor := "candidate-"+auth.NewID(), auth.NewID()
	defer func() {
		_ = client.FlushDB(ctx).Err()
		_, _ = store.DB.Exec(`DELETE FROM command_attempts WHERE command_id IN(SELECT command_id FROM commands WHERE tenant_id=$1)`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM commands WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM device_assignments WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM outbox_events WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM audit_events WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM tasks WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM device_capabilities WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM devices WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM operator_api_keys WHERE api_key_id=$1`, actor)
		_, _ = store.DB.Exec(`DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}()
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO operator_api_keys(api_key_id,name,token_prefix,token_hash,role,status) VALUES($1,'candidate-test',$2,$3,'PLATFORM_ADMIN','ACTIVE')`, actor, "cand"+actor[:8], auth.Hash("unused")); err != nil {
		t.Fatal(err)
	}
	tx, err := store.DB.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 51; index++ {
		id := fmt.Sprintf("device-%03d", index)
		if _, err = tx.ExecContext(ctx, `INSERT INTO devices(tenant_id,device_id,device_type_id,display_name,lifecycle_status) VALUES($1,$2,'connected_vehicle',$2,'ACTIVE')`, tenant, id); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO device_capabilities(tenant_id,device_id,capability_id) VALUES($1,$2,'capture_image')`, tenant, id); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	eligibleID := "device-050"
	reported, _ := json.Marshal(map[string]interface{}{"lat": 13.0, "lon": 80.0, "energy_percent": 90})
	if err = client.HSet(ctx, "polaris:twin:"+tenant+":"+eligibleID, "connectivity_status", "ONLINE", "reported_state", string(reported)).Err(); err != nil {
		t.Fatal(err)
	}

	create := func(service *Service) CreateResult {
		result, createErr := service.CreateTask(ctx, tenant, auth.OperatorPrincipal{APIKeyID: actor, Role: auth.PlatformAdmin}, auth.NewID(), CreateTaskInput{
			TaskType: "CAPTURE_IMAGE", Priority: "NORMAL", Requirements: taskcore.Requirements{}, Target: json.RawMessage(`{}`), ExpiresAt: time.Now().Add(time.Hour),
		})
		if createErr != nil || result.Command == nil || result.Task.AssignedDeviceID == nil || *result.Task.AssignedDeviceID != eligibleID {
			t.Fatalf("candidate after page one was not assigned: result=%+v err=%v", result, createErr)
		}
		return result
	}
	first := create(NewService(store, client, 3, NewMetrics()))
	if _, err = store.DB.ExecContext(ctx, `UPDATE device_assignments SET status='RELEASED' WHERE task_id=$1`, first.Task.TaskID); err != nil {
		t.Fatal(err)
	}
	registry := extension.NewRegistry()
	registry.RegisterCandidateProvider(orderedCandidateProvider{})
	registry.RegisterTaskPlanner(extension.DefaultTaskPlanner{})
	create(NewServiceWithRegistry(store, client, 3, NewMetrics(), registry))
}
