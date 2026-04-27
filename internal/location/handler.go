package location

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
)

type Handler struct {
	db           *pgxpool.Pool
	mapsProvider string
	mapsAPIKey   string
}

func NewHandler(db *pgxpool.Pool, mapsProvider, mapsAPIKey string) *Handler {
	return &Handler{db: db, mapsProvider: mapsProvider, mapsAPIKey: mapsAPIKey}
}

type SaveLocationRequest struct {
	Name    string  `json:"name"`
	Address string  `json:"address"`
	Lat     float64 `json:"lat"`
	Lng     float64 `json:"lng"`
}

func (h *Handler) Search(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	if query == "" {
		http.Error(w, `{"error":"query parameter q is required"}`, http.StatusBadRequest)
		return
	}

	results, err := h.searchNominatim(query)
	if err != nil {
		slog.Error("location search", "error", err)
		http.Error(w, `{"error":"search failed"}`, http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"results": results})
}

func (h *Handler) ReverseGeocode(w http.ResponseWriter, r *http.Request) {
	lat := r.URL.Query().Get("lat")
	lng := r.URL.Query().Get("lng")

	if lat == "" || lng == "" {
		http.Error(w, `{"error":"lat and lng are required"}`, http.StatusBadRequest)
		return
	}

	result, err := h.reverseNominatim(lat, lng)
	if err != nil {
		slog.Error("reverse geocode", "error", err)
		http.Error(w, `{"error":"reverse geocode failed"}`, http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) GetSaved(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())

	rows, err := h.db.Query(r.Context(),
		`SELECT id, name, address, lat, lng FROM saved_locations WHERE user_id=$1 ORDER BY created_at DESC`,
		userID,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to get saved locations"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var locations []map[string]interface{}
	for rows.Next() {
		var id, name, address string
		var lat, lng float64
		if err := rows.Scan(&id, &name, &address, &lat, &lng); err != nil {
			continue
		}
		locations = append(locations, map[string]interface{}{
			"id": id, "name": name, "address": address, "lat": lat, "lng": lng,
		})
	}
	if locations == nil {
		locations = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"locations": locations})
}

func (h *Handler) SaveLocation(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())

	var req SaveLocationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	var locID string
	err := h.db.QueryRow(r.Context(),
		`INSERT INTO saved_locations (user_id, name, address, lat, lng) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
		userID, req.Name, req.Address, req.Lat, req.Lng,
	).Scan(&locID)
	if err != nil {
		http.Error(w, `{"error":"failed to save location"}`, http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]string{"id": locID})
}

func (h *Handler) DeleteSaved(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	locID := r.URL.Query().Get("id")

	_, err := h.db.Exec(r.Context(),
		`DELETE FROM saved_locations WHERE id=$1 AND user_id=$2`, locID, userID,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to delete location"}`, http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) searchNominatim(query string) ([]map[string]interface{}, error) {
	u := fmt.Sprintf("https://nominatim.openstreetmap.org/search?q=%s&format=json&addressdetails=1&limit=10&countrycodes=dz",
		url.QueryEscape(query))

	resp, err := http.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var raw []map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}

	var results []map[string]interface{}
	for _, item := range raw {
		results = append(results, map[string]interface{}{
			"name":    item["display_name"],
			"lat":     item["lat"],
			"lng":     item["lon"],
			"address": item["display_name"],
		})
	}
	if results == nil {
		results = []map[string]interface{}{}
	}

	return results, nil
}

func (h *Handler) reverseNominatim(lat, lng string) (map[string]interface{}, error) {
	u := fmt.Sprintf("https://nominatim.openstreetmap.org/reverse?lat=%s&lon=%s&format=json&addressdetails=1",
		url.QueryEscape(lat), url.QueryEscape(lng))

	resp, err := http.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"address": raw["display_name"],
		"lat":     raw["lat"],
		"lng":     raw["lon"],
	}, nil
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
