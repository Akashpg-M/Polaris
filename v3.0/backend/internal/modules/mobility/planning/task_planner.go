package planning

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Akashpg-M/polaris/backend/internal/core/extension"
	taskcore "github.com/Akashpg-M/polaris/backend/internal/core/task"
	"github.com/Akashpg-M/polaris/backend/internal/modules/mobility/model"
	"github.com/Akashpg-M/polaris/backend/internal/modules/mobility/routing"
)

// Planner generates navigation paths and turn-by-turn waypoints for mobility tasks
type Planner struct {
	// SpatialState retrieves the latest in-memory coordinate for an asset (typically Manager.Get)
	SpatialState func(tenant, device string) (model.SpatialState, bool)
	// Routing evaluates shortest/fastest paths across the road network graph
	Routing      routing.RoutingEngine
	// MaxPlanAge caps how long a calculated route is considered fresh before re-planning is required
	MaxPlanAge   time.Duration
}

// Name returns the unique extension identifier for this planner implementation
func (p *Planner) Name() string { return "mobility.task-planner/v1" }

// Supports checks if this planner handles the requested task type and planning strategy
func (p *Planner) Supports(t taskcore.Task) bool {
	// Only navigation and relocation tasks need spatial path generation
	if t.TaskType != "NAVIGATE" && t.TaskType != "RELOCATE" {
		return false
	}
	// Verify task requires server-side planning rather than edge/on-device calculation
	var requirements taskcore.Requirements
	return json.Unmarshal(t.Requirements, &requirements) == nil && 
		requirements.PlanningMode == taskcore.PlanningPolarisRequired
}

// target deserializes destination parameters, supporting both abbreviated and verbose coordinate keys
type target struct {
	Lat       *float64                `json:"lat"`
	Lon       *float64                `json:"lon"`
	Latitude  *float64                `json:"latitude"`
	Longitude *float64                `json:"longitude"`
	Policy    routing.RouteCostPolicy `json:"policy"`
}

// routePayload defines the wire schema delivered to the device inside the command envelope
type routePayload struct {
	RouteID                string                  `json:"route_id"`
	RouteSchemaVersion     uint32                  `json:"route_schema_version"`
	RoadGraphVersion       string                  `json:"road_graph_version"`
	RoutingSnapshotVersion uint64                  `json:"routing_snapshot_version"`
	GeneratedAt            time.Time               `json:"generated_at"`
	ValidUntil             time.Time               `json:"valid_until"`
	Origin                 model.Position          `json:"origin"`
	Destination            model.Position          `json:"destination"`
	Waypoints              []model.Position        `json:"waypoints"`
	DistanceMeters         float64                 `json:"distance_meters"`
	EstimatedDurationMS    int64                   `json:"estimated_duration_ms"`
	Policy                 routing.RouteCostPolicy `json:"policy"`
}

// Plan resolves origin and destination points, calculates the graph route, and packages an ExecutionPlan
func (p *Planner) Plan(ctx context.Context, req extension.PlanningRequest) (extension.ExecutionPlan, error) {
	// Step 1: Ensure underlying routing engine is available
	if p.Routing == nil {
		return extension.ExecutionPlan{}, routing.ErrUnavailable
	}

	// Step 2: Validate assigned device identity
	if req.Task.AssignedDeviceID == nil {
		return extension.ExecutionPlan{}, errors.New("planning requires selected device")
	}

	// Step 3: Fetch current device position from the in-memory spatial index
	state, ok := p.SpatialState(req.Task.TenantID, *req.Task.AssignedDeviceID)
	if !ok {
		return extension.ExecutionPlan{}, errors.New("selected device has no active spatial state")
	}

	// Step 4: Parse target coordinates and routing cost preference
	var t target
	if json.Unmarshal(req.Task.Target, &t) != nil {
		return extension.ExecutionPlan{}, errors.New("invalid mobility target")
	}

	lat, lon := t.Lat, t.Lon
	if lat == nil {
		lat = t.Latitude
	}
	if lon == nil {
		lon = t.Longitude
	}
	if lat == nil || lon == nil {
		return extension.ExecutionPlan{}, errors.New("mobility target coordinates required")
	}

	policy := t.Policy
	if policy == "" {
		policy = routing.RouteFastest // Default routing policy
	}
	destination := model.Position{Latitude: *lat, Longitude: *lon}

	// Step 5: Execute road graph route search (A* / Dijkstra)
	route, err := p.Routing.Route(ctx, routing.RouteRequest{
		TenantID:        req.Task.TenantID,
		MobilityProfile: state.MobilityProfile,
		Origin:          state.ReportedPosition,
		Destination:     destination,
		Policy:          policy,
	})
	if err != nil {
		if errors.Is(err, routing.ErrUnsupportedProfile) {
			return extension.ExecutionPlan{}, extension.ErrPlanningUnsupported
		}
		return extension.ExecutionPlan{}, err
	}

	// Step 6: Determine route expiration boundaries
	now := time.Now().UTC()
	valid := now.Add(p.MaxPlanAge)
	if req.Task.ExpiresAt.Before(valid) {
		valid = req.Task.ExpiresAt
	}

	// Step 7: Serialize route data into wire payload
	payload, err := json.Marshal(routePayload{
		RouteID:                route.RouteID,
		RouteSchemaVersion:     1,
		RoadGraphVersion:       route.GraphVersion,
		RoutingSnapshotVersion: route.SnapshotVersion,
		GeneratedAt:            now,
		ValidUntil:             valid,
		Origin:                 state.ReportedPosition,
		Destination:            destination,
		Waypoints:              route.Waypoints,
		DistanceMeters:         route.DistanceMeters,
		EstimatedDurationMS:    route.EstimatedTime.Milliseconds(),
		Policy:                 route.Policy,
	})
	if err != nil {
		return extension.ExecutionPlan{}, err
	}

	// Step 8: Return structured execution plan ready for outbox command insertion
	return extension.ExecutionPlan{
		PlannerName:   p.Name(),
		SchemaVersion: 1,
		CommandType:   req.Task.TaskType,
		Payload:       payload,
		GeneratedAt:   now,
		ValidUntil:    &valid,
		Metadata: map[string]any{
			"route_id":                 route.RouteID,
			"road_graph_version":       route.GraphVersion,
			"routing_snapshot_version": route.SnapshotVersion,
		},
	}, nil
}