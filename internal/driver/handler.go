package driver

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

type DriverProfile struct {
	ID               string   `json:"id"`
	Phone            string   `json:"phone"`
	Name             string   `json:"name"`
	Email            string   `json:"email"`
	AvatarURL        string   `json:"avatar_url"`
	Rating           float64  `json:"rating"`
	TotalRides       int      `json:"total_rides"`
	Status           string   `json:"status"`
	IsOnline         bool     `json:"is_online"`
	IsVerified       bool     `json:"is_verified"`
	IsOnboarded      bool     `json:"is_onboarded"`
	AcceptanceRate   float64  `json:"acceptance_rate"`
	CancellationRate float64  `json:"cancellation_rate"`
	Language         string   `json:"language"`
	Vehicle          *Vehicle `json:"vehicle,omitempty"`
}

type Vehicle struct {
	ID    string `json:"id"`
	Make  string `json:"make"`
	Model string `json:"model"`
	Year  int    `json:"year"`
	Plate string `json:"plate"`
	Color string `json:"color"`
	Type  string `json:"type"`
}

type UpdateStatusRequest struct {
	IsOnline  bool    `json:"is_online"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type OnboardingPersonalRequest struct {
	FullName    string `json:"full_name"`
	Email       string `json:"email"`
	HomeAddress struct {
		Street string `json:"street"`
		City   string `json:"city"`
		Zip    string `json:"zip"`
	} `json:"home_address"`
}

type OnboardingVehicleRequest struct {
	Vehicle struct {
		Make  string `json:"make"`
		Model string `json:"model"`
		Year  int    `json:"year"`
		Plate string `json:"plate"`
		Color string `json:"color"`
		Type  string `json:"type"`
	} `json:"vehicle"`
}

func (h *Handler) GetProfile(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())

	d, err := h.getDriverByID(r.Context(), driverID)
	if err != nil {
		http.Error(w, `{"error":"driver not found"}`, http.StatusNotFound)
		return
	}

	writeJSON(w, http.StatusOK, d)
}

func (h *Handler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())

	var req UpdateStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	if req.Latitude != 0 && req.Longitude != 0 {
		_, err := h.db.Exec(r.Context(),
			`UPDATE drivers SET is_online=$2, location=ST_SetSRID(ST_MakePoint($3, $4), 4326)::geography, updated_at=NOW() WHERE id=$1`,
			driverID, req.IsOnline, req.Longitude, req.Latitude,
		)
		if err != nil {
			slog.Error("update driver status", "error", err)
			http.Error(w, `{"error":"failed to update status"}`, http.StatusInternalServerError)
			return
		}
	} else {
		_, err := h.db.Exec(r.Context(),
			`UPDATE drivers SET is_online=$2, updated_at=NOW() WHERE id=$1`,
			driverID, req.IsOnline,
		)
		if err != nil {
			slog.Error("update driver status", "error", err)
			http.Error(w, `{"error":"failed to update status"}`, http.StatusInternalServerError)
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (h *Handler) OnboardPersonal(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())

	var req OnboardingPersonalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	_, err := h.db.Exec(r.Context(),
		`UPDATE drivers SET name=$2, email=$3, updated_at=NOW() WHERE id=$1`,
		driverID, req.FullName, req.Email,
	)
	if err != nil {
		slog.Error("onboard personal", "error", err)
		http.Error(w, `{"error":"failed to save personal info"}`, http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (h *Handler) OnboardVehicle(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())

	var req OnboardingVehicleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	var vehicleID string
	err := h.db.QueryRow(r.Context(),
		`INSERT INTO vehicles (make, model, year, plate, color, type) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		req.Vehicle.Make, req.Vehicle.Model, req.Vehicle.Year, req.Vehicle.Plate, req.Vehicle.Color, req.Vehicle.Type,
	).Scan(&vehicleID)
	if err != nil {
		slog.Error("create vehicle", "error", err)
		http.Error(w, `{"error":"failed to save vehicle"}`, http.StatusInternalServerError)
		return
	}

	_, err = h.db.Exec(r.Context(),
		`UPDATE drivers SET vehicle_id=$2, is_onboarded=TRUE, status='pending_verification', updated_at=NOW() WHERE id=$1`,
		driverID, vehicleID,
	)
	if err != nil {
		slog.Error("link vehicle", "error", err)
		http.Error(w, `{"error":"failed to link vehicle"}`, http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "onboarding_complete"})
}

func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	d, err := h.getDriverByID(r.Context(), id)
	if err != nil {
		http.Error(w, `{"error":"driver not found"}`, http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.Query(r.Context(),
		`SELECT d.id, d.phone, d.name, d.email, d.avatar_url, d.rating, d.total_rides, d.status, d.is_online, d.is_verified, d.is_onboarded, d.acceptance_rate, d.cancellation_rate, d.language,
		        v.id, v.make, v.model, v.year, v.plate, v.color, v.type
		 FROM drivers d LEFT JOIN vehicles v ON d.vehicle_id = v.id ORDER BY d.created_at DESC LIMIT 100`,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to list drivers"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var drivers []DriverProfile
	for rows.Next() {
		var d DriverProfile
		var vID, vMake, vModel, vPlate, vColor, vType *string
		var vYear *int
		if err := rows.Scan(
			&d.ID, &d.Phone, &d.Name, &d.Email, &d.AvatarURL, &d.Rating, &d.TotalRides,
			&d.Status, &d.IsOnline, &d.IsVerified, &d.IsOnboarded, &d.AcceptanceRate, &d.CancellationRate, &d.Language,
			&vID, &vMake, &vModel, &vYear, &vPlate, &vColor, &vType,
		); err != nil {
			continue
		}
		if vID != nil {
			d.Vehicle = &Vehicle{ID: *vID, Make: *vMake, Model: *vModel, Year: *vYear, Plate: *vPlate, Color: *vColor, Type: *vType}
		}
		drivers = append(drivers, d)
	}
	if drivers == nil {
		drivers = []DriverProfile{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"drivers": drivers, "total": len(drivers)})
}

func (h *Handler) GetEarningsToday(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())

	var earnings float64
	var trips int
	err := h.db.QueryRow(r.Context(),
		`SELECT COALESCE(SUM(final_price),0), COUNT(*) FROM rides WHERE driver_id=$1 AND status='completed' AND completed_at >= CURRENT_DATE`,
		driverID,
	).Scan(&earnings, &trips)
	if err != nil {
		earnings = 0
		trips = 0
	}

	var rating float64
	_ = h.db.QueryRow(r.Context(), `SELECT rating FROM drivers WHERE id=$1`, driverID).Scan(&rating)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"today_earnings": earnings,
		"today_trips":    trips,
		"rating":         rating,
	})
}

func (h *Handler) GetTransactions(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())

	rows, err := h.db.Query(r.Context(),
		`SELECT id, status, final_price, pickup_address, dropoff_address, completed_at FROM rides 
		 WHERE driver_id=$1 AND status IN ('completed','cancelled') ORDER BY created_at DESC LIMIT 50`,
		driverID,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to get transactions"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var txns []map[string]interface{}
	for rows.Next() {
		var id, status, pickup, dropoff string
		var price int
		var completedAt *string
		if err := rows.Scan(&id, &status, &price, &pickup, &dropoff, &completedAt); err != nil {
			continue
		}
		txns = append(txns, map[string]interface{}{
			"id": id, "status": status, "amount": price,
			"pickup": pickup, "dropoff": dropoff, "completed_at": completedAt,
		})
	}
	if txns == nil {
		txns = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"transactions": txns, "total": len(txns)})
}

func (h *Handler) getDriverByID(ctx context.Context, id string) (*DriverProfile, error) {
	var d DriverProfile
	var vID, vMake, vModel, vPlate, vColor, vType *string
	var vYear *int
	err := h.db.QueryRow(ctx,
		`SELECT d.id, d.phone, d.name, d.email, d.avatar_url, d.rating, d.total_rides, d.status, d.is_online, d.is_verified, d.is_onboarded, d.acceptance_rate, d.cancellation_rate, d.language,
		        v.id, v.make, v.model, v.year, v.plate, v.color, v.type
		 FROM drivers d LEFT JOIN vehicles v ON d.vehicle_id = v.id WHERE d.id=$1`, id,
	).Scan(
		&d.ID, &d.Phone, &d.Name, &d.Email, &d.AvatarURL, &d.Rating, &d.TotalRides,
		&d.Status, &d.IsOnline, &d.IsVerified, &d.IsOnboarded, &d.AcceptanceRate, &d.CancellationRate, &d.Language,
		&vID, &vMake, &vModel, &vYear, &vPlate, &vColor, &vType,
	)
	if err != nil {
		return nil, err
	}
	if vID != nil {
		d.Vehicle = &Vehicle{ID: *vID, Make: *vMake, Model: *vModel, Year: *vYear, Plate: *vPlate, Color: *vColor, Type: *vType}
	}
	return &d, nil
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
