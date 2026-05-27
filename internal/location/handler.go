package location

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	"github.com/safdev758/wasselni-backend/internal/routing"
)

// OSM Nominatim blocks generic or placeholder contact strings in User-Agent.
const nominatimUserAgent = "Wasselni-Algeria-RiderApp/1.0"

type Handler struct {
	db           *pgxpool.Pool
	mapsProvider string
	mapsAPIKey   string
	router       *routing.Client
}

func NewHandler(db *pgxpool.Pool, mapsProvider, mapsAPIKey string, router *routing.Client) *Handler {
	return &Handler{db: db, mapsProvider: mapsProvider, mapsAPIKey: mapsAPIKey, router: router}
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

	results, err := h.searchPlaces(query)
	if err != nil {
		slog.Error("location search", "error", err, "provider", h.mapsProvider)
		http.Error(w, `{"error":"search failed"}`, http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"results": results})
}

func (h *Handler) searchPlaces(query string) ([]map[string]interface{}, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []map[string]interface{}{}, nil
	}
	if h.router != nil && h.router.HasAPIKey() {
		results, err := h.searchORS(context.Background(), query)
		if err == nil && len(results) > 0 {
			return results, nil
		}
		if err != nil {
			slog.Warn("ors geocode search failed, falling back", "error", err)
		}
	}
	if h.mapsProvider == "google" && h.mapsAPIKey != "" {
		results, err := h.searchGoogle(query)
		if err == nil && len(results) > 0 {
			return results, nil
		}
		if err != nil {
			slog.Warn("google places search failed, falling back to nominatim", "error", err)
		}
	}
	return h.searchNominatim(query)
}

func (h *Handler) ReverseGeocode(w http.ResponseWriter, r *http.Request) {
	lat := r.URL.Query().Get("lat")
	lng := r.URL.Query().Get("lng")

	if lat == "" || lng == "" {
		http.Error(w, `{"error":"lat and lng are required"}`, http.StatusBadRequest)
		return
	}

	var result map[string]interface{}
	var err error
	if h.router != nil && h.router.HasAPIKey() {
		result, err = h.reverseORS(context.Background(), lat, lng)
	}
	if result == nil && h.mapsProvider == "google" && h.mapsAPIKey != "" {
		result, err = h.reverseGoogle(lat, lng)
	}
	if result == nil {
		result, err = h.reverseNominatim(lat, lng)
	}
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

	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", nominatimUserAgent)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("nominatim search: %s", resp.Status)
	}

	var raw []map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}

	var results []map[string]interface{}
	for _, item := range raw {
		displayName, _ := item["display_name"].(string)
		lat, _ := item["lat"].(string)
		lon, _ := item["lon"].(string)
		placeID := formatPlaceID(item["place_id"])
		name := displayName
		if idx := strings.Index(displayName, ","); idx > 0 {
			name = strings.TrimSpace(displayName[:idx])
		}
		results = append(results, map[string]interface{}{
			"place_id":     placeID,
			"display_name": displayName,
			"name":         name,
			"lat":          lat,
			"lon":          lon,
			"lng":          lon,
			"address":      displayName,
		})
	}
	if results == nil {
		results = []map[string]interface{}{}
	}

	return results, nil
}

func (h *Handler) searchGoogle(query string) ([]map[string]interface{}, error) {
	searchQuery := query
	if !strings.Contains(strings.ToLower(query), "algeria") && !strings.Contains(strings.ToLower(query), "algérie") {
		searchQuery = query + ", Algeria"
	}
	u := fmt.Sprintf(
		"https://maps.googleapis.com/maps/api/place/textsearch/json?query=%s&key=%s&region=dz&language=fr",
		url.QueryEscape(searchQuery), url.QueryEscape(h.mapsAPIKey),
	)

	resp, err := http.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Status  string `json:"status"`
		Results []struct {
			PlaceID          string `json:"place_id"`
			Name             string `json:"name"`
			FormattedAddress string `json:"formatted_address"`
			Geometry         struct {
				Location struct {
					Lat float64 `json:"lat"`
					Lng float64 `json:"lng"`
				} `json:"location"`
			} `json:"geometry"`
		} `json:"results"`
		ErrorMessage string `json:"error_message"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload.Status != "OK" && payload.Status != "ZERO_RESULTS" {
		return nil, fmt.Errorf("google places: %s %s", payload.Status, payload.ErrorMessage)
	}

	var results []map[string]interface{}
	for _, item := range payload.Results {
		lat := strconv.FormatFloat(item.Geometry.Location.Lat, 'f', -1, 64)
		lon := strconv.FormatFloat(item.Geometry.Location.Lng, 'f', -1, 64)
		displayName := item.FormattedAddress
		if displayName == "" {
			displayName = item.Name
		}
		results = append(results, map[string]interface{}{
			"place_id":     item.PlaceID,
			"display_name": displayName,
			"name":         item.Name,
			"lat":          lat,
			"lon":          lon,
			"lng":          lon,
			"address":      displayName,
		})
	}
	if results == nil {
		results = []map[string]interface{}{}
	}
	return results, nil
}

func (h *Handler) reverseGoogle(lat, lng string) (map[string]interface{}, error) {
	u := fmt.Sprintf(
		"https://maps.googleapis.com/maps/api/geocode/json?latlng=%s,%s&key=%s&language=fr",
		url.QueryEscape(lat), url.QueryEscape(lng), url.QueryEscape(h.mapsAPIKey),
	)

	resp, err := http.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Status  string `json:"status"`
		Results []struct {
			FormattedAddress string `json:"formatted_address"`
			Geometry         struct {
				Location struct {
					Lat float64 `json:"lat"`
					Lng float64 `json:"lng"`
				} `json:"location"`
			} `json:"geometry"`
		} `json:"results"`
		ErrorMessage string `json:"error_message"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload.Status != "OK" || len(payload.Results) == 0 {
		return nil, fmt.Errorf("google geocode: %s %s", payload.Status, payload.ErrorMessage)
	}

	r := payload.Results[0]
	return map[string]interface{}{
		"address": r.FormattedAddress,
		"lat":     strconv.FormatFloat(r.Geometry.Location.Lat, 'f', -1, 64),
		"lng":     strconv.FormatFloat(r.Geometry.Location.Lng, 'f', -1, 64),
	}, nil
}

func (h *Handler) reverseNominatim(lat, lng string) (map[string]interface{}, error) {
	u := fmt.Sprintf("https://nominatim.openstreetmap.org/reverse?lat=%s&lon=%s&format=json&addressdetails=1",
		url.QueryEscape(lat), url.QueryEscape(lng))

	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", nominatimUserAgent)

	resp, err := http.DefaultClient.Do(req)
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

func (h *Handler) searchORS(ctx context.Context, query string) ([]map[string]interface{}, error) {
	hits, err := h.router.GeocodeSearch(ctx, query, 10)
	if err != nil {
		return nil, err
	}
	if len(hits) == 0 && !strings.Contains(query, " ") {
		if alt := spacedElPlaceQuery(query); alt != "" {
			hits, err = h.router.GeocodeSearch(ctx, alt, 10)
			if err != nil {
				return nil, err
			}
		}
	}
	results := make([]map[string]interface{}, 0, len(hits))
	for _, hit := range hits {
		lat := strconv.FormatFloat(hit.Lat, 'f', -1, 64)
		lon := strconv.FormatFloat(hit.Lng, 'f', -1, 64)
		results = append(results, map[string]interface{}{
			"place_id":     hit.PlaceID,
			"display_name": hit.Label,
			"name":         hit.Name,
			"lat":          lat,
			"lon":          lon,
			"lng":          lon,
			"address":      hit.Label,
			"locality":     hit.Locality,
			"region":       hit.Region,
			"city":         hit.Locality,
			"wilaya":       hit.Region,
			"provider":     "ors",
		})
	}
	return results, nil
}

func (h *Handler) reverseORS(ctx context.Context, lat, lng string) (map[string]interface{}, error) {
	latF, err := strconv.ParseFloat(lat, 64)
	if err != nil {
		return nil, err
	}
	lngF, err := strconv.ParseFloat(lng, 64)
	if err != nil {
		return nil, err
	}
	rev, err := h.router.ReverseGeocode(ctx, latF, lngF)
	if err != nil {
		return nil, err
	}
	city := rev.Locality
	if city == "" {
		city = rev.Name
	}
	return map[string]interface{}{
		"address":  rev.Label,
		"lat":      lat,
		"lng":      lng,
		"locality": rev.Locality,
		"region":   rev.Region,
		"city":     city,
		"wilaya":   rev.Region,
		"country":  rev.Country,
		"provider": "ors",
	}, nil
}

// spacedElPlaceQuery turns "elharrouch" into "el harrouch" for Pelias search.
func spacedElPlaceQuery(query string) string {
	q := strings.TrimSpace(strings.ToLower(query))
	if strings.HasPrefix(q, "el") && len(q) > 3 && !strings.Contains(q, " ") {
		return "el " + strings.TrimPrefix(q, "el")
	}
	return ""
}

func formatPlaceID(v interface{}) string {
	switch id := v.(type) {
	case float64:
		return strconv.FormatInt(int64(id), 10)
	case json.Number:
		return id.String()
	case string:
		return id
	default:
		return fmt.Sprintf("%v", v)
	}
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
