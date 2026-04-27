package rating

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
)

type Handler struct {
	db *pgxpool.Pool
}

func NewHandler(db *pgxpool.Pool) *Handler {
	return &Handler{db: db}
}

type RateRequest struct {
	Stars       int      `json:"stars"`
	Compliments []string `json:"compliments"`
	TipAmount   int      `json:"tip_amount"`
	Note        string   `json:"note"`
}

func (h *Handler) RateRide(w http.ResponseWriter, r *http.Request) {
	fromID := middleware.GetUserID(r.Context())
	fromType := middleware.GetUserType(r.Context())
	rideID := chi.URLParam(r, "id")

	var req RateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	if req.Stars < 1 || req.Stars > 5 {
		http.Error(w, `{"error":"stars must be between 1 and 5"}`, http.StatusBadRequest)
		return
	}

	var toType, toID string
	if fromType == "rider" {
		toType = "driver"
		err := h.db.QueryRow(r.Context(), `SELECT driver_id FROM rides WHERE id=$1`, rideID).Scan(&toID)
		if err != nil {
			http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
			return
		}
	} else {
		toType = "rider"
		err := h.db.QueryRow(r.Context(), `SELECT rider_id FROM rides WHERE id=$1`, rideID).Scan(&toID)
		if err != nil {
			http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
			return
		}
	}

	if req.Compliments == nil {
		req.Compliments = []string{}
	}

	_, err := h.db.Exec(r.Context(),
		`INSERT INTO ratings (ride_id, from_type, from_id, to_type, to_id, stars, compliments, tip_amount, note)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (ride_id, from_type, from_id) DO UPDATE SET stars=$6, compliments=$7, tip_amount=$8, note=$9`,
		rideID, fromType, fromID, toType, toID, req.Stars, req.Compliments, req.TipAmount, req.Note,
	)
	if err != nil {
		slog.Error("submit rating", "error", err)
		http.Error(w, `{"error":"failed to submit rating"}`, http.StatusInternalServerError)
		return
	}

	h.updateAggregateRating(r.Context(), toType, toID)

	writeJSON(w, http.StatusOK, map[string]string{"status": "rated"})
}

func (h *Handler) GetRatings(w http.ResponseWriter, r *http.Request) {
	targetType := r.URL.Query().Get("type")
	targetID := chi.URLParam(r, "id")

	if targetType == "" {
		targetType = "driver"
	}

	rows, err := h.db.Query(r.Context(),
		`SELECT id, ride_id, from_type, from_id, stars, compliments, tip_amount, note, created_at
		 FROM ratings WHERE to_type=$1 AND to_id=$2 ORDER BY created_at DESC LIMIT 50`,
		targetType, targetID,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to get ratings"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var ratings []map[string]interface{}
	for rows.Next() {
		var id, rideID, fType, fID, note, createdAt string
		var stars, tip int
		var compliments []string
		if err := rows.Scan(&id, &rideID, &fType, &fID, &stars, &compliments, &tip, &note, &createdAt); err != nil {
			continue
		}
		ratings = append(ratings, map[string]interface{}{
			"id": id, "ride_id": rideID, "from_type": fType, "from_id": fID,
			"stars": stars, "compliments": compliments, "tip_amount": tip,
			"note": note, "created_at": createdAt,
		})
	}
	if ratings == nil {
		ratings = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"ratings": ratings, "total": len(ratings)})
}

func (h *Handler) GetCompliments(w http.ResponseWriter, r *http.Request) {
	compliments := []map[string]string{
		{"id": "clean_car", "label": "Spotless Car", "icon": "sparkles"},
		{"id": "expert_nav", "label": "Expert Navigation", "icon": "navigate"},
		{"id": "great_chat", "label": "Great Conversation", "icon": "chatbubbles"},
		{"id": "smooth_ride", "label": "Smooth Ride", "icon": "speedometer"},
		{"id": "on_time", "label": "On Time", "icon": "time"},
		{"id": "polite", "label": "Very Polite", "icon": "happy"},
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"compliments": compliments})
}

func (h *Handler) updateAggregateRating(ctx context.Context, targetType, targetID string) {
	table := "users"
	if targetType == "driver" {
		table = "drivers"
	}
	query := `UPDATE ` + table + ` SET rating = (
		SELECT COALESCE(AVG(stars), 0) FROM ratings WHERE to_type=$1 AND to_id=$2
	) WHERE id=$2`
	_, _ = h.db.Exec(ctx, query, targetType, targetID)
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
