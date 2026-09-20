package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/Akashpg-M/polaris/backend/internal/application/orchestration"
	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func TestHTTPIdempotencyReplaysGeneratedIDAndProtectsSecret(t *testing.T) {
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
	tenant, actor := "b007-"+auth.NewID(), auth.NewID()
	raw, prefix, hash, _ := auth.GenerateToken("op")
	defer func() {
		store.DB.ExecContext(ctx, `DELETE FROM idempotency_records WHERE principal_id=$1`, actor)
		store.DB.ExecContext(ctx, `DELETE FROM outbox_events WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM audit_events WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM device_credentials WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM tasks WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM devices WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM projects WHERE tenant_id=$1`, tenant)
		store.DB.ExecContext(ctx, `DELETE FROM operator_api_keys WHERE api_key_id=$1`, actor)
		store.DB.ExecContext(ctx, `DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}()
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO operator_api_keys(api_key_id,tenant_id,name,token_prefix,token_hash,role,status) VALUES($1,$2,'admin',$3,$4,'TENANT_ADMIN','ACTIVE')`, actor, tenant, prefix, hash); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO devices(tenant_id,device_id,device_type_id,display_name,lifecycle_status) VALUES($1,'device','connected_vehicle','device','ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := NewRegistryAPI(store, nil, time.Second, time.Second, time.Second)
	group := r.Group("/api/v1")
	api.Register(group)
	metrics := orchestration.NewMetrics()
	unavailableRedis := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 25 * time.Millisecond, ReadTimeout: 25 * time.Millisecond, WriteTimeout: 25 * time.Millisecond, MaxRetries: 0})
	defer unavailableRedis.Close()
	NewOrchestrationAPI(store, orchestration.NewService(store, unavailableRedis, 3, metrics), metrics).Register(group, api)
	request := func(path, body, key string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+raw)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		r.ServeHTTP(w, req)
		return w
	}
	first := request("/api/v1/projects", `{"name":"stable"}`, "project-key")
	second := request("/api/v1/projects", `{"name":"stable"}`, "project-key")
	if first.Code != 201 || second.Code != 201 {
		t.Fatalf("project statuses=%d/%d bodies=%s / %s", first.Code, second.Code, first.Body, second.Body)
	}
	var a, b struct {
		Data struct {
			ProjectID string `json:"project_id"`
		} `json:"data"`
	}
	if json.Unmarshal(first.Body.Bytes(), &a) != nil || json.Unmarshal(second.Body.Bytes(), &b) != nil || a.Data.ProjectID == "" || a.Data.ProjectID != b.Data.ProjectID {
		t.Fatalf("project replay mismatch: %s / %s", first.Body, second.Body)
	}
	conflict := request("/api/v1/projects", `{"name":"different"}`, "project-key")
	if conflict.Code != http.StatusConflict {
		t.Fatalf("payload conflict=%d %s", conflict.Code, conflict.Body)
	}
	credential := request("/api/v1/devices/device/credentials", `{}`, "secret-key")
	replayedSecret := request("/api/v1/devices/device/credentials", `{}`, "secret-key")
	if credential.Code != 201 || replayedSecret.Code != http.StatusConflict {
		t.Fatalf("secret statuses=%d/%d bodies=%s / %s", credential.Code, replayedSecret.Code, credential.Body, replayedSecret.Body)
	}
	var count int
	if err = store.DB.GetContext(ctx, &count, `SELECT COUNT(*) FROM device_credentials WHERE tenant_id=$1 AND device_id='device'`, tenant); err != nil || count != 1 {
		t.Fatalf("credential count=%d err=%v", count, err)
	}
	taskBody := `{"task_type":"CAPTURE_IMAGE","priority":"NORMAL","target":{}}`
	firstTask := request("/api/v1/tasks", taskBody, "task-key")
	secondTask := request("/api/v1/tasks", taskBody, "task-key")
	if firstTask.Code != 201 || secondTask.Code != 201 {
		t.Fatalf("task statuses=%d/%d bodies=%s / %s", firstTask.Code, secondTask.Code, firstTask.Body, secondTask.Body)
	}
	var firstTaskData, secondTaskData struct {
		Data struct {
			Task struct {
				TaskID string `json:"task_id"`
			} `json:"task"`
			Scheduling struct {
				Status string `json:"status"`
			} `json:"scheduling"`
		} `json:"data"`
	}
	if json.Unmarshal(firstTask.Body.Bytes(), &firstTaskData) != nil || json.Unmarshal(secondTask.Body.Bytes(), &secondTaskData) != nil || firstTaskData.Data.Task.TaskID == "" || firstTaskData.Data.Task.TaskID != secondTaskData.Data.Task.TaskID || firstTaskData.Data.Scheduling.Status != "DEFERRED" {
		t.Fatalf("task replay mismatch: %s / %s", firstTask.Body, secondTask.Body)
	}
	if err = store.DB.GetContext(ctx, &count, `SELECT COUNT(*) FROM tasks WHERE tenant_id=$1`, tenant); err != nil || count != 1 {
		t.Fatalf("task count=%d err=%v", count, err)
	}
}
