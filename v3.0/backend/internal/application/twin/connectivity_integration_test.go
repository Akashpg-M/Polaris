package twin

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
)

type recordingConnectivityWriter struct {
	mu       sync.Mutex
	messages []kafka.Message
}

func (w *recordingConnectivityWriter) WriteMessages(_ context.Context, messages ...kafka.Message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.messages = append(w.messages, messages...)
	return nil
}

func (w *recordingConnectivityWriter) Close() error { return nil }

func testRedis(t *testing.T) *redis.Client {
	t.Helper()
	address := os.Getenv("TEST_REDIS_ADDR")
	if address == "" {
		t.Skip("TEST_REDIS_ADDR is not configured")
	}
	client := redis.NewClient(&redis.Options{Addr: address, DB: 14})
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Skipf("test Redis unavailable: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestConnectivityScanProcessesEveryDueDeviceAndEmitsOnce(t *testing.T) {
	ctx := context.Background()
	client := testRedis(t)
	if err := client.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	const total = 235
	seen := time.Now().Add(-time.Hour).UnixMilli()
	for i := 0; i < total; i++ {
		member := fmt.Sprintf("tenant-a:device-%03d", i)
		if err := client.HSet(ctx, "polaris:twin:"+member, "last_seen_at", seen, "connectivity_status", "ONLINE").Err(); err != nil {
			t.Fatal(err)
		}
		if err := client.ZAdd(ctx, "polaris:devices:last-seen", redis.Z{Member: member, Score: float64(seen)}).Err(); err != nil {
			t.Fatal(err)
		}
	}

	writer := &recordingConnectivityWriter{}
	detector := &Detector{redis: client, writer: writer}
	detector.scan(ctx, "OFFLINE", 30*time.Minute)
	detector.scan(ctx, "OFFLINE", 30*time.Minute)

	for i := 0; i < total; i++ {
		member := fmt.Sprintf("tenant-a:device-%03d", i)
		status, err := client.HGet(ctx, "polaris:twin:"+member, "connectivity_status").Result()
		if err != nil || status != "OFFLINE" {
			t.Fatalf("%s status=%q err=%v", member, status, err)
		}
	}
	if got := len(writer.messages); got != total {
		t.Fatalf("published %d transitions, want %d", got, total)
	}
}

func TestConnectivityScanDoesNotOverrideFreshHeartbeat(t *testing.T) {
	ctx := context.Background()
	client := testRedis(t)
	if err := client.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	member := "tenant-a:device-race"
	oldSeen := time.Now().Add(-time.Hour).UnixMilli()
	newSeen := time.Now().UnixMilli()
	key := "polaris:twin:" + member
	if err := client.HSet(ctx, key, "last_seen_at", newSeen, "connectivity_status", "ONLINE").Err(); err != nil {
		t.Fatal(err)
	}
	writer := &recordingConnectivityWriter{}
	detector := &Detector{redis: client, writer: writer}
	detector.transition(ctx, "OFFLINE", redis.Z{Member: member, Score: float64(oldSeen)})

	status, err := client.HGet(ctx, key, "connectivity_status").Result()
	if err != nil || status != "ONLINE" {
		t.Fatalf("fresh heartbeat changed to %q: %v", status, err)
	}
	if len(writer.messages) != 0 {
		t.Fatalf("published %d stale transitions", len(writer.messages))
	}
}
