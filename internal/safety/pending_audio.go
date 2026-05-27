package safety

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/safdev758/wasselni-backend/internal/safety/alert"
	"github.com/safdev758/wasselni-backend/internal/safety/audio"
)

type audioPendingRow struct {
	ID              string
	RideID          string
	RiderID         string
	ReasonCode      string
	MLLabel         string
	Confidence      float64
	AudioSnippetURL string
}

var errPendingNotFound = errors.New("pending audio evidence not found")

// mlLabelToReason maps classifier labels to report reason_code values.
func mlLabelToReason(label audio.Label) string {
	switch label {
	case audio.LabelSexualHarassment:
		return "harassment"
	case audio.LabelAggressive:
		return "verbal_abuse"
	case audio.LabelDistress:
		return "harassment"
	default:
		return "harassment"
	}
}

func (h *Handler) insertAudioPending(ctx context.Context, rideID, riderID string, label audio.Label, confidence float64, audioURL, pendingID string) error {
	reason := mlLabelToReason(label)
	_, err := h.db.Exec(ctx,
		`INSERT INTO safety_audio_pending (id, ride_id, rider_id, reason_code, ml_label, confidence, audio_snippet_url)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		pendingID, rideID, riderID, reason, string(label), confidence, audioURL,
	)
	return err
}

func (h *Handler) loadAudioPending(ctx context.Context, pendingID, rideID, riderID string) (*audioPendingRow, error) {
	var row audioPendingRow
	err := h.db.QueryRow(ctx,
		`SELECT id, ride_id, rider_id, reason_code, ml_label, confidence, audio_snippet_url
		 FROM safety_audio_pending
		 WHERE id=$1 AND ride_id=$2 AND rider_id=$3 AND expires_at > NOW()`,
		pendingID, rideID, riderID,
	).Scan(&row.ID, &row.RideID, &row.RiderID, &row.ReasonCode, &row.MLLabel, &row.Confidence, &row.AudioSnippetURL)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errPendingNotFound
		}
		return nil, err
	}
	return &row, nil
}

func (h *Handler) deleteAudioPending(ctx context.Context, pendingID string) {
	_, _ = h.db.Exec(ctx, `DELETE FROM safety_audio_pending WHERE id=$1`, pendingID)
}

// promotePendingToIncident creates a safety incident from rider-confirmed ML evidence.
func (h *Handler) promotePendingToIncident(
	ctx context.Context,
	pending *audioPendingRow,
	reporterType, reporterID string,
	notes string,
	gpsTrace []GPSTracePoint,
) (string, error) {
	gpsTraceBytes, _ := json.Marshal(gpsTrace)
	if gpsTrace == nil {
		gpsTraceBytes = []byte("[]")
	}
	if notes == "" {
		notes = fmt.Sprintf("Rider confirmed ML detection (%s, %.0f%% confidence)", pending.MLLabel, pending.Confidence*100)
	}

	var incidentID string
	err := h.db.QueryRow(ctx,
		`INSERT INTO safety_incidents
		   (id, ride_id, reporter_type, reporter_id, incident_type, severity, confidence,
		    audio_snippet_url, gps_trace, reason_code, notes, source)
		 VALUES ($1,$2,$3,$4,'REPORT_BUTTON','high',$5,$6,$7,$8,$9,'rider_confirmed_ml') RETURNING id`,
		pending.ID, pending.RideID, reporterType, reporterID,
		pending.Confidence, pending.AudioSnippetURL, gpsTraceBytes, pending.ReasonCode, notes,
	).Scan(&incidentID)
	if err != nil {
		return "", err
	}

	h.deleteAudioPending(ctx, pending.ID)

	h.engine.BroadcastIncident(ctx, alert.BroadcastPayload{
		ID:              incidentID,
		RideID:          pending.RideID,
		IncidentType:    "REPORT_BUTTON",
		Severity:        alert.SevHigh,
		Confidence:      pending.Confidence,
		ReasonCode:      pending.ReasonCode,
		AudioSnippetURL: pending.AudioSnippetURL,
		Detail:          fmt.Sprintf("Rider reported: %s (audio evidence attached)", pending.ReasonCode),
		EventType:       string(alert.EventSafetyAlert),
	})

	return incidentID, nil
}
