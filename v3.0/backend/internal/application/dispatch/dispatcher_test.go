package dispatch

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Akashpg-M/polaris/backend/internal/core/command"
	"github.com/segmentio/kafka-go"
)

func TestCommandPoisonClassificationAndBoundedQuarantine(t *testing.T) {
	malformed := kafka.Message{Topic: "device.command.v1", Partition: 2, Offset: 42, Key: []byte("t:d"), Value: []byte(`{"secret":"do-not-copy"`)}
	envelope, code, ok := decodeCommandMessage(malformed)
	if ok || code != "MALFORMED_ENVELOPE" {
		t.Fatalf("ok=%v code=%s", ok, code)
	}
	raw := quarantineValue(malformed, envelope, code)
	if strings.Contains(string(raw), "do-not-copy") {
		t.Fatal("quarantine copied source payload")
	}
	var metadata map[string]any
	if json.Unmarshal(raw, &metadata) != nil || metadata["source_offset"].(float64) != 42 || metadata["error_code"] != "MALFORMED_ENVELOPE" {
		t.Fatalf("metadata=%s", raw)
	}
	unsupported := command.Envelope{FrameType: "COMMAND", SchemaVersion: command.SchemaVersion + 1, TenantID: "t", DeviceID: "d"}
	value, _ := json.Marshal(unsupported)
	_, code, ok = decodeCommandMessage(kafka.Message{Key: []byte("t:d"), Value: value})
	if ok || code != "UNSUPPORTED_SCHEMA" {
		t.Fatalf("ok=%v code=%s", ok, code)
	}
	valid := command.Envelope{FrameType: "COMMAND", SchemaVersion: command.SchemaVersion, TenantID: "t", DeviceID: "d"}
	value, _ = json.Marshal(valid)
	decoded, code, ok := decodeCommandMessage(kafka.Message{Key: []byte("t:d"), Value: value})
	if !ok || code != "" || decoded.DeviceID != "d" {
		t.Fatalf("valid rejected code=%s", code)
	}
}
