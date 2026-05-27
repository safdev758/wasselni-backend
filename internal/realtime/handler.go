package realtime

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/safdev758/wasselni-backend/internal/auth"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

type Handler struct {
	hub            *ws.Hub
	allowedOrigins string
	jwtSecret      string
}

func NewHandler(hub *ws.Hub, allowedOrigins, jwtSecret string) *Handler {
	return &Handler{hub: hub, allowedOrigins: allowedOrigins, jwtSecret: jwtSecret}
}

func (h *Handler) upgrader() websocket.Upgrader {
	return websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin: func(r *http.Request) bool {
			if h.allowedOrigins == "*" {
				return true
			}
			origin := r.Header.Get("Origin")
			for _, allowed := range strings.Split(h.allowedOrigins, ",") {
				if strings.TrimSpace(allowed) == origin {
					return true
				}
			}
			return false
		},
	}
}

func (h *Handler) Connect(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	userType := middleware.GetUserType(r.Context())

	// Browser clients (admin dashboard) cannot set Authorization headers on
	// WebSocket upgrades. Accept a ?token= query param as fallback and
	// validate it here before upgrading.
	if userID == "" {
		token := r.URL.Query().Get("token")
		if token == "" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		claims, err := auth.ValidateToken(token, h.jwtSecret)
		if err != nil {
			http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
			return
		}
		userID = claims.UserID
		userType = claims.UserType
	}

	u := h.upgrader()
	conn, err := u.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	client := &ws.Client{
		ID:       uuid.New().String(),
		UserType: userType,
		UserID:   userID,
		Conn:     conn,
		Send:     make(chan []byte, 256),
		Hub:      h.hub,
	}

	h.hub.Register <- client

	go client.WritePump()
	go client.ReadPump(func(c *ws.Client, msg []byte) {
		// Handle incoming WS messages (ping, location updates, etc.)
	})
}
