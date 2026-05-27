package notification

import (
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

type Handler struct {
	db  *pgxpool.Pool
	hub *ws.Hub
}

func NewHandler(db *pgxpool.Pool, hub *ws.Hub) *Handler {
	return &Handler{db: db, hub: hub}
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// SendToUser delivers an in-app WS notification to a connected user.
func (h *Handler) SendToUser(userType, userID, notifType, title, body string) {
	msg := map[string]interface{}{
		"type": "notification",
		"payload": map[string]interface{}{
			"notification_type": notifType,
			"title":             title,
			"body":              body,
		},
	}
	data, _ := json.Marshal(msg)
	h.hub.SendToUser(userType, userID, data)
}

// RegisterPushToken persists an Expo / FCM / APNs push token for the caller.
// POST /notifications/push-token  { "token": "ExponentPushToken[...]", "platform": "ios"|"android" }
func (h *Handler) RegisterPushToken(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	var body struct {
		Token    string `json:"token"`
		Platform string `json:"platform"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "token required"})
		return
	}
	_, err := h.db.Exec(r.Context(),
		`INSERT INTO push_tokens (user_id, token, platform, updated_at)
		 VALUES ($1, $2, $3, NOW())
		 ON CONFLICT (user_id, token) DO UPDATE SET platform=$3, updated_at=NOW()`,
		userID, body.Token, body.Platform,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to register token"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "registered"})
}

// GetPreferences returns the caller's notification preference flags.
// GET /notifications/preferences
func (h *Handler) GetPreferences(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	var rides, promos, safety bool
	err := h.db.QueryRow(r.Context(),
		`SELECT rides, promos, safety FROM notification_preferences WHERE user_id=$1`,
		userID,
	).Scan(&rides, &promos, &safety)
	if err != nil {
		// Return defaults if no row exists yet.
		writeJSON(w, http.StatusOK, map[string]bool{"rides": true, "promos": true, "safety": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"rides": rides, "promos": promos, "safety": safety})
}

// UpdatePreferences upserts the caller's notification preference flags.
// PUT /notifications/preferences  { "rides": true, "promos": false, "safety": true }
func (h *Handler) UpdatePreferences(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	var body struct {
		Rides  bool `json:"rides"`
		Promos bool `json:"promos"`
		Safety bool `json:"safety"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	_, err := h.db.Exec(r.Context(),
		`INSERT INTO notification_preferences (user_id, rides, promos, safety)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (user_id) DO UPDATE SET rides=$2, promos=$3, safety=$4`,
		userID, body.Rides, body.Promos, body.Safety,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update preferences"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (h *Handler) HealthCheck(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
