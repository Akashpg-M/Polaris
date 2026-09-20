package stream

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	pb "github.com/Akashpg-M/polaris/backend/api/proto/v1"
	"github.com/Akashpg-M/polaris/backend/internal/adapter/repository"
	"github.com/Akashpg-M/polaris/backend/internal/application/spatial"
	"github.com/Akashpg-M/polaris/backend/internal/core/events"
)

type ProjectionRebuildReport struct {
	Scanned    int64 `json:"scanned"`
	Applied    int64 `json:"applied"`
	Duplicates int64 `json:"duplicates"`
	Rejected   int64 `json:"rejected"`
}

type ProjectionRebuilder struct {
	store     *repository.RegistryStore
	projector *RedisProjector
}

func NewProjectionRebuilder(store *repository.RegistryStore, projector *RedisProjector) *ProjectionRebuilder {
	return &ProjectionRebuilder{store: store, projector: projector}
}

type archivedTelemetry struct {
	EventID        string    `db:"event_id"`
	TenantID       string    `db:"tenant_id"`
	DeviceID       string    `db:"device_id"`
	DeviceBootID   string    `db:"device_boot_id"`
	CorrelationID  string    `db:"correlation_id"`
	SequenceNumber uint64    `db:"sequence_number"`
	AssetType      int32     `db:"asset_type"`
	Status         int32     `db:"status"`
	Battery        int32     `db:"battery"`
	SchemaVersion  int32     `db:"schema_version"`
	Lat            float64   `db:"lat"`
	Lon            float64   `db:"lon"`
	VelocityMPS    float64   `db:"velocity_mps"`
	HeadingDeg     float64   `db:"heading_deg"`
	BootStartedAt  time.Time `db:"boot_started_at"`
	ObservedAt     time.Time `db:"observed_at"`
	IngestedAt     time.Time `db:"ingested_at"`
}

func (r *ProjectionRebuilder) Rebuild(ctx context.Context, tenant, device string, batchSize int) (ProjectionRebuildReport, error) {
	if batchSize < 1 || batchSize > 1000 {
		batchSize = 250
	}
	query := `SELECT event_id,tenant_id,device_id,device_boot_id,sequence_number,asset_type,status,
lat,lon,COALESCE(velocity_mps,0) velocity_mps,COALESCE(heading_deg,0) heading_deg,COALESCE(battery,0) battery,
schema_version,correlation_id,boot_started_at,observed_at,ingested_at
FROM telemetry_history WHERE schema_version=$1`
	args := []interface{}{events.CurrentSchemaVersion}
	if tenant != "" {
		args = append(args, tenant)
		query += fmt.Sprintf(" AND tenant_id=$%d", len(args))
	}
	if device != "" {
		args = append(args, device)
		query += fmt.Sprintf(" AND device_id=$%d", len(args))
	}
	query += ` ORDER BY tenant_id,device_id,boot_started_at,device_boot_id,sequence_number,id`
	rows, err := r.store.DB.QueryxContext(ctx, query, args...)
	if err != nil {
		return ProjectionRebuildReport{}, err
	}
	defer rows.Close()
	report := ProjectionRebuildReport{}
	for rows.Next() {
		if err = ctx.Err(); err != nil {
			return report, err
		}
		var row archivedTelemetry
		if err = rows.StructScan(&row); err != nil {
			return report, err
		}
		report.Scanned++
		envelope := archivedEnvelope(row)
		classification, applyErr := r.projector.ApplyRebuild(ctx, envelope)
		if applyErr != nil {
			return report, applyErr
		}
		switch classification {
		case spatial.Accepted, spatial.NewBoot:
			report.Applied++
		case spatial.Duplicate:
			report.Duplicates++
		default:
			report.Rejected++
		}
		if report.Scanned%int64(batchSize) == 0 {
			slog.Info("Redis projection rebuild progress", "scanned", report.Scanned, "tenant_id", tenant, "device_id", device)
		}
	}
	return report, rows.Err()
}

func archivedEnvelope(row archivedTelemetry) *events.TelemetryEnvelope {
	payload := &pb.SpatialObject{Id: row.DeviceID, TenantId: row.TenantID, DeviceBootId: row.DeviceBootID,
		SequenceNumber: row.SequenceNumber, BootStartedAt: row.BootStartedAt.UnixMilli(), ObservedAt: row.ObservedAt.UnixMilli(),
		SchemaVersion: uint32(row.SchemaVersion), Type: pb.NodeType(row.AssetType), Status: pb.NodeStatus(row.Status), Lat: row.Lat, Lon: row.Lon,
		VelocityMps: row.VelocityMPS, HeadingDeg: row.HeadingDeg, EnergyPercent: row.Battery}
	return &events.TelemetryEnvelope{EventID: row.EventID, EventType: events.TelemetryEventType, SchemaVersion: uint32(row.SchemaVersion),
		TenantID: row.TenantID, DeviceID: row.DeviceID, DeviceBootID: row.DeviceBootID, SequenceNumber: row.SequenceNumber,
		BootStartedAt: row.BootStartedAt.UnixMilli(), ObservedAt: row.ObservedAt.UnixMilli(), IngestedAt: row.IngestedAt.UnixMilli(),
		CorrelationID: row.CorrelationID, Producer: "polaris.projection-rebuild", Payload: payload}
}
