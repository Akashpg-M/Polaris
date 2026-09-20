package stream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/application/spatial"
	"github.com/Akashpg-M/polaris/backend/internal/core/events"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
)

const DashboardUpdatesChannel = "spatial:updates"

type pendingTelemetry struct{ message kafka.Message }
type partitionBatch struct {
	items       []pendingTelemetry
	firstQueued time.Time
}

type telemetryReader interface {
	FetchMessage(context.Context) (kafka.Message, error)
	CommitMessages(context.Context, ...kafka.Message) error
	Close() error
}
type telemetryWriter interface {
	WriteMessages(context.Context, ...kafka.Message) error
	Close() error
}
type stateApplier interface {
	ApplyEnvelope(*events.TelemetryEnvelope) spatial.Classification
}
type latestProjector interface {
	Apply(context.Context, *events.TelemetryEnvelope) (spatial.Classification, error)
	Ready(context.Context) error
}

type KafkaConsumer struct {
	readerMu      sync.RWMutex
	reader        telemetryReader
	readerFactory func() telemetryReader
	dlq           telemetryWriter
	brokerURL     string
	engine        stateApplier
	projector     latestProjector
	batchSize     int
	flushInterval time.Duration
	maxRetries    int
	done          chan struct{}
	lastProgress  atomic.Int64
	fetchMu       sync.RWMutex
	fetchState    ConsumerFetchState
}

type ConsumerFetchState struct {
	Running        bool      `json:"running"`
	Connected      bool      `json:"connected"`
	LastSuccess    time.Time `json:"last_success,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	ReconnectCount uint64    `json:"reconnect_count"`
}

func NewKafkaConsumer(brokerURL string, engine stateApplier, redisClient *redis.Client) *KafkaConsumer {
	readerFactory := func() telemetryReader {
		return kafka.NewReader(kafka.ReaderConfig{Brokers: []string{brokerURL}, Topic: KafkaTelemetryTopic, GroupID: "polaris_engine_group", CommitInterval: 0})
	}
	c := &KafkaConsumer{
		reader:        readerFactory(),
		readerFactory: readerFactory,
		dlq:           &kafka.Writer{Addr: kafka.TCP(brokerURL), Topic: DeadLetterTopic, Balancer: &kafka.Hash{}},
		brokerURL:     brokerURL, engine: engine, projector: NewRedisProjector(redisClient),
		batchSize: 1000, flushInterval: 150 * time.Millisecond, maxRetries: 5, done: make(chan struct{}),
	}
	c.lastProgress.Store(time.Now().UnixMilli())
	return c
}

func partitionID(message kafka.Message) string {
	return fmt.Sprintf("%s:%d", message.Topic, message.Partition)
}

func (c *KafkaConsumer) sendToDLQ(ctx context.Context, msg kafka.Message, code, reason string) error {
	return c.dlq.WriteMessages(ctx, kafka.Message{Key: msg.Key, Value: msg.Value, Headers: []kafka.Header{
		{Key: "failure_category", Value: []byte("PERMANENT_EVENT_FAILURE")}, {Key: "error_code", Value: []byte(code)},
		{Key: "error_reason", Value: []byte(reason)}, {Key: "source_topic", Value: []byte(msg.Topic)},
		{Key: "source_partition", Value: []byte(fmt.Sprint(msg.Partition))}, {Key: "source_offset", Value: []byte(fmt.Sprint(msg.Offset))},
		{Key: "failed_at", Value: []byte(time.Now().UTC().Format(time.RFC3339Nano))},
	}})
}

func (c *KafkaConsumer) process(ctx context.Context, item pendingTelemetry) bool {
	envelope, err := events.Unmarshal(item.message.Value)
	if err != nil {
		if dlqErr := c.sendToDLQ(ctx, item.message, telemetryFailureCode(err), err.Error()); dlqErr != nil {
			slog.Error("permanent telemetry failure could not reach DLQ", "partition", item.message.Partition, "offset", item.message.Offset, "error", dlqErr)
			return false
		}
		slog.Warn("permanent telemetry failure sent to DLQ", "partition", item.message.Partition, "offset", item.message.Offset, "error", err)
		return true
	}

	for attempt := 1; ; attempt++ {
		redisClass, projectionErr := c.projector.Apply(ctx, envelope)
		if projectionErr == nil {
			memoryClass := spatial.Classification("NOT_APPLIED")
			// A Redis DUPLICATE may be the replay that rebuilds an empty engine
			// after restart. Stale/retired/conflicting events must never enter it.
			if redisClass == spatial.Accepted || redisClass == spatial.NewBoot || redisClass == spatial.Duplicate {
				memoryClass = c.engine.ApplyEnvelope(envelope)
			}
			// Per-event classification is useful for diagnosis but is too noisy for
			// the steady-state INFO path under fleet load.
			slog.Debug("telemetry state classified", "event_id", envelope.EventID, "spatial", memoryClass, "redis", redisClass)
			return true
		}
		slog.Warn("transient Redis projection failure", "event_id", envelope.EventID, "attempt", attempt, "error", projectionErr)
		if !waitForProcessingRetry(ctx, attempt, c.maxRetries) {
			return false
		}
	}
}

func telemetryFailureCode(err error) string {
	if strings.Contains(err.Error(), "unsupported schema_version") {
		return "UNSUPPORTED_SCHEMA"
	}
	if strings.Contains(err.Error(), "malformed envelope") {
		return "MALFORMED_ENVELOPE"
	}
	return "INVALID_TELEMETRY_ENVELOPE"
}

func waitForProcessingRetry(ctx context.Context, attempt, exponentLimit int) bool {
	if exponentLimit < 1 {
		exponentLimit = 5
	}
	exponent := min(attempt-1, exponentLimit-1)
	base := 50 * time.Millisecond * time.Duration(1<<exponent)
	base = min(base, 5*time.Second)
	jitter := time.Duration(rand.Int63n(max(int64(base/2), 1)))
	timer := time.NewTimer(base + jitter)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// flushPartition commits only the highest contiguous successfully processed offset.
func (c *KafkaConsumer) flushPartition(ctx context.Context, key string, batch *partitionBatch) bool {
	if len(batch.items) == 0 {
		return true
	}
	sort.Slice(batch.items, func(i, j int) bool { return batch.items[i].message.Offset < batch.items[j].message.Offset })
	slog.Info("partition batch flush started", "partition", key, "messages", len(batch.items), "queue_age_ms", time.Since(batch.firstQueued).Milliseconds())
	succeeded := 0
	for _, item := range batch.items {
		if !c.process(ctx, item) {
			break
		}
		succeeded++
	}
	if succeeded == 0 {
		return false
	}
	highest := batch.items[succeeded-1].message
	if err := c.currentReader().CommitMessages(ctx, highest); err != nil {
		slog.Error("Kafka commit failed; successful effects will replay", "partition", key, "offset", highest.Offset, "error", err)
		return false
	}
	c.lastProgress.Store(time.Now().UnixMilli())
	batch.items = batch.items[succeeded:]
	if len(batch.items) == 0 {
		batch.firstQueued = time.Time{}
	} else {
		batch.firstQueued = time.Now()
	}
	slog.Info("partition batch committed", "partition", key, "messages", succeeded, "highest_offset", highest.Offset)
	return true
}

func (c *KafkaConsumer) Start(ctx context.Context, workerID string) {
	defer close(c.done)
	defer func() { _ = c.currentReader().Close() }()
	defer c.dlq.Close()
	slog.Info("Kafka partition-aware spatial consumer started", "worker_id", workerID, "batch_size", c.batchSize, "flush_interval", c.flushInterval)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	batches := make(map[string]*partitionBatch)
	fetched := make(chan kafka.Message)
	fetchErrors := make(chan error, 1)
	go func() {
		defer close(fetched)
		c.setFetchRunning(true)
		defer c.setFetchRunning(false)
		// A running FetchMessage call is healthy even when the topic is idle.
		// Explicit fetch errors set this false for the bounded retry window.
		c.setFetchSuccess()
		backoff := 100 * time.Millisecond
		for {
			message, err := c.currentReader().FetchMessage(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if isPermanentFetchError(err) {
					c.setFetchFailure(err)
					fetchErrors <- err
					return
				}
				c.setFetchFailure(err)
				slog.Warn("transient Kafka fetch failure; retrying", "error", err, "backoff", backoff)
				if !waitForConsumerRetry(ctx, backoff) {
					return
				}
				if c.readerFactory != nil {
					c.replaceReader(c.readerFactory())
				}
				c.setFetchSuccess()
				backoff = nextConsumerBackoff(backoff)
				continue
			}
			c.setFetchSuccess()
			backoff = 100 * time.Millisecond
			select {
			case fetched <- message:
			case <-ctx.Done():
				return
			}
		}
	}()
	flushDue := func(flushCtx context.Context, force bool) {
		now := time.Now()
		for key, batch := range batches {
			if force || len(batch.items) >= c.batchSize || (!batch.firstQueued.IsZero() && now.Sub(batch.firstQueued) >= c.flushInterval) {
				c.flushPartition(flushCtx, key, batch)
				if len(batch.items) == 0 {
					delete(batches, key)
				}
			}
		}
	}
	shutdownFlush := func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		flushDue(shutdownCtx, true)
		cancel()
		pending := 0
		for _, batch := range batches {
			pending += len(batch.items)
		}
		if pending > 0 {
			slog.Error("spatial consumer stopped with uncommitted messages", "pending", pending)
		} else {
			slog.Info("spatial consumer shutdown flush complete")
		}
	}
	for {
		select {
		case message, ok := <-fetched:
			if !ok {
				shutdownFlush()
				return
			}
			key := partitionID(message)
			batch := batches[key]
			if batch == nil {
				batch = &partitionBatch{firstQueued: time.Now()}
				batches[key] = batch
			}
			batch.items = append(batch.items, pendingTelemetry{message: message})
		case err := <-fetchErrors:
			slog.Error("Kafka fetch loop stopped", "error", err)
			shutdownFlush()
			return
		case <-ticker.C:
			c.lastProgress.Store(time.Now().UnixMilli())
			flushDue(ctx, false)
		case <-ctx.Done():
			shutdownFlush()
			return
		}
	}
}

func (c *KafkaConsumer) Ready(ctx context.Context) error {
	conn, err := kafka.DialContext(ctx, "tcp", c.brokerURL)
	if err != nil {
		return err
	}
	defer conn.Close()
	return c.projector.Ready(ctx)
}
func (c *KafkaConsumer) Healthy() bool {
	select {
	case <-c.done:
		return false
	default:
		state := c.FetchState()
		return state.Running && state.Connected && time.Since(time.UnixMilli(c.lastProgress.Load())) < 2*time.Minute
	}
}

func (c *KafkaConsumer) FetchState() ConsumerFetchState {
	c.fetchMu.RLock()
	defer c.fetchMu.RUnlock()
	return c.fetchState
}

func (c *KafkaConsumer) currentReader() telemetryReader {
	c.readerMu.RLock()
	defer c.readerMu.RUnlock()
	return c.reader
}

func (c *KafkaConsumer) replaceReader(next telemetryReader) {
	c.readerMu.Lock()
	previous := c.reader
	c.reader = next
	c.readerMu.Unlock()
	if previous != nil {
		_ = previous.Close()
	}
}

func (c *KafkaConsumer) setFetchRunning(running bool) {
	c.fetchMu.Lock()
	c.fetchState.Running = running
	if !running {
		c.fetchState.Connected = false
	}
	c.fetchMu.Unlock()
}

func (c *KafkaConsumer) setFetchFailure(err error) {
	c.fetchMu.Lock()
	c.fetchState.Connected = false
	c.fetchState.LastError = err.Error()
	c.fetchState.ReconnectCount++
	c.fetchMu.Unlock()
}

func (c *KafkaConsumer) setFetchSuccess() {
	c.fetchMu.Lock()
	c.fetchState.Connected = true
	c.fetchState.LastError = ""
	c.fetchState.LastSuccess = time.Now().UTC()
	c.fetchMu.Unlock()
}

type permanentFetchError interface{ Permanent() bool }

func isPermanentFetchError(err error) bool {
	var permanent permanentFetchError
	return errors.As(err, &permanent) && permanent.Permanent()
}

func waitForConsumerRetry(ctx context.Context, base time.Duration) bool {
	jitter := time.Duration(rand.Int63n(max(int64(base/2), 1)))
	timer := time.NewTimer(base + jitter)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func nextConsumerBackoff(current time.Duration) time.Duration {
	if current >= 5*time.Second {
		return 5 * time.Second
	}
	return min(current*2, 5*time.Second)
}
func (c *KafkaConsumer) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
