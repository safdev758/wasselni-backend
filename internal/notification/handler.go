package notification

import (
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

type Handler struct {
	db  *pgxpool.Pool
	hub *ws.Hub
}

func NewHandler(db *pgxpool.Pool, hub *ws.Hub) *Handler {
	return &Handler{db: db, hub: hub}
}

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

func (h *Handler) HealthCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
