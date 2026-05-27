package chat

import (
	"encoding/json"
	"net/http"
	"strings"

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
	Message string `json:"message"` // mobile clients alias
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
	content := strings.TrimSpace(req.Content)
	if content == "" {
		content = strings.TrimSpace(req.Message)
	}
	if content == "" {
		http.Error(w, `{"error":"message content required"}`, http.StatusBadRequest)
		return
	}
	if len(content) > 2000 {
		http.Error(w, `{"error":"message too long"}`, http.StatusBadRequest)
		return
	}

	var status, riderID string
	var driverID *string
	err := h.db.QueryRow(r.Context(),
		`SELECT status, rider_id, driver_id FROM rides WHERE id=$1`, rideID,
	).Scan(&status, &riderID, &driverID)
	if err != nil {
		http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
		return
	}

	if status != "accepted" && status != "in_progress" {
		http.Error(w, `{"error":"chat is only available after a driver accepts the ride"}`, http.StatusConflict)
		return
	}
	if driverID == nil || *driverID == "" {
		http.Error(w, `{"error":"no driver assigned yet"}`, http.StatusConflict)
		return
	}

	isParticipant := (senderType == "rider" && senderID == riderID) ||
		(senderType == "driver" && senderID == *driverID)
	if !isParticipant {
		http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
		return
	}

	var msgID string
	err = h.db.QueryRow(r.Context(),
		`INSERT INTO messages (ride_id, sender_type, sender_id, content) VALUES ($1, $2, $3, $4) RETURNING id`,
		rideID, senderType, senderID, content,
	).Scan(&msgID)
	if err != nil {
		http.Error(w, `{"error":"failed to send message"}`, http.StatusInternalServerError)
		return
	}

	var recipientType, recipientID string
	if senderType == "rider" {
		recipientType = "driver"
		recipientID = *driverID
	} else {
		recipientType = "rider"
		recipientID = riderID
	}

	chatMsg := map[string]interface{}{
		"type": "chat_message",
		"data": map[string]interface{}{
			"message_id":  msgID,
			"ride_id":     rideID,
			"sender_type": senderType,
			"sender_id":   senderID,
			"content":     content,
		},
		"payload": map[string]interface{}{
			"message_id":  msgID,
			"ride_id":     rideID,
			"sender_type": senderType,
			"sender_id":   senderID,
			"content":     content,
		},
	}
	msg, _ := json.Marshal(chatMsg)
	h.hub.SendToUser(recipientType, recipientID, msg)

	writeJSON(w, http.StatusCreated, map[string]string{"message_id": msgID})
}

func (h *Handler) GetMessages(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	senderID := middleware.GetUserID(r.Context())
	senderType := middleware.GetUserType(r.Context())

	var riderID string
	var driverID *string
	err := h.db.QueryRow(r.Context(),
		`SELECT rider_id, driver_id FROM rides WHERE id=$1`, rideID,
	).Scan(&riderID, &driverID)
	if err != nil {
		http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
		return
	}
	isParticipant := senderType == "admin" ||
		(senderType == "rider" && senderID == riderID) ||
		(senderType == "driver" && driverID != nil && senderID == *driverID)
	if !isParticipant {
		http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
		return
	}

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
