// Package safety exposes HTTP endpoints for the real-time safety subsystem.
//
// Endpoints (all under /api/v1):
//
//	POST /rides/{id}/track              – ingest GPS point (rider or driver)
//	POST /rides/{id}/safety/audio       – upload PCM audio chunk for classification
//	POST /rides/{id}/safety/report      – rider/driver presses "Report" button
//	GET  /admin/safety/incidents        – list safety incidents (admin only)
//	GET  /admin/safety/anomalies        – list route anomalies (admin only)
//	PUT  /admin/safety/incidents/{iid}/resolve – mark incident resolved
package safety

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	"github.com/safdev758/wasselni-backend/internal/safety/alert"
	"github.com/safdev758/wasselni-backend/internal/realtime"
	"github.com/safdev758/wasselni-backend/internal/safety/anomaly"
	"github.com/safdev758/wasselni-backend/internal/safety/audio"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

const maxAudioBytes = 5 << 20 // 5 MB per chunk

// Handler is the safety subsystem HTTP handler.
type Handler struct {
	db          *pgxpool.Pool
	engine      *alert.Engine
	audioDir    string // filesystem dir for retained detection clips (WAV)
	detMu       sync.Mutex
	dets        map[string]*anomaly.Detector // keyed by ride_id
}

// NewHandler constructs a Handler.
func NewHandler(db *pgxpool.Pool, hub *ws.Hub, audioEvidenceDir string) *Handler {
	if audioEvidenceDir == "" {
		audioEvidenceDir = "./data/safety_audio_evidence"
	}
	h := &Handler{
		db:       db,
		engine:   alert.New(db, hub),
		audioDir: audioEvidenceDir,
		dets:     make(map[string]*anomaly.Detector),
	}
	// Start cleanup goroutine to prevent memory leak
	go h.cleanupDetectors()
	return h
}

// cleanupDetectors periodically removes detectors for completed rides
func (h *Handler) cleanupDetectors() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	
	for range ticker.C {
		h.detMu.Lock()
		// Get list of ride IDs to check
		rideIDs := make([]string, 0, len(h.dets))
		for rideID := range h.dets {
			rideIDs = append(rideIDs, rideID)
		}
		h.detMu.Unlock()
		
		if len(rideIDs) == 0 {
			continue
		}
		
		// Check which rides are completed
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		rows, err := h.db.Query(ctx,
			`SELECT id FROM rides WHERE id = ANY($1) AND status IN ('completed', 'cancelled')`,
			rideIDs,
		)
		cancel()
		
		if err != nil {
			slog.Error("cleanup detectors query failed", "error", err)
			continue
		}
		
		completedRides := make(map[string]bool)
		for rows.Next() {
			var rideID string
			if err := rows.Scan(&rideID); err == nil {
				completedRides[rideID] = true
			}
		}
		rows.Close()
		
		// Remove detectors for completed rides
		h.detMu.Lock()
		for rideID := range completedRides {
			delete(h.dets, rideID)
		}
		h.detMu.Unlock()
		
		if len(completedRides) > 0 {
			slog.Info("cleaned up detectors", "count", len(completedRides))
		}
	}
}

// ---- GPS tracking ----

type gpsRequest struct {
	Lat        float64   `json:"lat"`
	Lng        float64   `json:"lng"`
	SpeedKmh   float64   `json:"speed_kmh"`
	Heading    float64   `json:"heading"`
	RecordedAt time.Time `json:"recorded_at"`
}

// TrackGPS ingests a GPS point, persists it, and runs the anomaly detector.
func (h *Handler) TrackGPS(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	senderID := middleware.GetUserID(r.Context())
	senderType := middleware.GetUserType(r.Context())

	var req gpsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.RecordedAt.IsZero() {
		req.RecordedAt = time.Now().UTC()
	}

	// S-10: validate GPS point bounds.
	if req.Lat < -90 || req.Lat > 90 || req.Lng < -180 || req.Lng > 180 {
		writeErr(w, http.StatusBadRequest, "lat/lng out of range")
		return
	}
	if req.SpeedKmh < 0 || req.SpeedKmh > 300 {
		writeErr(w, http.StatusBadRequest, "speed_kmh out of range")
		return
	}

	// S-9: verify caller is a participant of this ride.
	var participantCount int
	_ = h.db.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM rides WHERE id=$1 AND (rider_id=$2 OR driver_id=$2)`,
		rideID, senderID,
	).Scan(&participantCount)
	if participantCount == 0 {
		writeErr(w, http.StatusForbidden, "not a participant of this ride")
		return
	}

	if _, err := h.db.Exec(r.Context(),
		`INSERT INTO ride_gps_tracks (ride_id, sender_type, sender_id, lat, lng, speed_kmh, heading, recorded_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		rideID, senderType, senderID,
		req.Lat, req.Lng, req.SpeedKmh, req.Heading, req.RecordedAt,
	); err != nil {
		slog.Error("gps insert", "err", err)
		writeErr(w, http.StatusInternalServerError, "failed to store gps point")
		return
	}

	var riderID string
	_ = h.db.QueryRow(r.Context(),
		`SELECT rider_id::text FROM rides WHERE id=$1`,
		rideID,
	).Scan(&riderID)

	// Run anomaly detector for driver GPS stream.
	if senderType == "driver" {
		h.ensureRideStarted(r.Context(), rideID)

		det := h.getOrCreateDetector(r.Context(), rideID) //nolint
		if det != nil {
			gp := anomaly.GPSPoint{
				Lat:        req.Lat,
				Lng:        req.Lng,
				SpeedKmh:   req.SpeedKmh,
				RecordedAt: req.RecordedAt,
			}
			anomalies := det.Feed(gp)
			for _, a := range anomalies {
				_ = h.engine.EmitRouteAnomaly(r.Context(), alert.RouteAnomalyPayload{
					RideID:          rideID,
					DriverID:        senderID,
					AnomalyType:     string(a.Type),
					Severity:        alert.Severity(a.Severity),
					Detail:          a.Detail,
					DeviationMeters: a.DeviationMeters,
					ETADriftPct:     a.ETADriftPct,
					Lat:             a.Lat,
					Lng:             a.Lng,
				})
			}
		}

		// Live location for rider map (both apps use location_update).
		if riderID != "" {
			locMsg, _ := json.Marshal(map[string]interface{}{
				"type": realtime.EventLocationUpdate,
				"payload": map[string]interface{}{
					"ride_id":      rideID,
					"lat":          req.Lat,
					"lng":          req.Lng,
					"speed_kmh":    req.SpeedKmh,
					"heading":      req.Heading,
					"recorded_at":  req.RecordedAt,
				},
			})
			h.engine.Hub().SendToUser("rider", riderID, locMsg)
		}
	}

	writeJSON(w, http.StatusAccepted, map[string]string{"status": "ok"})
}

// ---- Audio safety ----

// AnalyseAudio accepts a raw PCM audio chunk, runs the classifier, and
// emits a SAFETY_ALERT if the confidence exceeds the threshold.
// Content-Type: application/octet-stream (raw PCM16 LE 16kHz mono).
func (h *Handler) AnalyseAudio(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	senderID := middleware.GetUserID(r.Context())
	senderType := middleware.GetUserType(r.Context())

	// S-8: verify caller is a participant of this ride.
	var audioParticipant int
	_ = h.db.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM rides WHERE id=$1 AND (rider_id=$2 OR driver_id=$2)`,
		rideID, senderID,
	).Scan(&audioParticipant)
	if audioParticipant == 0 {
		writeErr(w, http.StatusForbidden, "not a participant of this ride")
		return
	}

	// One mic per ride: rider device records the cabin (both voices). Driver uploads are
	// ignored to avoid duplicate analysis of the same conversation.
	if senderType == "driver" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"label":      "skipped",
			"confidence": 0,
			"message":    "cabin audio is monitored from the rider app only",
		})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxAudioBytes)
	pcm, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed to read audio")
		return
	}
	if len(pcm) < 32_000 { // < 1 second at 16kHz 16-bit
		writeErr(w, http.StatusBadRequest, "audio chunk too short (min 1 second)")
		return
	}

	result, err := audio.Classify(pcm)
	if err != nil {
		slog.Error("audio classify", "err", err)
		writeErr(w, http.StatusInternalServerError, "classification failed")
		return
	}

	var pendingID string
	var audioURL string
	audioRetained := false
	requiresConfirmation := false

	// Retain clip and wait for rider confirmation — no incident/WS until they report.
	if audio.ShouldRetainAudio(result.Label) && senderType == "rider" {
		_ = h.db.QueryRow(r.Context(), `SELECT gen_random_uuid()::text`).Scan(&pendingID)

		url, err := audio.SaveEvidence(h.audioDir, pendingID, pcm)
		if err != nil {
			slog.Error("save audio evidence", "err", err, "pending", pendingID)
			pendingID = ""
		} else {
			audioURL = url
			audioRetained = true
		}

		if pendingID != "" && audioRetained {
			if err := h.insertAudioPending(r.Context(), rideID, senderID, result.Label, result.Confidence, audioURL, pendingID); err != nil {
				slog.Error("insert audio pending", "err", err)
				_ = audio.DeleteEvidence(h.audioDir, pendingID)
				pendingID = ""
				audioRetained = false
			} else {
				requiresConfirmation = true
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"label":                  result.Label,
		"confidence":             result.Confidence,
		"features":               result.Features,
		"pending_evidence_id":    pendingID,
		"requires_confirmation":  requiresConfirmation,
		"audio_retained":         audioRetained,
		"audio_url":              audioURL,
		"reporter":               senderType,
	})
}

type confirmAudioRequest struct {
	PendingEvidenceID string          `json:"pending_evidence_id"`
	Notes             string          `json:"notes"`
	GPSTrace          []GPSTracePoint `json:"gps_trace"`
}

// ConfirmAudioReport turns rider-validated ML evidence into a safety report (with audio).
func (h *Handler) ConfirmAudioReport(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	riderID := middleware.GetUserID(r.Context())
	if middleware.GetUserType(r.Context()) != "rider" {
		writeErr(w, http.StatusForbidden, "only the rider can confirm cabin audio alerts")
		return
	}

	var req confirmAudioRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.PendingEvidenceID == "" {
		writeErr(w, http.StatusBadRequest, "pending_evidence_id required")
		return
	}
	if len(req.GPSTrace) > 200 {
		writeErr(w, http.StatusBadRequest, "gps_trace exceeds 200 points")
		return
	}

	pending, err := h.loadAudioPending(r.Context(), req.PendingEvidenceID, rideID, riderID)
	if err != nil {
		if errors.Is(err, errPendingNotFound) {
			writeErr(w, http.StatusNotFound, "pending evidence not found or expired")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed to load pending evidence")
		return
	}

	incidentID, err := h.promotePendingToIncident(r.Context(), pending, "rider", riderID, req.Notes, req.GPSTrace)
	if err != nil {
		slog.Error("confirm audio report", "err", err)
		writeErr(w, http.StatusInternalServerError, "failed to create report")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"id":           incidentID,
		"status":       "received",
		"reason_code":  pending.ReasonCode,
		"audio_linked": pending.AudioSnippetURL != "",
	})
}

type dismissAudioRequest struct {
	PendingEvidenceID string `json:"pending_evidence_id"`
}

// DismissAudioPending discards retained audio when the rider is comfortable (false positive).
func (h *Handler) DismissAudioPending(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	riderID := middleware.GetUserID(r.Context())
	if middleware.GetUserType(r.Context()) != "rider" {
		writeErr(w, http.StatusForbidden, "only the rider can dismiss cabin audio alerts")
		return
	}

	var req dismissAudioRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.PendingEvidenceID == "" {
		writeErr(w, http.StatusBadRequest, "pending_evidence_id required")
		return
	}

	pending, err := h.loadAudioPending(r.Context(), req.PendingEvidenceID, rideID, riderID)
	if err != nil {
		if errors.Is(err, errPendingNotFound) {
			writeJSON(w, http.StatusOK, map[string]string{"status": "already_dismissed"})
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed to load pending evidence")
		return
	}

	_ = audio.DeleteEvidence(h.audioDir, pending.ID)
	h.deleteAudioPending(r.Context(), pending.ID)
	writeJSON(w, http.StatusOK, map[string]string{"status": "dismissed"})
}

// GetIncidentAudio serves a retained WAV clip for admin review (harassment/aggression only).
func (h *Handler) GetIncidentAudio(w http.ResponseWriter, r *http.Request) {
	incidentID := chi.URLParam(r, "iid")

	var reasonCode, snippetURL string
	err := h.db.QueryRow(r.Context(),
		`SELECT reason_code, audio_snippet_url FROM safety_incidents WHERE id=$1`,
		incidentID,
	).Scan(&reasonCode, &snippetURL)
	if err != nil || snippetURL == "" {
		writeErr(w, http.StatusNotFound, "no audio evidence for this incident")
		return
	}

	wav, err := audio.ReadEvidence(h.audioDir, incidentID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "audio file not found")
		return
	}

	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Disposition", `attachment; filename="`+incidentID+`.wav"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(wav)
}

// ---- Report button ----

// GPSTracePoint is the strongly-typed shape the mobile clients send inside gps_trace.
type GPSTracePoint struct {
	Lat        float64 `json:"lat"`
	Lng        float64 `json:"lng"`
	RecordedAt string  `json:"recorded_at"` // RFC3339 string
}

type reportButtonRequest struct {
	ReasonCode        string          `json:"reason_code"` // e.g. "verbal_abuse", "unsafe_driving"
	Notes             string          `json:"notes"`
	GPSTrace          []GPSTracePoint `json:"gps_trace"` // last 30s of GPS points (max 200)
	AudioURL          string          `json:"audio_url"` // pre-uploaded snippet URL (optional)
	PendingEvidenceID string          `json:"pending_evidence_id"` // ML clip awaiting rider confirmation
}

// ReportButton handles the in-app "Report" button press.
func (h *Handler) ReportButton(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	reporterID := middleware.GetUserID(r.Context())
	reporterType := middleware.GetUserType(r.Context())

	var req reportButtonRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.ReasonCode == "" {
		writeErr(w, http.StatusBadRequest, "reason_code required")
		return
	}

	// Validate ride exists and caller is a participant.
	var count int
	_ = h.db.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM rides WHERE id=$1 AND (rider_id=$2 OR driver_id=$2)`,
		rideID, reporterID,
	).Scan(&count)
	if count == 0 {
		writeErr(w, http.StatusForbidden, "not a participant of this ride")
		return
	}

	// C-4 + S-10: validate and cap GPS trace.
	if len(req.GPSTrace) > 200 {
		writeErr(w, http.StatusBadRequest, "gps_trace exceeds 200 points")
		return
	}
	for i, p := range req.GPSTrace {
		if p.Lat < -90 || p.Lat > 90 || p.Lng < -180 || p.Lng > 180 {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("gps_trace[%d]: lat/lng out of range", i))
			return
		}
	}
	gpsTraceBytes, _ := json.Marshal(req.GPSTrace)
	if req.GPSTrace == nil {
		gpsTraceBytes = []byte("[]")
	}

	// Rider confirming ML harassment/aggression — attach retained audio, no duplicate incident.
	if req.PendingEvidenceID != "" {
		if reporterType != "rider" {
			writeErr(w, http.StatusForbidden, "only the rider can attach ML audio evidence")
			return
		}
		pending, err := h.loadAudioPending(r.Context(), req.PendingEvidenceID, rideID, reporterID)
		if err != nil {
			if errors.Is(err, errPendingNotFound) {
				writeErr(w, http.StatusNotFound, "pending evidence not found or expired")
				return
			}
			writeErr(w, http.StatusInternalServerError, "failed to load pending evidence")
			return
		}
		if req.ReasonCode == "" {
			req.ReasonCode = pending.ReasonCode
		}
		id, err := h.promotePendingToIncident(r.Context(), pending, reporterType, reporterID, req.Notes, req.GPSTrace)
		if err != nil {
			slog.Error("report with pending audio", "err", err)
			writeErr(w, http.StatusInternalServerError, "failed to create report")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"id": id, "status": "received"})
		return
	}

	var id string
	err := h.db.QueryRow(r.Context(),
		`INSERT INTO safety_incidents
		   (ride_id, reporter_type, reporter_id, incident_type, severity, confidence,
		    audio_snippet_url, gps_trace, reason_code, notes, source)
		 VALUES ($1,$2,$3,'REPORT_BUTTON','high',1.0,$4,$5,$6,$7,'human') RETURNING id`,
		rideID, reporterType, reporterID,
		req.AudioURL, gpsTraceBytes, req.ReasonCode, req.Notes,
	).Scan(&id)
	if err != nil {
		slog.Error("report button insert", "err", err)
		writeErr(w, http.StatusInternalServerError, "failed to create report")
		return
	}

	h.engine.BroadcastIncident(r.Context(), alert.BroadcastPayload{
		ID:           id,
		RideID:       rideID,
		IncidentType: "REPORT_BUTTON",
		Severity:     alert.SevHigh,
		Confidence:   1.0,
		ReasonCode:   req.ReasonCode,
		Detail:       "In-ride safety report submitted",
		EventType:    string(alert.EventSafetyAlert),
	})

	writeJSON(w, http.StatusCreated, map[string]string{"id": id, "status": "received"})
}

// ---- Admin endpoints ----

// ListIncidents returns paginated safety incidents for the admin dashboard.
func (h *Handler) ListIncidents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	limit, offset := paginate(q)

	query := `
		SELECT si.id, si.ride_id, si.reporter_type, si.reporter_id,
		       si.incident_type, si.severity, si.confidence,
		       si.reason_code, si.notes, si.status, si.audio_snippet_url, si.source,
		       COALESCE(r.driver_id::text, '') AS driver_id, si.created_at
		FROM safety_incidents si
		LEFT JOIN rides r ON r.id = si.ride_id
		WHERE ($1='' OR si.status=$1)
		ORDER BY si.created_at DESC
		LIMIT $2 OFFSET $3`

	rows, err := h.db.Query(r.Context(), query, status, limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "query failed")
		return
	}
	defer rows.Close()

	type row struct {
		ID              string    `json:"id"`
		RideID          string    `json:"ride_id"`
		ReporterType    string    `json:"reporter_type"`
		ReporterID      string    `json:"reporter_id"`
		IncidentType    string    `json:"incident_type"`
		Severity        string    `json:"severity"`
		Confidence      float64   `json:"confidence"`
		ReasonCode      string    `json:"reason_code"`
		Notes           string    `json:"notes"`
		Status          string    `json:"status"`
		AudioSnippetURL string    `json:"audio_snippet_url"`
		Source          string    `json:"source"`
		DriverID        string    `json:"driver_id"`
		CreatedAt       time.Time `json:"created_at"`
	}

	var items []row
	for rows.Next() {
		var item row
		if err := rows.Scan(
			&item.ID, &item.RideID, &item.ReporterType, &item.ReporterID,
			&item.IncidentType, &item.Severity, &item.Confidence,
			&item.ReasonCode, &item.Notes, &item.Status,
			&item.AudioSnippetURL, &item.Source, &item.DriverID, &item.CreatedAt,
		); err != nil {
			continue
		}
		items = append(items, item)
	}
	if items == nil {
		items = []row{}
	}
	var total int
	_ = h.db.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM safety_incidents WHERE ($1='' OR status=$1)`, status,
	).Scan(&total)
	writeJSON(w, http.StatusOK, map[string]interface{}{"incidents": items, "total": total})
}

// GetIncident returns one safety incident with GPS trace and party names for admin review.
func (h *Handler) GetIncident(w http.ResponseWriter, r *http.Request) {
	iid := chi.URLParam(r, "iid")

	var (
		id, rideID, reporterType, reporterID, incidentType, severity, reasonCode, notes, status, audioURL, source string
		driverID, riderName, driverName, plate                                                      string
		confidence                                                                                  float64
		gpsTraceJSON                                                                                []byte
		createdAt                                                                                   time.Time
	)
	err := h.db.QueryRow(r.Context(),
		`SELECT si.id, si.ride_id, si.reporter_type, si.reporter_id, si.incident_type, si.severity,
		        si.confidence, si.reason_code, si.notes, si.status, si.audio_snippet_url, si.source,
		        si.gps_trace, si.created_at,
		        COALESCE(r.driver_id::text, ''), COALESCE(u.name, ''), COALESCE(d.name, ''), COALESCE(v.plate, '')
		 FROM safety_incidents si
		 LEFT JOIN rides r ON r.id = si.ride_id
		 LEFT JOIN users u ON u.id = r.rider_id
		 LEFT JOIN drivers d ON d.id = r.driver_id
		 LEFT JOIN vehicles v ON d.vehicle_id = v.id
		 WHERE si.id=$1`, iid,
	).Scan(
		&id, &rideID, &reporterType, &reporterID, &incidentType, &severity,
		&confidence, &reasonCode, &notes, &status, &audioURL, &source,
		&gpsTraceJSON, &createdAt, &driverID, &riderName, &driverName, &plate,
	)
	if err != nil {
		writeErr(w, http.StatusNotFound, "incident not found")
		return
	}

	var gpsTrace []GPSTracePoint
	if len(gpsTraceJSON) > 0 {
		_ = json.Unmarshal(gpsTraceJSON, &gpsTrace)
	}
	if gpsTrace == nil {
		gpsTrace = []GPSTracePoint{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"id": id, "ride_id": rideID, "reporter_type": reporterType, "reporter_id": reporterID,
		"incident_type": incidentType, "severity": severity, "confidence": confidence,
		"reason_code": reasonCode, "notes": notes, "status": status,
		"audio_snippet_url": audioURL, "source": source, "gps_trace": gpsTrace,
		"driver_id": driverID, "rider_name": riderName, "driver_name": driverName, "driver_plate": plate,
		"created_at": createdAt,
	})
}

// ListAnomalies returns route anomaly events for the admin dashboard.
func (h *Handler) ListAnomalies(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset := paginate(q)

	rows, err := h.db.Query(r.Context(),
		`SELECT id, ride_id, COALESCE(driver_id::text,''), anomaly_type, severity,
		        detail, COALESCE(deviation_meters,0), COALESCE(eta_drift_pct,0),
		        COALESCE(lat,0), COALESCE(lng,0), resolved, created_at
		 FROM route_anomalies
		 ORDER BY created_at DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "query failed")
		return
	}
	defer rows.Close()

	type row struct {
		ID              string    `json:"id"`
		RideID          string    `json:"ride_id"`
		DriverID        string    `json:"driver_id"`
		AnomalyType     string    `json:"anomaly_type"`
		Severity        string    `json:"severity"`
		Detail          string    `json:"detail"`
		DeviationMeters float64   `json:"deviation_meters"`
		ETADriftPct     float64   `json:"eta_drift_pct"`
		Lat             float64   `json:"lat"`
		Lng             float64   `json:"lng"`
		Resolved        bool      `json:"resolved"`
		CreatedAt       time.Time `json:"created_at"`
	}

	var items []row
	for rows.Next() {
		var item row
		if err := rows.Scan(
			&item.ID, &item.RideID, &item.DriverID,
			&item.AnomalyType, &item.Severity, &item.Detail,
			&item.DeviationMeters, &item.ETADriftPct,
			&item.Lat, &item.Lng, &item.Resolved, &item.CreatedAt,
		); err != nil {
			continue
		}
		items = append(items, item)
	}
	if items == nil {
		items = []row{}
	}
	var anomalyTotal int
	_ = h.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM route_anomalies`).Scan(&anomalyTotal)
	writeJSON(w, http.StatusOK, map[string]interface{}{"anomalies": items, "total": anomalyTotal})
}

// ResolveIncident marks a safety incident as resolved.
func (h *Handler) ResolveIncident(w http.ResponseWriter, r *http.Request) {
	iid := chi.URLParam(r, "iid")

	var req struct {
		AdminNotes string `json:"admin_notes"`
		Status     string `json:"status"` // "resolved" | "dismissed" | "escalated"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.Status == "" {
		req.Status = "resolved"
	}

	tag, err := h.db.Exec(r.Context(),
		`UPDATE safety_incidents
		 SET status=$1, admin_notes=$2, resolved_at=NOW(), updated_at=NOW()
		 WHERE id=$3`,
		req.Status, req.AdminNotes, iid,
	)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "incident not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": iid, "status": req.Status})
}

// ---- helpers ----

// getOrCreateDetector lazily initialises a per-ride anomaly detector,
// loading the baseline route polyline from the ride_routes table.
func (h *Handler) getOrCreateDetector(ctx context.Context, rideID string) *anomaly.Detector {
	h.detMu.Lock()
	defer h.detMu.Unlock()
	if d, ok := h.dets[rideID]; ok {
		return d
	}
	// Load route from DB.
	var polyline string
	var durationMin int
	var startedAt time.Time
	err := h.db.QueryRow(ctx,
		`SELECT rr.polyline, rr.duration_minutes, COALESCE(r.started_at, r.updated_at)
		 FROM ride_routes rr
		 JOIN rides r ON r.id = rr.ride_id
		 WHERE rr.ride_id=$1 AND rr.polyline IS NOT NULL AND rr.polyline <> ''`,
		rideID,
	).Scan(&polyline, &durationMin, &startedAt)
	if err != nil || polyline == "" {
		return nil
	}
	d := anomaly.New(polyline, durationMin, startedAt)
	h.dets[rideID] = d
	return d
}

func paginate(q interface{ Get(string) string }) (limit, offset int) {
	limit = 50
	offset = 0
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			if n < 1 {
				n = 1
			} else if n > 200 {
				n = 200
			}
			limit = n
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	return
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (h *Handler) ensureRideStarted(ctx context.Context, rideID string) {
	_, _ = h.db.Exec(ctx,
		`UPDATE rides SET started_at = COALESCE(started_at, NOW()), status = CASE
		   WHEN status = 'accepted' THEN 'in_progress' ELSE status END,
		   updated_at = NOW()
		 WHERE id = $1 AND status IN ('accepted','in_progress')`,
		rideID,
	)
}
