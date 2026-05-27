package user

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/gender"
	"github.com/safdev758/wasselni-backend/internal/middleware"
)

type Handler struct {
	db         *pgxpool.Pool
	uploadDir  string
	appBaseURL string
}

func NewHandler(db *pgxpool.Pool, uploadDir, appBaseURL string) *Handler {
	return &Handler{db: db, uploadDir: uploadDir, appBaseURL: appBaseURL}
}

type UserProfile struct {
	ID         string  `json:"id"`
	Phone      string  `json:"phone"`
	Name       string  `json:"name"`
	Email      string  `json:"email"`
	AvatarURL  string  `json:"avatar_url"`
	Rating     float64 `json:"rating"`
	TotalRides int     `json:"total_rides"`
	Language             string `json:"language"`
	Gender               string `json:"gender"`
	GenderVerified       bool   `json:"gender_verified"`
	GenderVerifiedSource string `json:"gender_verified_source,omitempty"`
}

type UpdateProfileRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Language string `json:"language"`
	Gender   string `json:"gender"`
}

func (h *Handler) GetProfile(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())

	var u UserProfile
	err := h.db.QueryRow(r.Context(),
		`SELECT id, phone, name, email, avatar_url, rating, total_rides, language, gender, gender_verified, gender_verified_source FROM users WHERE id=$1`,
		userID,
	).Scan(&u.ID, &u.Phone, &u.Name, &u.Email, &u.AvatarURL, &u.Rating, &u.TotalRides, &u.Language, &u.Gender, &u.GenderVerified, &u.GenderVerifiedSource)
	if err != nil {
		http.Error(w, `{"error":"user not found"}`, http.StatusNotFound)
		return
	}

	writeJSON(w, http.StatusOK, u)
}

func (h *Handler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())

	var req UpdateProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	g := gender.Normalize(req.Gender)
	if req.Gender != "" && !gender.Valid(g) {
		http.Error(w, `{"error":"gender must be female or male"}`, http.StatusBadRequest)
		return
	}
	_, err := h.db.Exec(r.Context(),
		`UPDATE users SET name=COALESCE(NULLIF($2,''),name), email=COALESCE(NULLIF($3,''),email), language=COALESCE(NULLIF($4,''),language),
		 gender=CASE WHEN $5<>'' THEN $5 ELSE gender END,
		 updated_at=NOW() WHERE id=$1`,
		userID, req.Name, req.Email, req.Language, g,
	)
	if err != nil {
		slog.Error("update user", "error", err)
		http.Error(w, `{"error":"failed to update profile"}`, http.StatusInternalServerError)
		return
	}

	h.GetProfile(w, r)
}

func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	var u UserProfile
	err := h.db.QueryRow(r.Context(),
		`SELECT id, phone, name, email, avatar_url, rating, total_rides, language, gender, gender_verified, gender_verified_source FROM users WHERE id=$1`, id,
	).Scan(&u.ID, &u.Phone, &u.Name, &u.Email, &u.AvatarURL, &u.Rating, &u.TotalRides, &u.Language, &u.Gender, &u.GenderVerified, &u.GenderVerifiedSource)
	if err != nil {
		http.Error(w, `{"error":"user not found"}`, http.StatusNotFound)
		return
	}

	writeJSON(w, http.StatusOK, u)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	genderFilter := gender.Normalize(q.Get("gender"))

	sql := `SELECT id, phone, name, email, avatar_url, rating, total_rides, language, gender, gender_verified, gender_verified_source FROM users WHERE 1=1`
	args := []interface{}{}
	if genderFilter != "" {
		sql += ` AND gender=$1`
		args = append(args, genderFilter)
	}
	sql += ` ORDER BY created_at DESC LIMIT 200`

	rows, err := h.db.Query(r.Context(), sql, args...)
	if err != nil {
		http.Error(w, `{"error":"failed to list users"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var users []UserProfile
	for rows.Next() {
		var u UserProfile
		if err := rows.Scan(&u.ID, &u.Phone, &u.Name, &u.Email, &u.AvatarURL, &u.Rating, &u.TotalRides, &u.Language, &u.Gender, &u.GenderVerified, &u.GenderVerifiedSource); err != nil {
			continue
		}
		users = append(users, u)
	}
	if users == nil {
		users = []UserProfile{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"users": users, "total": len(users)})
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
