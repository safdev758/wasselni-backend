// Package alert implements the alert engine: it persists anomaly/safety events,
// deduplicates them, and pushes real-time notifications via WebSocket.
//
// Deduplication rule:
//   - Same ride + same event type within a cooldown window → suppressed.
//
// Broadcast targets:
//   - Rider WS session (for SAFETY_ALERT, ROUTE_CHANGE)
//   - Driver WS session (for ROUTE_CHANGE, TRAFFIC_JAM)
//   - Admin broadcast channel (all HIGH severity events)
package alert

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

// EventType mirrors the DB column values.
type EventType string

const (
	EventRouteAnomaly EventType = "ROUTE_CHANGE"
	EventSafetyAlert  EventType = "SAFETY_ALERT"
	EventHarassment   EventType = "HARASSMENT"
	EventReportButton EventType = "REPORT_BUTTON"
)

// Severity levels.
type Severity string

const (
	SevLow    Severity = "low"
	SevMedium Severity = "medium"
	SevHigh   Severity = "high"
)

// RouteAnomalyPayload holds data for a route anomaly alert.
type RouteAnomalyPayload struct {
	RideID          string   `json:"ride_id"`
	DriverID        string   `json:"driver_id"`
	AnomalyType     string   `json:"anomaly_type"`
	Severity        Severity `json:"severity"`
	Detail          string   `json:"detail"`
	DeviationMeters float64  `json:"deviation_meters,omitempty"`
	ETADriftPct     float64  `json:"eta_drift_pct,omitempty"`
	Lat             float64  `json:"lat"`
	Lng             float64  `json:"lng"`
}

// SafetyPayload holds data for a harassment/audio safety alert.
type SafetyPayload struct {
	RideID          string   `json:"ride_id"`
	ReporterType    string   `json:"reporter_type"`
	ReporterID      string   `json:"reporter_id"`
	IncidentType    string   `json:"incident_type"`
	Severity        Severity `json:"severity"`
	Confidence      float64  `json:"confidence"`
	ReasonCode      string   `json:"reason_code,omitempty"`
	AudioSnippetURL string   `json:"audio_snippet_url,omitempty"`
	PreassignedID   string   `json:"-"` // optional; used when audio evidence is saved before insert
}

// Engine persists and broadcasts safety events.
type Engine struct {
	db  *pgxpool.Pool
	hub *ws.Hub
}

// New creates an Engine.
func New(db *pgxpool.Pool, hub *ws.Hub) *Engine {
	return &Engine{db: db, hub: hub}
}

// Hub exposes the WebSocket hub for location broadcasts from the safety handler.
func (e *Engine) Hub() *ws.Hub {
	return e.hub
}

// EmitRouteAnomaly persists a route anomaly and pushes it via WebSocket.
// It is safe to call frequently — DB-level deduplication suppresses duplicates
// of the same type within 3 minutes for the same ride.
func (e *Engine) EmitRouteAnomaly(ctx context.Context, p RouteAnomalyPayload) error {
	// Deduplication: skip if same ride+type within 3 min.
	var count int
	_ = e.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM route_anomalies
		 WHERE ride_id=$1 AND anomaly_type=$2 AND created_at > NOW()-INTERVAL '3 minutes'`,
		p.RideID, p.AnomalyType,
	).Scan(&count)
	if count > 0 {
		return nil
	}

	// Persist.
	var id string
	err := e.db.QueryRow(ctx,
		`INSERT INTO route_anomalies
		   (ride_id, driver_id, anomaly_type, severity, detail, deviation_meters, eta_drift_pct, lat, lng)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		p.RideID, nullableUUID(p.DriverID), p.AnomalyType, string(p.Severity),
		p.Detail, nullableFloat(p.DeviationMeters), nullableFloat(p.ETADriftPct),
		nullableFloat(p.Lat), nullableFloat(p.Lng),
	).Scan(&id)
	if err != nil {
		return fmt.Errorf("insert route_anomaly: %w", err)
	}

	// Build WS message.
	msg := wsMsg(string(EventRouteAnomaly), map[string]interface{}{
		"id":               id,
		"ride_id":          p.RideID,
		"driver_id":        p.DriverID,
		"anomaly_type":     p.AnomalyType,
		"severity":         p.Severity,
		"detail":           p.Detail,
		"deviation_meters": p.DeviationMeters,
		"eta_drift_pct":    p.ETADriftPct,
		"lat":              p.Lat,
		"lng":              p.Lng,
		"timestamp":        time.Now().UTC(),
	})

	// Push to rider + driver + admin channel.
	riderID, driverID := e.rideParticipants(ctx, p.RideID)
	e.broadcast(riderID, driverID, p.Severity, msg)

	slog.Info("route anomaly emitted", "ride", p.RideID, "type", p.AnomalyType, "severity", p.Severity)
	return nil
}

// BroadcastPayload sends WS for an incident already stored in the DB.
type BroadcastPayload struct {
	ID              string
	RideID          string
	IncidentType    string
	Severity        Severity
	Confidence      float64
	ReasonCode      string
	AudioSnippetURL string
	Detail          string
	EventType       string // realtime event name; defaults to SAFETY_ALERT
}

// BroadcastIncident notifies rider, driver, and admins without inserting a row.
func (e *Engine) BroadcastIncident(ctx context.Context, p BroadcastPayload) {
	ev := p.EventType
	if ev == "" {
		ev = string(EventSafetyAlert)
	}
	detail := p.Detail
	if detail == "" {
		detail = harassmentDetail(p.ReasonCode)
	}
	msg := wsMsg(ev, map[string]interface{}{
		"id":                p.ID,
		"ride_id":           p.RideID,
		"incident_type":     p.IncidentType,
		"severity":          p.Severity,
		"confidence":        p.Confidence,
		"reason_code":       p.ReasonCode,
		"detail":            detail,
		"audio_snippet_url": p.AudioSnippetURL,
		"audio_retained":    p.AudioSnippetURL != "",
		"timestamp":         time.Now().UTC(),
	})
	riderID, driverID := e.rideParticipants(ctx, p.RideID)
	e.broadcast(riderID, driverID, p.Severity, msg)
}

// EmitSafetyAlert persists a safety incident and pushes it via WebSocket.
func (e *Engine) EmitSafetyAlert(ctx context.Context, p SafetyPayload) (string, error) {
	// Deduplication: suppress duplicate ML auto-alerts only (human/confirmed reports always go through).
	var count int
	_ = e.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM safety_incidents
		 WHERE ride_id=$1 AND incident_type=$2 AND status='open'
		   AND source='ml_audio'
		   AND created_at > NOW()-INTERVAL '5 minutes'`,
		p.RideID, p.IncidentType,
	).Scan(&count)
	if count > 0 {
		return "", nil
	}

	var id string
	var err error
	if p.PreassignedID != "" {
		err = e.db.QueryRow(ctx,
			`INSERT INTO safety_incidents
			   (id, ride_id, reporter_type, reporter_id, incident_type, severity, confidence, reason_code, audio_snippet_url, source)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'ml_audio') RETURNING id`,
			p.PreassignedID, p.RideID, p.ReporterType, p.ReporterID,
			p.IncidentType, string(p.Severity), p.Confidence, p.ReasonCode, p.AudioSnippetURL,
		).Scan(&id)
	} else {
		err = e.db.QueryRow(ctx,
			`INSERT INTO safety_incidents
			   (ride_id, reporter_type, reporter_id, incident_type, severity, confidence, reason_code, audio_snippet_url, source)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'ml_audio') RETURNING id`,
			p.RideID, p.ReporterType, p.ReporterID,
			p.IncidentType, string(p.Severity), p.Confidence, p.ReasonCode, p.AudioSnippetURL,
		).Scan(&id)
	}
	if err != nil {
		return "", fmt.Errorf("insert safety_incident: %w", err)
	}

	msg := wsMsg(string(EventSafetyAlert), map[string]interface{}{
		"id":                id,
		"ride_id":           p.RideID,
		"incident_type":     p.IncidentType,
		"severity":          p.Severity,
		"confidence":        p.Confidence,
		"reason_code":       p.ReasonCode,
		"audio_snippet_url": p.AudioSnippetURL,
		"audio_retained":    p.AudioSnippetURL != "",
		"timestamp":         time.Now().UTC(),
	})

	riderID, driverID := e.rideParticipants(ctx, p.RideID)
	e.broadcast(riderID, driverID, p.Severity, msg)

	slog.Info("safety alert emitted", "ride", p.RideID, "type", p.IncidentType, "confidence", p.Confidence)
	return id, nil
}

// EmitHarassment persists a harassment incident and pushes HARASSMENT over WebSocket.
func (e *Engine) EmitHarassment(ctx context.Context, p SafetyPayload) (string, error) {
	p.IncidentType = string(EventHarassment)
	if p.Severity == "" {
		p.Severity = SevHigh
	}
	var count int
	_ = e.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM safety_incidents
		 WHERE ride_id=$1 AND incident_type=$2 AND status='open'
		   AND source='ml_audio'
		   AND created_at > NOW()-INTERVAL '5 minutes'`,
		p.RideID, p.IncidentType,
	).Scan(&count)
	if count > 0 {
		return "", nil
	}

	var id string
	var err error
	if p.PreassignedID != "" {
		err = e.db.QueryRow(ctx,
			`INSERT INTO safety_incidents
			   (id, ride_id, reporter_type, reporter_id, incident_type, severity, confidence, reason_code, audio_snippet_url, source)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'ml_audio') RETURNING id`,
			p.PreassignedID, p.RideID, p.ReporterType, p.ReporterID,
			p.IncidentType, string(p.Severity), p.Confidence, p.ReasonCode, p.AudioSnippetURL,
		).Scan(&id)
	} else {
		err = e.db.QueryRow(ctx,
			`INSERT INTO safety_incidents
			   (ride_id, reporter_type, reporter_id, incident_type, severity, confidence, reason_code, audio_snippet_url, source)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'ml_audio') RETURNING id`,
			p.RideID, p.ReporterType, p.ReporterID,
			p.IncidentType, string(p.Severity), p.Confidence, p.ReasonCode, p.AudioSnippetURL,
		).Scan(&id)
	}
	if err != nil {
		return "", fmt.Errorf("insert harassment incident: %w", err)
	}

	msg := wsMsg(string(EventHarassment), map[string]interface{}{
		"id":                id,
		"ride_id":           p.RideID,
		"incident_type":     p.IncidentType,
		"severity":          p.Severity,
		"confidence":        p.Confidence,
		"reason_code":       p.ReasonCode,
		"detail":            harassmentDetail(p.ReasonCode),
		"audio_snippet_url": p.AudioSnippetURL,
		"audio_retained":    p.AudioSnippetURL != "",
		"timestamp":         time.Now().UTC(),
	})

	riderID, driverID := e.rideParticipants(ctx, p.RideID)
	e.broadcast(riderID, driverID, p.Severity, msg)

	slog.Info("harassment alert emitted", "ride", p.RideID, "reason", p.ReasonCode, "confidence", p.Confidence)
	return id, nil
}

func harassmentDetail(reason string) string {
	switch reason {
	case "sexual_harassment":
		return "Possible sexual harassment detected in cabin audio"
	case "aggressive":
		return "Aggressive speech detected in cabin audio"
	case "distress":
		return "Distress detected in cabin audio"
	default:
		return "Verbal safety concern detected in cabin audio"
	}
}

// broadcast sends a WebSocket message to the rider, driver, and (for HIGH severity)
// to the admin broadcast channel.
func (e *Engine) broadcast(riderID, driverID string, sev Severity, payload []byte) {
	if riderID != "" {
		e.hub.SendToUser("rider", riderID, payload)
	}
	if driverID != "" {
		e.hub.SendToUser("driver", driverID, payload)
	}
	if sev == SevHigh {
		select {
		case e.hub.Broadcast <- payload:
		default:
		}
	}
}

// rideParticipants fetches rider_id and driver_id for a ride (best-effort).
func (e *Engine) rideParticipants(ctx context.Context, rideID string) (string, string) {
	var riderID, driverID string
	_ = e.db.QueryRow(ctx,
		`SELECT COALESCE(rider_id::text,''), COALESCE(driver_id::text,'') FROM rides WHERE id=$1`,
		rideID,
	).Scan(&riderID, &driverID)
	return riderID, driverID
}

// ---- helpers ----

func wsMsg(eventType string, data interface{}) []byte {
	b, _ := json.Marshal(map[string]interface{}{
		"type": eventType,
		"data": data,
	})
	return b
}

func nullableUUID(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func nullableFloat(f float64) interface{} {
	if f == 0 {
		return nil
	}
	return f
}
