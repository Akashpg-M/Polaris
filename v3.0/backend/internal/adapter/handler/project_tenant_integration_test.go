package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/Akashpg-M/polaris/backend/internal/application/orchestration"
	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/Akashpg-M/polaris/backend/internal/core/registry"
	taskcore "github.com/Akashpg-M/polaris/backend/internal/core/task"
	"github.com/gin-gonic/gin"
)

func TestProjectTenantIntegrityAtRepositoryAndHTTPBoundaries(t *testing.T) {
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
	suffix := auth.NewID()
	tenantA, tenantB := "b003-a-"+suffix, "b003-b-"+suffix
	projectA, projectB, actor := auth.NewID(), auth.NewID(), auth.NewID()
	raw, prefix, hash, err := auth.GenerateToken("op")
	if err != nil {
		t.Fatal(err)
	}
	cleanup := func() {
		store.DB.ExecContext(ctx, `DELETE FROM outbox_events WHERE tenant_id IN($1,$2)`, tenantA, tenantB)
		store.DB.ExecContext(ctx, `DELETE FROM audit_events WHERE tenant_id IN($1,$2)`, tenantA, tenantB)
		store.DB.ExecContext(ctx, `DELETE FROM tasks WHERE tenant_id IN($1,$2)`, tenantA, tenantB)
		store.DB.ExecContext(ctx, `DELETE FROM devices WHERE tenant_id IN($1,$2)`, tenantA, tenantB)
		store.DB.ExecContext(ctx, `DELETE FROM projects WHERE tenant_id IN($1,$2)`, tenantA, tenantB)
		store.DB.ExecContext(ctx, `DELETE FROM operator_api_keys WHERE api_key_id=$1`, actor)
		store.DB.ExecContext(ctx, `DELETE FROM tenants WHERE tenant_id IN($1,$2)`, tenantA, tenantB)
	}
	defer cleanup()
	for _, tenant := range []string{tenantA, tenantB} {
		if _, err = store.DB.ExecContext(ctx, `INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO operator_api_keys(api_key_id,tenant_id,name,token_prefix,token_hash,role,status) VALUES($1,$2,'test',$3,$4,'TENANT_ADMIN','ACTIVE')`, actor, tenantA, prefix, hash); err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct{ id, tenant string }{{projectA, tenantA}, {projectB, tenantB}} {
		if _, err = store.DB.ExecContext(ctx, `INSERT INTO projects(project_id,tenant_id,name) VALUES($1,$2,$3)`, p.id, p.tenant, p.id); err != nil {
			t.Fatal(err)
		}
	}
	good := registry.Device{TenantID: tenantA, DeviceID: "repo-good", ProjectID: &projectA, DeviceTypeID: "connected_vehicle", DisplayName: "good", LifecycleStatus: "REGISTERED", Metadata: json.RawMessage(`{}`)}
	if err = store.CreateDevice(ctx, good, actor, "request"); err != nil {
		t.Fatal(err)
	}
	bad := good
	bad.DeviceID = "repo-bad"
	bad.ProjectID = &projectB
	if err = store.CreateDevice(ctx, bad, actor, "request"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("cross-tenant device error=%v", err)
	}
	goodTask := taskcore.Task{TaskID: auth.NewID(), TenantID: tenantA, ProjectID: &projectA, TaskType: "CAPTURE_IMAGE", Priority: "NORMAL", Requirements: json.RawMessage(`{}`), Target: json.RawMessage(`{}`), CorrelationID: auth.NewID(), CreatedBy: actor, ExpiresAt: time.Now().Add(time.Minute)}
	if err = store.CreateTask(ctx, goodTask, actor, "request"); err != nil {
		t.Fatal(err)
	}
	badTask := goodTask
	badTask.TaskID = auth.NewID()
	badTask.ProjectID = &projectB
	if err = store.CreateTask(ctx, badTask, actor, "request"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("cross-tenant task error=%v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	group := r.Group("/api/v1")
	registryAPI := NewRegistryAPI(store, nil, time.Second, time.Second, time.Second)
	registryAPI.Register(group)
	orchestrationService := orchestration.NewService(store, nil, 3, orchestration.NewMetrics())
	NewOrchestrationAPI(store, orchestrationService, orchestration.NewMetrics()).Register(group, registryAPI)
	request := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+raw)
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}
	deviceResponse := request("/api/v1/devices", `{"device_id":"http-bad","project_id":"`+projectB+`","device_type_id":"connected_vehicle","display_name":"bad"}`)
	if deviceResponse.Code != http.StatusNotFound {
		t.Fatalf("device HTTP status=%d body=%s", deviceResponse.Code, deviceResponse.Body)
	}
	taskResponse := request("/api/v1/tasks", `{"project_id":"`+projectB+`","task_type":"CAPTURE_IMAGE","priority":"NORMAL","target":{},"expires_at":"`+time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)+`"}`)
	if taskResponse.Code != http.StatusNotFound {
		t.Fatalf("task HTTP status=%d body=%s", taskResponse.Code, taskResponse.Body)
	}
}
