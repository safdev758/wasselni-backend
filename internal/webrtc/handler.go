package webrtc

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

// Handler relays WebRTC signaling (SDP/ICE/call control) over WebSocket only.
// Media stays peer-to-peer; the server never proxies audio/video.
type Handler struct {
	hub        *ws.Hub
	db         *pgxpool.Pool
	turnServer string
	turnUser   string
	turnPass   string
}

func NewHandler(hub *ws.Hub, db *pgxpool.Pool, turnServer, turnUser, turnPass string) *Handler {
	return &Handler{hub: hub, db: db, turnServer: turnServer, turnUser: turnUser, turnPass: turnPass}
}

func (h *Handler) GetICEServers(w http.ResponseWriter, r *http.Request) {
	servers := []map[string]interface{}{
		{"urls": "stun:stun.l.google.com:19302"},
		{"urls": "stun:stun1.l.google.com:19302"},
	}

	if h.turnServer != "" {
		entry := map[string]interface{}{"urls": h.turnServer}
		if h.turnUser != "" {
			entry["username"] = h.turnUser
			entry["credential"] = h.turnPass
		}
		servers = append(servers, entry)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"ice_servers": servers})
}

func (h *Handler) Signal(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	senderID := middleware.GetUserID(r.Context())
	senderType := middleware.GetUserType(r.Context())

	var body struct {
		TargetType string          `json:"target_type"`
		TargetID   string          `json:"target_id"`
		Signal     json.RawMessage `json:"signal"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}
	if body.TargetType == "" || body.TargetID == "" || len(body.Signal) == 0 {
		http.Error(w, `{"error":"target_type, target_id, and signal required"}`, http.StatusBadRequest)
		return
	}
	if body.TargetType != "rider" && body.TargetType != "driver" {
		http.Error(w, `{"error":"invalid target_type"}`, http.StatusBadRequest)
		return
	}

	if err := h.assertCallAllowed(r, rideID, senderType, senderID); err != nil {
		http.Error(w, `{"error":"`+err.Error()+`"}`, http.StatusForbidden)
		return
	}

	var signalObj interface{}
	_ = json.Unmarshal(body.Signal, &signalObj)

	envelope := map[string]interface{}{
		"ride_id":    rideID,
		"from_type":  senderType,
		"from_id":    senderID,
		"signal":     signalObj,
	}
	signalMsg := map[string]interface{}{
		"type":    "webrtc_signal",
		"data":    envelope,
		"payload": envelope,
	}
	msg, _ := json.Marshal(signalMsg)
	h.hub.SendToUser(body.TargetType, body.TargetID, msg)

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) assertCallAllowed(r *http.Request, rideID, senderType, senderID string) error {
	var status, riderID string
	var driverID *string
	err := h.db.QueryRow(r.Context(),
		`SELECT status, rider_id, driver_id FROM rides WHERE id=$1`, rideID,
	).Scan(&status, &riderID, &driverID)
	if err != nil {
		return errNotRideParticipant
	}
	if status != "accepted" && status != "in_progress" {
		return errCallNotAllowed
	}
	if driverID == nil || *driverID == "" {
		return errCallNotAllowed
	}
	ok := (senderType == "rider" && senderID == riderID) ||
		(senderType == "driver" && senderID == *driverID)
	if !ok {
		return errNotRideParticipant
	}
	return nil
}

var (
	errCallNotAllowed      = &signalError{"calls only during an active ride with assigned driver"}
	errNotRideParticipant  = &signalError{"not a participant on this ride"}
)

type signalError struct{ msg string }

func (e *signalError) Error() string { return e.msg }

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
