package orchestrator

import (
	"context"
	"os"
	"testing"

	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
)

func TestPredictiveZonesAreTenantIsolated(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_URL is not configured")
	}
	db, err := sqlx.Connect("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	ids := []string{"b001-a", "b001-b"}
	defer db.ExecContext(ctx, `DELETE FROM telemetry_history WHERE event_id IN($1,$2)`, ids[0], ids[1])
	for i, tenant := range []string{"tenant-a", "tenant-b"} {
		_, err = db.ExecContext(ctx, `INSERT INTO telemetry_history(tenant_id,device_id,device_boot_id,sequence_number,event_id,asset_type,status,lat,lon,recorded_at,observed_at,ingested_at,schema_version,correlation_id) VALUES($1,$2,'boot',1,$3,1,1,$4,$5,NOW(),NOW(),NOW(),1,$3)`, tenant, "device-"+tenant, ids[i], 10+float64(i*20), 20+float64(i*20))
		if err != nil {
			t.Fatal(err)
		}
	}
	strategy, err := NewPredictiveZoneStrategy(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer strategy.Close()
	zones, err := strategy.GetTargetZones(ctx, "tenant-a")
	if err != nil || len(zones) != 1 || zones[0].TenantID != "tenant-a" || zones[0].Lat != 10 {
		t.Fatalf("tenant-a zones=%+v err=%v", zones, err)
	}
}
