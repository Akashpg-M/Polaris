package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// H3Cell is numeric internally but an opaque hexadecimal string in JSON so a
// browser never rounds a 64-bit cell identifier.
type H3Cell uint64

func (c H3Cell) String() string               { return strconv.FormatUint(uint64(c), 16) }
func (c H3Cell) MarshalJSON() ([]byte, error) { return json.Marshal(c.String()) }
func (c *H3Cell) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(raw, []byte("null")) {
		return fmt.Errorf("h3 cell cannot be null")
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return fmt.Errorf("h3 cell must be a hexadecimal string: %w", err)
	}
	if len(text) < 1 || len(text) > 16 {
		return fmt.Errorf("invalid h3 cell length")
	}
	v, err := strconv.ParseUint(text, 16, 64)
	if err != nil {
		return fmt.Errorf("invalid h3 cell: %w", err)
	}
	*c = H3Cell(v)
	return nil
}

type MobilityProfile string

const (
	MobilityRoadVehicle MobilityProfile = "ROAD_VEHICLE"
	MobilityGroundRobot MobilityProfile = "GROUND_ROBOT"
	MobilityAerialDrone MobilityProfile = "AERIAL_DRONE"
	MobilityStatic      MobilityProfile = "STATIC"
)

type Position struct {
	Latitude  float64  `json:"latitude"`
	Longitude float64  `json:"longitude"`
	AltitudeM *float64 `json:"altitude_meters,omitempty"`
}

type SpatialState struct {
	TenantID         string          `json:"tenant_id"`
	DeviceID         string          `json:"device_id"`
	Position         Position        `json:"position"`
	ReportedPosition Position        `json:"reported_position"`
	HeadingDegrees   *float64        `json:"heading_degrees,omitempty"`
	SpeedMPS         *float64        `json:"speed_mps,omitempty"`
	MobilityProfile  MobilityProfile `json:"mobility_profile"`
	H3Cell           H3Cell          `json:"h3_cell"`
	ObservedAt       time.Time       `json:"observed_at"`
	IndexedAt        time.Time       `json:"indexed_at"`
	BootID           string          `json:"boot_id"`
	BootStartedAt    time.Time       `json:"boot_started_at"`
	SequenceNumber   uint64          `json:"sequence_number"`
	Quality          MobilityQuality `json:"quality"`
}

type MobilityQuality struct {
	Valid      bool     `json:"valid"`
	Confidence float64  `json:"confidence"`
	Anomalies  []string `json:"anomalies,omitempty"`
}

func (s SpatialState) NewerThan(current SpatialState) bool {
	if current.DeviceID == "" {
		return true
	}
	if s.BootID == current.BootID {
		return s.SequenceNumber > current.SequenceNumber
	}
	return s.BootStartedAt.After(current.BootStartedAt)
}
