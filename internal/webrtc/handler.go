package webrtc

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

type Handler struct {
	hub        *ws.Hub
	turnServer string
	turnUser   string
	turnPass   string
}

func NewHandler(hub *ws.Hub, turnServer, turnUser, turnPass string) *Handler {
	return &Handler{hub: hub, turnServer: turnServer, turnUser: turnUser, turnPass: turnPass}
}

func (h *Handler) GetICEServers(w http.ResponseWriter, r *http.Request) {
	servers := []map[string]interface{}{
		{"urls": "stun:stun.l.google.com:19302"},
	}

	if h.turnServer != "" && h.turnUser != "" {
		servers = append(servers, map[string]interface{}{
			"urls":       h.turnServer,
			"username":   h.turnUser,
			"credential": h.turnPass,
		})
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"ice_servers": servers})
}

func (h *Handler) Signal(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")

	var payload struct {
		TargetType string          `json:"target_type"`
		TargetID   string          `json:"target_id"`
		Signal     json.RawMessage `json:"signal"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	signalMsg := map[string]interface{}{
		"type": "webrtc_signal",
		"payload": map[string]interface{}{
			"ride_id": rideID,
			"signal":  payload.Signal,
		},
	}
	msg, _ := json.Marshal(signalMsg)
	h.hub.SendToUser(payload.TargetType, payload.TargetID, msg)

	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
