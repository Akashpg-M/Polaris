package repository

import (
	"context"
	"os"
	"testing"

	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/Akashpg-M/polaris/backend/internal/core/command"
	taskcore "github.com/Akashpg-M/polaris/backend/internal/core/task"
)

func TestBuiltInCommandCapabilitiesExistAndThermalIsEligible(t *testing.T) {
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
	var catalog []string
	if err = store.DB.SelectContext(ctx, &catalog, `SELECT capability_id FROM capabilities`); err != nil {
		t.Fatal(err)
	}
	available := map[string]bool{}
	for _, capability := range catalog {
		available[capability] = true
	}
	mappings := map[string]string{
		"NAVIGATE": "navigate", "RETURN_HOME": "navigate", "RELOCATE": "receive_relocation_command", "STOP": "receive_relocation_command",
		"CAPTURE_IMAGE": "capture_image", "RUN_MODEL": "run_model", "THERMAL_SCAN": "thermal_scan", "START_SCAN": "thermal_scan",
	}
	for taskType, expected := range mappings {
		if actual := command.RequiredCapability(taskType); actual != expected {
			t.Fatalf("%s capability=%q want %q", taskType, actual, expected)
		}
		if !available[expected] {
			t.Fatalf("built-in capability %q is absent from catalog", expected)
		}
	}

	tenant := "thermal-" + auth.NewID()
	defer func() {
		_, _ = store.DB.Exec(`DELETE FROM device_capabilities WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM devices WHERE tenant_id=$1`, tenant)
		_, _ = store.DB.Exec(`DELETE FROM tenants WHERE tenant_id=$1`, tenant)
	}()
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO tenants(tenant_id,display_name,status) VALUES($1,$1,'ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO devices(tenant_id,device_id,device_type_id,display_name,lifecycle_status) VALUES($1,'thermal-device','static_camera','thermal','ACTIVE')`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, `INSERT INTO device_capabilities(tenant_id,device_id,capability_id) VALUES($1,'thermal-device','thermal_scan')`, tenant); err != nil {
		t.Fatal(err)
	}
	candidates, err := store.EligibleDevices(ctx, tenant, taskcore.Requirements{RequiredCapabilities: []string{command.RequiredCapability("THERMAL_SCAN")}})
	if err != nil || len(candidates) != 1 || candidates[0].DeviceID != "thermal-device" {
		t.Fatalf("thermal candidate=%+v err=%v", candidates, err)
	}
}
