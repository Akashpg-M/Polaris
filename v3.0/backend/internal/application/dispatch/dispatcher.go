package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/Akashpg-M/polaris/backend/internal/application/outbox"
	"github.com/Akashpg-M/polaris/backend/internal/core/command"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
)

type Dispatcher struct {
	reader *kafka.Reader
	dlq    *kafka.Writer
	redis  *redis.Client
	owners *repository.ConnectionOwnershipStore
	health atomic.Int64
	done   chan struct{}
}

func decodeCommandMessage(message kafka.Message) (command.Envelope, string, bool) {
	var envelope command.Envelope
	if json.Unmarshal(message.Value, &envelope) != nil {
		return envelope, "MALFORMED_ENVELOPE", false
	}
	if envelope.SchemaVersion != command.SchemaVersion {
		return envelope, "UNSUPPORTED_SCHEMA", false
	}
	if envelope.FrameType != "COMMAND" || envelope.PartitionKey() != string(message.Key) {
		return envelope, "INVALID_ENVELOPE", false
	}
	return envelope, "", true
}
func quarantineValue(message kafka.Message, envelope command.Envelope, errorCode string) []byte {
	v, _ := json.Marshal(map[string]any{"command_id": envelope.CommandID, "event_identity": envelope.CorrelationID, "source_topic": message.Topic, "source_partition": message.Partition, "source_offset": message.Offset, "error_code": errorCode, "failed_at": time.Now().UTC()})
	return v
}

func New(broker string, redisClient *redis.Client, owners *repository.ConnectionOwnershipStore) *Dispatcher {
	reader := kafka.NewReader(kafka.ReaderConfig{Brokers: []string{broker}, Topic: outbox.CommandTopic, GroupID: "polaris-command-dispatcher", MinBytes: 1, MaxBytes: 10e6, CommitInterval: 0})
	d := &Dispatcher{reader: reader, dlq: &kafka.Writer{Addr: kafka.TCP(broker), Topic: outbox.CommandDLQTopic, Balancer: &kafka.Hash{}}, redis: redisClient, owners: owners, done: make(chan struct{})}
	d.health.Store(time.Now().UnixMilli())
	return d
}

func (d *Dispatcher) Start(ctx context.Context) {
	defer close(d.done)
	defer d.reader.Close()
	defer d.dlq.Close()
	for {
		message, err := d.reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Error("command dispatcher fetch failed", "error", err)
			continue
		}
		envelope, errorCode, valid := decodeCommandMessage(message)
		if !valid {
			slog.Error("invalid durable command envelope", "partition", message.Partition, "offset", message.Offset)
			quarantine := quarantineValue(message, envelope, errorCode)
			for {
				err = d.dlq.WriteMessages(ctx, kafka.Message{Key: message.Key, Value: quarantine})
				if err == nil {
					break
				}
				if ctx.Err() != nil {
					return
				}
				slog.Error("command quarantine publication failed", "partition", message.Partition, "offset", message.Offset, "error", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
			if err = d.reader.CommitMessages(ctx, message); err != nil {
				slog.Error("invalid command offset commit failed", "error", err)
			}
			continue
		}
		ownership, lookupErr := d.owners.Get(ctx, envelope.TenantID, envelope.DeviceID)
		if lookupErr == nil && ownership.LeaseExpiresAt.After(time.Now()) {
			if err = d.redis.Publish(ctx, repository.GatewayCommandChannel(ownership.GatewayID), message.Value).Err(); err != nil {
				slog.Error("command routing notification failed", "command_id", envelope.CommandID, "error", err)
				continue
			}
		} else if lookupErr != nil && !errors.Is(lookupErr, repository.ErrNotFound) {
			slog.Error("command ownership lookup failed", "command_id", envelope.CommandID, "error", lookupErr)
			continue
		}
		if err = d.reader.CommitMessages(ctx, message); err != nil {
			slog.Error("command dispatcher commit failed; notification may replay", "command_id", envelope.CommandID, "error", err)
			continue
		}
		d.health.Store(time.Now().UnixMilli())
	}
}

func (d *Dispatcher) Healthy() bool {
	return d.health.Load() > 0
}

func (d *Dispatcher) Wait(ctx context.Context) error {
	select {
	case <-d.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
