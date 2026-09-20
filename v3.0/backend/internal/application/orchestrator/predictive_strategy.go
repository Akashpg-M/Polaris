package orchestrator

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	pb "github.com/Akashpg-M/polaris/backend/api/proto/v1"
	"github.com/jmoiron/sqlx"
)

// PredictiveZoneStrategy uses a bounded historical density heuristic to suggest demand zones.
type PredictiveZoneStrategy struct {
	db *sqlx.DB
}

func NewPredictiveZoneStrategy(postgresURL string) (*PredictiveZoneStrategy, error) {
	db, err := sqlx.Connect("postgres", postgresURL)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(5 * time.Minute)
	db.SetConnMaxLifetime(30 * time.Minute)
	return &PredictiveZoneStrategy{db: db}, nil
}

func (s *PredictiveZoneStrategy) Close() error { return s.db.Close() }

func (s *PredictiveZoneStrategy) GetTargetZones(ctx context.Context, tenantID string) ([]Zone, error) {
	// ML Clustering via SQL:
	// We divide the map into a grid by rounding Lat/Lon to 2 decimal places (~1.1km accuracy).
	// We count how many pings happened in each grid over the last hour.
	// The top grids become our "Predicted Hotspots".

	query := `
		SELECT 
			ROUND(lat::numeric, 2) AS cluster_lat,
			ROUND(lon::numeric, 2) AS cluster_lon,
			COUNT(*) as ping_count
		FROM telemetry_history
		WHERE tenant_id = $1
		  AND recorded_at >= NOW() - INTERVAL '1 hour'
		GROUP BY cluster_lat, cluster_lon
		ORDER BY ping_count DESC
		LIMIT 3; -- Pick the top 3 highest-density hotspots
	`

	rows, err := s.db.QueryxContext(ctx, query, tenantID)
	if err != nil {
		slog.Error("predictive density query failed", "tenant_id", tenantID, "error", err)
		return nil, err
	}
	defer rows.Close()

	var zones []Zone
	hubIndex := 1

	for rows.Next() {
		var lat, lon float64
		var count int
		if err := rows.Scan(&lat, &lon, &count); err == nil {
			zones = append(zones, Zone{
				ID:             fmt.Sprintf("Predicted-Hotspot-%d", hubIndex),
				Lat:            lat,
				Lon:            lon,
				RadiusKm:       2.0, // Create a 2km radius catch-zone
				RequiredAssets: 5,   // Require 5 drones to pre-position here
				TargetClass:    pb.NodeType_NODE_TYPE_DRONE,
				TenantID:       tenantID,
			})
			hubIndex++
		}
	}

	if len(zones) > 0 {
		slog.Info("predictive density zones updated", "tenant_id", tenantID, "clusters_found", len(zones))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return zones, nil
}
