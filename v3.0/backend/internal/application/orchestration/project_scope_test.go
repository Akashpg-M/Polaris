package orchestration

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	taskcore "github.com/Akashpg-M/polaris/backend/internal/core/task"
)

func TestCreateTaskRejectsConflictingProjectScopesBeforePersistence(t *testing.T) {
	service := &Service{}
	projectA := "project-a"
	_, err := service.CreateTask(context.Background(), "tenant-a", auth.OperatorPrincipal{}, "request", CreateTaskInput{
		ProjectID: &projectA, TaskType: "CAPTURE_IMAGE", Priority: "NORMAL",
		Requirements: taskcore.Requirements{ProjectID: "project-b"}, Target: json.RawMessage(`{}`), ExpiresAt: time.Now().Add(time.Minute),
	})
	if err != ErrInvalidTask {
		t.Fatalf("expected invalid task, got %v", err)
	}
}
