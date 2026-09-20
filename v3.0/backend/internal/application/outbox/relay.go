package outbox

import (
	"context"
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/Akashpg-M/polaris/backend/internal/core/command"
	"github.com/segmentio/kafka-go"
)

const (
	LifecycleTopic     = "device.lifecycle.v1"
	TaskTopic          = "task.lifecycle.v1"
	CommandTopic       = "device.command.v1"
	CommandAckTopic    = "device.command.ack.v1"
	CommandResultTopic = "device.command.result.v1"
	CommandDLQTopic    = "device.command.dead-letter.v1"
)

type Relay struct {
	store                    *repository.RegistryStore
	writer                   *kafka.Writer
	batch                    int
	interval                 time.Duration
	done                     chan struct{}
	mu                       sync.RWMutex
	running                  bool
	lastSuccess, lastFailure time.Time
}

type RelayStatus struct {
	Running     bool       `json:"running"`
	LastSuccess *time.Time `json:"last_success,omitempty"`
	LastFailure *time.Time `json:"last_failure,omitempty"`
}

func (r *Relay) Status() RelayStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v := RelayStatus{Running: r.running}
	if !r.lastSuccess.IsZero() {
		t := r.lastSuccess
		v.LastSuccess = &t
	}
	if !r.lastFailure.IsZero() {
		t := r.lastFailure
		v.LastFailure = &t
	}
	return v
}
func (r *Relay) setRunning(v bool) { r.mu.Lock(); r.running = v; r.mu.Unlock() }
func (r *Relay) record(success bool) {
	r.mu.Lock()
	if success {
		r.lastSuccess = time.Now().UTC()
	} else {
		r.lastFailure = time.Now().UTC()
	}
	r.mu.Unlock()
}

func New(store *repository.RegistryStore, broker string, batch int, interval time.Duration) *Relay {
	if batch < 1 {
		batch = 100
	}
	return &Relay{store: store, writer: &kafka.Writer{Addr: kafka.TCP(broker), Balancer: &kafka.Hash{}}, batch: batch, interval: interval, done: make(chan struct{})}
}
func (r *Relay) Start(ctx context.Context) {
	r.setRunning(true)
	defer r.setRunning(false)
	defer close(r.done)
	defer r.writer.Close()
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			r.flush(ctx)
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			r.flush(shutdown)
			cancel()
			return
		}
	}
}
func (r *Relay) flush(ctx context.Context) {
	events, err := r.store.ClaimOutbox(ctx, r.batch)
	if err != nil {
		slog.Error("outbox claim failed", "error", err)
		return
	}
	if len(events) == 0 {
		return
	}
	messages := make([]kafka.Message, 0, len(events))
	ids := make([]string, 0, len(events))
	for _, e := range events {
		topic, key, value := route(e)
		if topic == CommandTopic {
			var envelope command.Envelope
			if json.Unmarshal(value, &envelope) == nil {
				envelope.DeliveryObservation = &command.DeliveryObservation{RelayPublishedAt: time.Now().UTC()}
				if observed, marshalErr := json.Marshal(envelope); marshalErr == nil {
					value = observed
				}
			}
		}
		messages = append(messages, kafka.Message{Topic: topic, Key: []byte(key), Value: value})
		ids = append(ids, e.OutboxID)
	}
	if err = r.writer.WriteMessages(ctx, messages...); err != nil {
		// Kafka may have accepted a subset. Replay the complete batch: every
		// downstream consumer is idempotent and this preserves at-least-once.
		for _, e := range events {
			base := time.Second << min(e.AttemptCount, 6)
			delay := base + time.Duration(rand.Int64N(int64(max(base/4, time.Millisecond))))
			_ = r.store.MarkOutboxFailed(ctx, e.OutboxID, err.Error(), delay)
		}
		r.record(false)
		return
	}
	if err = r.store.MarkOutboxPublishedBatch(ctx, ids); err != nil {
		slog.Error("outbox batch publish marker failed; events will replay", "events", len(ids), "error", err)
	}
	r.record(true)
}

func route(e repository.OutboxEvent) (string, string, []byte) {
	key := e.TenantID + ":" + e.EventID
	value, _ := json.Marshal(map[string]interface{}{"event_id": e.EventID, "event_type": e.EventType, "schema_version": 1, "tenant_id": e.TenantID, "payload": json.RawMessage(e.Payload)})
	if e.EventType == "command.created.v1" || e.EventType == "command.retry.requested.v1" {
		var envelope struct {
			DeviceID string `json:"device_id"`
		}
		if json.Unmarshal(e.Payload, &envelope) == nil && envelope.DeviceID != "" {
			key = e.TenantID + ":" + envelope.DeviceID
		}
		return CommandTopic, key, e.Payload
	}
	if e.EventType == "command.acknowledged.v1" {
		return CommandAckTopic, key, value
	}
	if e.EventType == "command.result.v1" {
		return CommandResultTopic, key, value
	}
	if len(e.EventType) >= 5 && e.EventType[:5] == "task." {
		return TaskTopic, key, value
	}
	return LifecycleTopic, key, value
}
