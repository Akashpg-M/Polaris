package stream

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	pb "github.com/Akashpg-M/polaris/backend/api/proto/v1"
	"github.com/Akashpg-M/polaris/backend/internal/application/spatial"
	"github.com/Akashpg-M/polaris/backend/internal/core/events"
	"github.com/segmentio/kafka-go"
)

type fakeState struct {
	mu    sync.Mutex
	calls int
}

func (f *fakeState) ApplyEnvelope(*events.TelemetryEnvelope) spatial.Classification {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return spatial.Accepted
}

type fakeProjection struct {
	mu             sync.Mutex
	failures       int
	calls          int
	classification spatial.Classification
}

func (f *fakeProjection) Apply(context.Context, *events.TelemetryEnvelope) (spatial.Classification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls <= f.failures {
		return "", errors.New("redis unavailable")
	}
	return f.classification, nil
}
func (*fakeProjection) Ready(context.Context) error { return nil }

type fakeWriter struct {
	mu       sync.Mutex
	messages []kafka.Message
}

func (f *fakeWriter) WriteMessages(_ context.Context, m ...kafka.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, m...)
	return nil
}
func (*fakeWriter) Close() error { return nil }

type fakeReader struct {
	mu            sync.Mutex
	source        chan kafka.Message
	commits       []kafka.Message
	commitErr     error
	fetchFailures int
	closed        bool
}

func (f *fakeReader) FetchMessage(ctx context.Context) (kafka.Message, error) {
	f.mu.Lock()
	if f.fetchFailures > 0 {
		f.fetchFailures--
		f.mu.Unlock()
		return kafka.Message{}, errors.New("transient broker failure")
	}
	f.mu.Unlock()
	select {
	case m := <-f.source:
		return m, nil
	case <-ctx.Done():
		return kafka.Message{}, ctx.Err()
	}
}
func (f *fakeReader) CommitMessages(_ context.Context, m ...kafka.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commitErr != nil {
		return f.commitErr
	}
	f.commits = append(f.commits, m...)
	return nil
}
func (f *fakeReader) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func streamEnvelope(device string, sequence uint64) *events.TelemetryEnvelope {
	now := time.Now().UTC()
	p := &pb.SpatialObject{Id: device, TenantId: "tenant-1", DeviceBootId: "boot-1", SequenceNumber: sequence,
		BootStartedAt: now.Add(-time.Minute).UnixMilli(), ObservedAt: now.UnixMilli(), SchemaVersion: 1, Type: pb.NodeType_NODE_TYPE_DRONE,
		Status: pb.NodeStatus_NODE_STATUS_ACTIVE, Lat: 13, Lon: 80, EnergyPercent: 50}
	return events.NewTelemetryEnvelope(p, now, "", "", "")
}
func kafkaEnvelope(t *testing.T, partition int, offset int64, device string) kafka.Message {
	t.Helper()
	data, err := streamEnvelope(device, uint64(offset+1)).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return kafka.Message{Topic: KafkaTelemetryTopic, Partition: partition, Offset: offset, Key: []byte("tenant-1:" + device), Value: data}
}

func TestRedisFailureDoesNotAdvanceSpatialState(t *testing.T) {
	state := &fakeState{}
	projection := &fakeProjection{failures: 2, classification: spatial.Accepted}
	writer := &fakeWriter{}
	c := &KafkaConsumer{engine: state, projector: projection, dlq: writer, maxRetries: 3}
	if !c.process(context.Background(), pendingTelemetry{message: kafkaEnvelope(t, 0, 0, "device-retry")}) {
		t.Fatal("event should succeed after retry")
	}
	if state.calls != 1 {
		t.Fatalf("spatial applied %d times before/after Redis recovery; want once", state.calls)
	}
}

func TestTransientProjectionOutageRecoversAndCommitsOriginalOffset(t *testing.T) {
	reader := &fakeReader{source: make(chan kafka.Message, 1)}
	reader.source <- kafkaEnvelope(t, 2, 77, "device-projection-recovery")
	projection := &fakeProjection{failures: 4, classification: spatial.Accepted}
	state := &fakeState{}
	writer := &fakeWriter{}
	c := &KafkaConsumer{reader: reader, dlq: writer, engine: state, projector: projection, batchSize: 1, flushInterval: time.Hour, maxRetries: 2, done: make(chan struct{})}
	c.lastProgress.Store(time.Now().UnixMilli())
	ctx, cancel := context.WithCancel(context.Background())
	go c.Start(ctx, "projection-recovery")
	waitForCommits(t, reader, 1)
	reader.mu.Lock()
	committed := reader.commits[0]
	reader.mu.Unlock()
	if committed.Partition != 2 || committed.Offset != 77 {
		t.Fatalf("committed partition=%d offset=%d", committed.Partition, committed.Offset)
	}
	if state.calls != 1 || len(writer.messages) != 0 {
		t.Fatalf("state calls=%d DLQ messages=%d", state.calls, len(writer.messages))
	}
	cancel()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	if err := c.Wait(waitCtx); err != nil {
		t.Fatal(err)
	}
}

func TestProlongedTransientFailureCancelsWithoutDLQOrCommit(t *testing.T) {
	reader := &fakeReader{}
	writer := &fakeWriter{}
	projection := &fakeProjection{failures: 1_000_000}
	batch := &partitionBatch{firstQueued: time.Now(), items: []pendingTelemetry{
		{message: kafkaEnvelope(t, 0, 10, "device-blocked")},
		{message: kafkaEnvelope(t, 0, 11, "device-behind-blocked")},
	}}
	c := &KafkaConsumer{reader: reader, dlq: writer, engine: &fakeState{}, projector: projection, maxRetries: 1}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- c.flushPartition(ctx, "telemetry.ingress:0", batch) }()
	deadline := time.Now().Add(time.Second)
	for {
		projection.mu.Lock()
		calls := projection.calls
		projection.mu.Unlock()
		if calls >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case successful := <-done:
		if successful {
			t.Fatal("cancelled transient failure reported successful flush")
		}
	case <-time.After(time.Second):
		t.Fatal("processing retry ignored cancellation")
	}
	reader.mu.Lock()
	commitCount := len(reader.commits)
	reader.mu.Unlock()
	if commitCount != 0 || len(writer.messages) != 0 || len(batch.items) != 2 {
		t.Fatalf("commits=%d DLQ=%d pending=%d", commitCount, len(writer.messages), len(batch.items))
	}
}

func TestUnsupportedSchemaReachesDLQ(t *testing.T) {
	e := streamEnvelope("device-poison", 1)
	e.SchemaVersion = 99
	data, err := e.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	writer := &fakeWriter{}
	c := &KafkaConsumer{engine: &fakeState{}, projector: &fakeProjection{}, dlq: writer, maxRetries: 1}
	if !c.process(context.Background(), pendingTelemetry{message: kafka.Message{Topic: KafkaTelemetryTopic, Partition: 2, Offset: 7, Value: data}}) {
		t.Fatal("successful DLQ is terminal")
	}
	if len(writer.messages) != 1 || string(writer.messages[0].Value) != string(data) {
		t.Fatal("original event was not preserved in DLQ")
	}
}

func TestCommitFailureLeavesSuccessfulBatchForReplay(t *testing.T) {
	reader := &fakeReader{commitErr: errors.New("broker unavailable")}
	batch := &partitionBatch{firstQueued: time.Now(), items: []pendingTelemetry{{message: kafkaEnvelope(t, 1, 10, "device-commit")}}}
	c := &KafkaConsumer{reader: reader, engine: &fakeState{}, projector: &fakeProjection{classification: spatial.Accepted}, dlq: &fakeWriter{}, maxRetries: 1}
	if c.flushPartition(context.Background(), "telemetry.ingress:1", batch) {
		t.Fatal("commit failure must not report success")
	}
	if len(batch.items) != 1 {
		t.Fatal("successful effects must remain queued for replay when commit fails")
	}
}

func TestGracefulShutdownFlushesPartitionsIndependently(t *testing.T) {
	reader := &fakeReader{source: make(chan kafka.Message, 2)}
	reader.source <- kafkaEnvelope(t, 0, 20, "device-p0")
	reader.source <- kafkaEnvelope(t, 2, 30, "device-p2")
	c := &KafkaConsumer{reader: reader, dlq: &fakeWriter{}, engine: &fakeState{}, projector: &fakeProjection{classification: spatial.Accepted}, batchSize: 1000, flushInterval: time.Hour, maxRetries: 1, done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	go c.Start(ctx, "test")
	time.Sleep(30 * time.Millisecond)
	cancel()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	if err := c.Wait(waitCtx); err != nil {
		t.Fatal(err)
	}
	reader.mu.Lock()
	defer reader.mu.Unlock()
	if len(reader.commits) != 2 {
		t.Fatalf("committed %d partitions; want 2", len(reader.commits))
	}
	seen := map[int]bool{}
	for _, m := range reader.commits {
		seen[m.Partition] = true
	}
	if !seen[0] || !seen[2] {
		t.Fatalf("partition commits not independent: %#v", seen)
	}
}

func TestTransientFetchFailuresRecoverWithoutSkippingMessage(t *testing.T) {
	reader := &fakeReader{source: make(chan kafka.Message, 1), fetchFailures: 2}
	reader.source <- kafkaEnvelope(t, 1, 42, "device-recovered")
	c := &KafkaConsumer{reader: reader, dlq: &fakeWriter{}, engine: &fakeState{}, projector: &fakeProjection{classification: spatial.Accepted}, batchSize: 1, flushInterval: time.Hour, maxRetries: 1, done: make(chan struct{})}
	c.lastProgress.Store(time.Now().UnixMilli())
	ctx, cancel := context.WithCancel(context.Background())
	go c.Start(ctx, "recovery-test")
	waitForCommits(t, reader, 1)
	state := c.FetchState()
	if !state.Running || !state.Connected || state.ReconnectCount != 2 {
		t.Fatalf("unexpected fetch recovery state: %+v", state)
	}
	reader.mu.Lock()
	committed := reader.commits[0]
	reader.mu.Unlock()
	if committed.Partition != 1 || committed.Offset != 42 {
		t.Fatalf("wrong committed message: partition=%d offset=%d", committed.Partition, committed.Offset)
	}
	cancel()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	if err := c.Wait(waitCtx); err != nil {
		t.Fatal(err)
	}
}

func TestFetchRecoveryRecreatesReaderAndCancellationStopsBackoff(t *testing.T) {
	failed := &fakeReader{source: make(chan kafka.Message), fetchFailures: 1}
	recovered := &fakeReader{source: make(chan kafka.Message, 1)}
	recovered.source <- kafkaEnvelope(t, 2, 9, "device-new-reader")
	c := &KafkaConsumer{reader: failed, readerFactory: func() telemetryReader { return recovered }, dlq: &fakeWriter{}, engine: &fakeState{}, projector: &fakeProjection{classification: spatial.Accepted}, batchSize: 1, flushInterval: time.Hour, maxRetries: 1, done: make(chan struct{})}
	c.lastProgress.Store(time.Now().UnixMilli())
	ctx, cancel := context.WithCancel(context.Background())
	go c.Start(ctx, "reader-recreation-test")
	waitForCommits(t, recovered, 1)
	failed.mu.Lock()
	oldClosed := failed.closed
	failed.mu.Unlock()
	if !oldClosed {
		t.Fatal("failed reader was not closed during recreation")
	}
	cancel()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	if err := c.Wait(waitCtx); err != nil {
		t.Fatal(err)
	}

	backoffReader := &fakeReader{source: make(chan kafka.Message), fetchFailures: 100}
	backoffConsumer := &KafkaConsumer{reader: backoffReader, dlq: &fakeWriter{}, engine: &fakeState{}, projector: &fakeProjection{}, batchSize: 1, flushInterval: time.Hour, maxRetries: 1, done: make(chan struct{})}
	backoffConsumer.lastProgress.Store(time.Now().UnixMilli())
	backoffCtx, stopBackoff := context.WithCancel(context.Background())
	go backoffConsumer.Start(backoffCtx, "backoff-cancel-test")
	deadline := time.Now().Add(time.Second)
	for backoffConsumer.FetchState().ReconnectCount == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	stopBackoff()
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stopCancel()
	if err := backoffConsumer.Wait(stopCtx); err != nil {
		t.Fatalf("cancellation did not interrupt fetch backoff: %v", err)
	}
}

func waitForCommits(t *testing.T, reader *fakeReader, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		reader.mu.Lock()
		got := len(reader.commits)
		reader.mu.Unlock()
		if got >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d commits", want)
}
