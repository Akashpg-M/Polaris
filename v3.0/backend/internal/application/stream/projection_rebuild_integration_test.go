package stream

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	pb "github.com/Akashpg-M/polaris/backend/api/proto/v1"
	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/Akashpg-M/polaris/backend/internal/core/auth"
	"github.com/Akashpg-M/polaris/backend/internal/core/events"
	"github.com/redis/go-redis/v9"
)

func TestProjectionRebuildRestoresLatestBootAndSequence(t *testing.T) {
	dsn, redisAddress := os.Getenv("TEST_POSTGRES_URL"), os.Getenv("TEST_REDIS_ADDR")
	if dsn == "" || redisAddress == "" {
		t.Skip("TEST_POSTGRES_URL and TEST_REDIS_ADDR are required")
	}
	store, err := repository.NewRegistryStore(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	client := redis.NewClient(&redis.Options{Addr: redisAddress, DB: 13})
	defer client.Close()
	ctx := context.Background()
	tenant := "rebuild-" + auth.NewID()
	devices := []string{"device-a", "device-b"}
	defer func() {
		_, _ = store.DB.Exec(`DELETE FROM telemetry_history WHERE tenant_id=$1`, tenant)
		for _, device := range devices {
			_ = client.Del(ctx, "polaris:twin:"+tenant+":"+device, "polaris:twin:"+tenant+":"+device+":retired_boots").Err()
			_ = client.ZRem(ctx, "polaris:devices:last-seen", tenant+":"+device).Err()
		}
	}()
	archiver := &KafkaPostgresArchiver{db: store.DB}
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Millisecond)
	eventsToArchive := []*events.TelemetryEnvelope{
		rebuildEnvelope(tenant, "device-a", "boot-old", 2, base, base.Add(20*time.Minute), base.Add(90*time.Minute)),
		rebuildEnvelope(tenant, "device-a", "boot-new", 2, base.Add(time.Hour), base.Add(80*time.Minute), base.Add(81*time.Minute)),
		// Inserted after the new boot, but its older boot identity must remain retired.
		rebuildEnvelope(tenant, "device-a", "boot-old", 3, base, base.Add(30*time.Minute), base.Add(100*time.Minute)),
		rebuildEnvelope(tenant, "device-a", "boot-new", 1, base.Add(time.Hour), base.Add(70*time.Minute), base.Add(71*time.Minute)),
		rebuildEnvelope(tenant, "device-b", "boot-only", 1, base, base.Add(10*time.Minute), base.Add(11*time.Minute)),
	}
	for _, envelope := range eventsToArchive {
		if err = archiver.archive(ctx, envelope); err != nil {
			t.Fatal(err)
		}
	}
	for _, device := range devices {
		_ = client.Del(ctx, "polaris:twin:"+tenant+":"+device, "polaris:twin:"+tenant+":"+device+":retired_boots").Err()
		_ = client.ZRem(ctx, "polaris:devices:last-seen", tenant+":"+device).Err()
	}

	rebuilder := NewProjectionRebuilder(store, NewRedisProjector(client))
	report, err := rebuilder.Rebuild(ctx, tenant, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if report.Scanned != 5 || report.Applied != 5 {
		t.Fatalf("unexpected first rebuild report: %+v", report)
	}
	state, err := client.HGetAll(ctx, "polaris:twin:"+tenant+":device-a").Result()
	if err != nil {
		t.Fatal(err)
	}
	if state["device_boot_id"] != "boot-new" || state["sequence_number"] != "2" {
		t.Fatalf("wrong reconstructed state: %#v", state)
	}
	if state["last_seen_at"] != strconv.FormatInt(eventsToArchive[1].IngestedAt, 10) {
		t.Fatalf("rebuild replaced archived last-seen time: %q", state["last_seen_at"])
	}
	second, err := rebuilder.Rebuild(ctx, tenant, "", 3)
	if err != nil || second.Scanned != 5 || second.Duplicates == 0 || second.Applied != 0 {
		t.Fatalf("unexpected repeat report=%+v err=%v", second, err)
	}
	empty, err := rebuilder.Rebuild(ctx, tenant+"-empty", "", 10)
	if err != nil || empty.Scanned != 0 {
		t.Fatalf("empty rebuild report=%+v err=%v", empty, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = rebuilder.Rebuild(cancelled, tenant, "", 2)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled rebuild error=%v", err)
	}
}

func rebuildEnvelope(tenant, device, boot string, sequence uint64, bootStart, observed, ingested time.Time) *events.TelemetryEnvelope {
	payload := &pb.SpatialObject{Id: device, TenantId: tenant, DeviceBootId: boot, SequenceNumber: sequence,
		BootStartedAt: bootStart.UnixMilli(), ObservedAt: observed.UnixMilli(), SchemaVersion: events.CurrentSchemaVersion,
		Type: pb.NodeType_NODE_TYPE_DRONE, Status: pb.NodeStatus_NODE_STATUS_ACTIVE, Lat: 13, Lon: 80, EnergyPercent: 80}
	return &events.TelemetryEnvelope{EventID: auth.NewID(), EventType: events.TelemetryEventType, SchemaVersion: events.CurrentSchemaVersion,
		TenantID: tenant, DeviceID: device, DeviceBootID: boot, SequenceNumber: sequence, BootStartedAt: bootStart.UnixMilli(),
		ObservedAt: observed.UnixMilli(), IngestedAt: ingested.UnixMilli(), CorrelationID: auth.NewID(), Producer: events.GatewayProducer, Payload: payload}
}
