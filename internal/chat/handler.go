package chat

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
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

type SendMessageRequest struct {
	Content string `json:"content"`
}

func (h *Handler) SendMessage(w http.ResponseWriter, r *http.Request) {
	senderID := middleware.GetUserID(r.Context())
	senderType := middleware.GetUserType(r.Context())
	rideID := chi.URLParam(r, "id")

	var req SendMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	var msgID string
	err := h.db.QueryRow(r.Context(),
		`INSERT INTO messages (ride_id, sender_type, sender_id, content) VALUES ($1, $2, $3, $4) RETURNING id`,
		rideID, senderType, senderID, req.Content,
	).Scan(&msgID)
	if err != nil {
		http.Error(w, `{"error":"failed to send message"}`, http.StatusInternalServerError)
		return
	}

	var recipientType, recipientID string
	if senderType == "rider" {
		recipientType = "driver"
		_ = h.db.QueryRow(r.Context(), `SELECT driver_id FROM rides WHERE id=$1`, rideID).Scan(&recipientID)
	} else {
		recipientType = "rider"
		_ = h.db.QueryRow(r.Context(), `SELECT rider_id FROM rides WHERE id=$1`, rideID).Scan(&recipientID)
	}

	chatMsg := map[string]interface{}{
		"type": "chat_message",
		"payload": map[string]interface{}{
			"message_id":  msgID,
			"ride_id":     rideID,
			"sender_type": senderType,
			"sender_id":   senderID,
			"content":     req.Content,
		},
	}
	msg, _ := json.Marshal(chatMsg)
	h.hub.SendToUser(recipientType, recipientID, msg)

	writeJSON(w, http.StatusCreated, map[string]string{"message_id": msgID})
}

func (h *Handler) GetMessages(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")

	rows, err := h.db.Query(r.Context(),
		`SELECT id, sender_type, sender_id, content, created_at FROM messages WHERE ride_id=$1 ORDER BY created_at ASC`,
		rideID,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to get messages"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var messages []map[string]interface{}
	for rows.Next() {
		var id, sType, sID, content, createdAt string
		if err := rows.Scan(&id, &sType, &sID, &content, &createdAt); err != nil {
			continue
		}
		messages = append(messages, map[string]interface{}{
			"id": id, "sender_type": sType, "sender_id": sID,
			"content": content, "created_at": createdAt,
		})
	}
	if messages == nil {
		messages = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"messages": messages})
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
