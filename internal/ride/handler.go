package ride

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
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

// Pricing constants (DZD)
const (
	BaseFareEconomy = 150
	BaseFarePlus    = 250
	BaseFareXL      = 400
	PerKmEconomy    = 30
	PerKmPlus       = 45
	PerKmXL         = 60
	PerMinEconomy   = 10
	PerMinPlus      = 15
	PerMinXL        = 20
	MinFare         = 200
)

type EstimateRequest struct {
	Pickup struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
		Address   string  `json:"address"`
	} `json:"pickup"`
	Dropoff struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
		Address   string  `json:"address"`
	} `json:"dropoff"`
}

type RideOption struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Seats         int    `json:"seats"`
	ETAMinutes    int    `json:"eta_minutes"`
	Price         int    `json:"price"`
	OriginalPrice *int   `json:"original_price,omitempty"`
}

type CreateRideRequest struct {
	PickupAddress  string  `json:"pickup_address"`
	PickupLat      float64 `json:"pickup_lat"`
	PickupLng      float64 `json:"pickup_lng"`
	DropoffAddress string  `json:"dropoff_address"`
	DropoffLat     float64 `json:"dropoff_lat"`
	DropoffLng     float64 `json:"dropoff_lng"`
	VehicleType    string  `json:"vehicle_type"`
	RiderPrice     int     `json:"rider_price"`
	PaymentMethod  string  `json:"payment_method"`
}

type CounterOfferRequest struct {
	OfferedPrice int `json:"offered_price"`
}

func (h *Handler) Estimate(w http.ResponseWriter, r *http.Request) {
	var req EstimateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	distanceKm := haversine(req.Pickup.Latitude, req.Pickup.Longitude, req.Dropoff.Latitude, req.Dropoff.Longitude)
	durationMin := int(distanceKm * 2.5)
	if durationMin < 5 {
		durationMin = 5
	}

	surge := h.getSurgeMultiplier(req.Pickup.Latitude, req.Pickup.Longitude)

	economyPrice := calculatePrice(BaseFareEconomy, PerKmEconomy, PerMinEconomy, distanceKm, durationMin, surge)
	plusPrice := calculatePrice(BaseFarePlus, PerKmPlus, PerMinPlus, distanceKm, durationMin, surge)
	xlPrice := calculatePrice(BaseFareXL, PerKmXL, PerMinXL, distanceKm, durationMin, surge)

	nearbyCount := h.countNearbyDrivers(r.Context(), req.Pickup.Latitude, req.Pickup.Longitude)
	etaEconomy := estimateETA(nearbyCount, "economy")
	etaPlus := estimateETA(nearbyCount, "plus")
	etaXL := estimateETA(nearbyCount, "xl")

	options := []RideOption{
		{ID: "economy", Name: "Wasselni Go", Seats: 4, ETAMinutes: etaEconomy, Price: economyPrice},
		{ID: "plus", Name: "Wasselni Plus", Seats: 4, ETAMinutes: etaPlus, Price: plusPrice},
		{ID: "xl", Name: "Wasselni XL", Seats: 6, ETAMinutes: etaXL, Price: xlPrice},
	}

	if surge > 1.0 {
		for i := range options {
			origPrice := int(float64(options[i].Price) / surge)
			options[i].OriginalPrice = &origPrice
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"options":          options,
		"distance_km":      math.Round(distanceKm*10) / 10,
		"duration_minutes": durationMin,
		"surge_multiplier": surge,
	})
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	riderID := middleware.GetUserID(r.Context())

	var req CreateRideRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	if req.PaymentMethod == "" {
		req.PaymentMethod = "cash"
	}

	distanceKm := haversine(req.PickupLat, req.PickupLng, req.DropoffLat, req.DropoffLng)
	durationMin := int(distanceKm * 2.5)
	if durationMin < 5 {
		durationMin = 5
	}

	surge := h.getSurgeMultiplier(req.PickupLat, req.PickupLng)
	suggestedPrice := calculatePrice(BaseFareEconomy, PerKmEconomy, PerMinEconomy, distanceKm, durationMin, surge)
	if req.VehicleType == "plus" {
		suggestedPrice = calculatePrice(BaseFarePlus, PerKmPlus, PerMinPlus, distanceKm, durationMin, surge)
	} else if req.VehicleType == "xl" {
		suggestedPrice = calculatePrice(BaseFareXL, PerKmXL, PerMinXL, distanceKm, durationMin, surge)
	}

	riderPrice := req.RiderPrice
	if riderPrice <= 0 {
		riderPrice = suggestedPrice
	}

	var rideID string
	err := h.db.QueryRow(r.Context(),
		`INSERT INTO rides (rider_id, status, vehicle_type, pickup_address, pickup_lat, pickup_lng, dropoff_address, dropoff_lat, dropoff_lng, distance_km, duration_minutes, suggested_price, rider_price, payment_method)
		 VALUES ($1, 'searching', $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) RETURNING id`,
		riderID, req.VehicleType, req.PickupAddress, req.PickupLat, req.PickupLng,
		req.DropoffAddress, req.DropoffLat, req.DropoffLng,
		distanceKm, durationMin, suggestedPrice, riderPrice, req.PaymentMethod,
	).Scan(&rideID)
	if err != nil {
		slog.Error("create ride", "error", err)
		http.Error(w, `{"error":"failed to create ride"}`, http.StatusInternalServerError)
		return
	}

	h.broadcastToNearbyDrivers(req.PickupLat, req.PickupLng, rideID, req, riderPrice)

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"ride_id":         rideID,
		"status":          "searching",
		"suggested_price": suggestedPrice,
		"rider_price":     riderPrice,
	})
}

func (h *Handler) AcceptRide(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())
	rideID := chi.URLParam(r, "id")

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(r.Context())

	var currentStatus, riderID string
	var riderPrice int
	err = tx.QueryRow(r.Context(),
		`SELECT status, rider_id, rider_price FROM rides WHERE id=$1 FOR UPDATE`, rideID,
	).Scan(&currentStatus, &riderID, &riderPrice)
	if err != nil {
		http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
		return
	}

	if currentStatus != "searching" {
		http.Error(w, `{"error":"ride already accepted"}`, http.StatusConflict)
		return
	}

	_, err = tx.Exec(r.Context(),
		`UPDATE rides SET driver_id=$2, status='accepted', final_price=rider_price, updated_at=NOW() WHERE id=$1`,
		rideID, driverID,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to accept ride"}`, http.StatusInternalServerError)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		http.Error(w, `{"error":"failed to commit"}`, http.StatusInternalServerError)
		return
	}

	var driverName string
	var driverRating float64
	var vMake, vModel, vPlate, vColor string
	_ = h.db.QueryRow(r.Context(),
		`SELECT d.name, d.rating, COALESCE(v.make,''), COALESCE(v.model,''), COALESCE(v.plate,''), COALESCE(v.color,'')
		 FROM drivers d LEFT JOIN vehicles v ON d.vehicle_id=v.id WHERE d.id=$1`, driverID,
	).Scan(&driverName, &driverRating, &vMake, &vModel, &vPlate, &vColor)

	driverInfo := map[string]interface{}{
		"type": "driver_assigned",
		"payload": map[string]interface{}{
			"ride_id": rideID,
			"driver": map[string]interface{}{
				"id":      driverID,
				"name":    driverName,
				"rating":  driverRating,
				"vehicle": vMake + " " + vModel + " • " + vColor,
				"plate":   vPlate,
			},
			"eta_minutes": 4,
		},
	}
	msg, _ := json.Marshal(driverInfo)
	h.hub.SendToUser("rider", riderID, msg)

	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted", "ride_id": rideID})
}

func (h *Handler) CounterOffer(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())
	rideID := chi.URLParam(r, "id")

	var req CounterOfferRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	var riderID, status string
	err := h.db.QueryRow(r.Context(),
		`SELECT rider_id, status FROM rides WHERE id=$1`, rideID,
	).Scan(&riderID, &status)
	if err != nil {
		http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
		return
	}

	if status != "searching" {
		http.Error(w, `{"error":"ride no longer available"}`, http.StatusConflict)
		return
	}

	_, err = h.db.Exec(r.Context(),
		`INSERT INTO ride_offers (ride_id, driver_id, offered_price) VALUES ($1, $2, $3)`,
		rideID, driverID, req.OfferedPrice,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to submit counter offer"}`, http.StatusInternalServerError)
		return
	}

	var driverName string
	var driverRating float64
	_ = h.db.QueryRow(r.Context(), `SELECT name, rating FROM drivers WHERE id=$1`, driverID).Scan(&driverName, &driverRating)

	counterMsg := map[string]interface{}{
		"type": "price_counter",
		"payload": map[string]interface{}{
			"ride_id":       rideID,
			"offer_id":      "",
			"driver_id":     driverID,
			"driver_name":   driverName,
			"driver_rating": driverRating,
			"offered_price": req.OfferedPrice,
		},
	}
	msg, _ := json.Marshal(counterMsg)
	h.hub.SendToUser("rider", riderID, msg)

	writeJSON(w, http.StatusOK, map[string]string{"status": "counter_offer_sent"})
}

func (h *Handler) AcceptCounterOffer(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	offerID := chi.URLParam(r, "offerId")

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(r.Context())

	var driverID string
	var offeredPrice int
	err = tx.QueryRow(r.Context(),
		`SELECT driver_id, offered_price FROM ride_offers WHERE id=$1 AND ride_id=$2 AND status='pending' FOR UPDATE`,
		offerID, rideID,
	).Scan(&driverID, &offeredPrice)
	if err != nil {
		http.Error(w, `{"error":"offer not found"}`, http.StatusNotFound)
		return
	}

	_, _ = tx.Exec(r.Context(), `UPDATE ride_offers SET status='accepted' WHERE id=$1`, offerID)
	_, _ = tx.Exec(r.Context(), `UPDATE ride_offers SET status='rejected' WHERE ride_id=$1 AND id!=$2`, rideID, offerID)
	_, _ = tx.Exec(r.Context(),
		`UPDATE rides SET driver_id=$2, status='accepted', final_price=$3, updated_at=NOW() WHERE id=$1`,
		rideID, driverID, offeredPrice,
	)

	if err := tx.Commit(r.Context()); err != nil {
		http.Error(w, `{"error":"failed to commit"}`, http.StatusInternalServerError)
		return
	}

	acceptMsg := map[string]interface{}{
		"type": "offer_accepted",
		"payload": map[string]interface{}{
			"ride_id":     rideID,
			"final_price": offeredPrice,
		},
	}
	msg, _ := json.Marshal(acceptMsg)
	h.hub.SendToUser("driver", driverID, msg)

	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
}

func (h *Handler) UpdateRiderPrice(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")

	var req struct {
		RiderPrice int `json:"rider_price"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	_, err := h.db.Exec(r.Context(),
		`UPDATE rides SET rider_price=$2, updated_at=NOW() WHERE id=$1 AND status='searching'`, rideID, req.RiderPrice,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to update price"}`, http.StatusInternalServerError)
		return
	}

	var pickupLat, pickupLng float64
	_ = h.db.QueryRow(r.Context(), `SELECT pickup_lat, pickup_lng FROM rides WHERE id=$1`, rideID).Scan(&pickupLat, &pickupLng)

	priceUpdate := map[string]interface{}{
		"type": "ride_price_update",
		"payload": map[string]interface{}{
			"ride_id":     rideID,
			"rider_price": req.RiderPrice,
		},
	}
	msg, _ := json.Marshal(priceUpdate)
	h.broadcastToNearbyDriversRaw(pickupLat, pickupLng, msg)

	writeJSON(w, http.StatusOK, map[string]string{"status": "price_updated"})
}

func (h *Handler) CancelRide(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")

	var reason struct {
		Reason string `json:"reason"`
	}
	json.NewDecoder(r.Body).Decode(&reason)

	var driverID *string
	var status string
	err := h.db.QueryRow(r.Context(), `SELECT status, driver_id FROM rides WHERE id=$1`, rideID).Scan(&status, &driverID)
	if err != nil {
		http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
		return
	}

	if status == "completed" {
		http.Error(w, `{"error":"cannot cancel completed ride"}`, http.StatusConflict)
		return
	}

	_, _ = h.db.Exec(r.Context(),
		`UPDATE rides SET status='cancelled', cancel_reason=$2, cancelled_at=NOW(), updated_at=NOW() WHERE id=$1`,
		rideID, reason.Reason,
	)

	if driverID != nil {
		cancelMsg := map[string]interface{}{
			"type": "ride_cancelled",
			"payload": map[string]interface{}{
				"ride_id": rideID,
				"reason":  reason.Reason,
			},
		}
		msg, _ := json.Marshal(cancelMsg)
		h.hub.SendToUser("driver", *driverID, msg)
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) CompleteRide(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")

	var riderID string
	err := h.db.QueryRow(r.Context(),
		`UPDATE rides SET status='completed', completed_at=NOW(), updated_at=NOW() WHERE id=$1 AND status IN ('accepted','in_progress') RETURNING rider_id`,
		rideID,
	).Scan(&riderID)
	if err != nil {
		http.Error(w, `{"error":"ride not found or already completed"}`, http.StatusNotFound)
		return
	}

	_, _ = h.db.Exec(r.Context(), `UPDATE users SET total_rides=total_rides+1 WHERE id=$1`, riderID)

	driverID := middleware.GetUserID(r.Context())
	_, _ = h.db.Exec(r.Context(), `UPDATE drivers SET total_rides=total_rides+1 WHERE id=$1`, driverID)

	completeMsg := map[string]interface{}{
		"type": "ride_completed",
		"payload": map[string]interface{}{
			"ride_id": rideID,
		},
	}
	msg, _ := json.Marshal(completeMsg)
	h.hub.SendToUser("rider", riderID, msg)

	writeJSON(w, http.StatusOK, map[string]string{"status": "completed"})
}

func (h *Handler) GetRide(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")

	var ride map[string]interface{}
	var id, status, vehicleType, pickupAddr, dropoffAddr, paymentMethod, cancelReason string
	var riderID string
	var driverID *string
	var pickupLat, pickupLng, dropoffLat, dropoffLng, distanceKm float64
	var durationMin, suggestedPrice, riderPrice, finalPrice int

	err := h.db.QueryRow(r.Context(),
		`SELECT id, rider_id, driver_id, status, vehicle_type, pickup_address, pickup_lat, pickup_lng,
		        dropoff_address, dropoff_lat, dropoff_lng, distance_km, duration_minutes,
		        suggested_price, rider_price, final_price, payment_method, cancel_reason
		 FROM rides WHERE id=$1`, rideID,
	).Scan(&id, &riderID, &driverID, &status, &vehicleType, &pickupAddr, &pickupLat, &pickupLng,
		&dropoffAddr, &dropoffLat, &dropoffLng, &distanceKm, &durationMin,
		&suggestedPrice, &riderPrice, &finalPrice, &paymentMethod, &cancelReason,
	)
	if err != nil {
		http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
		return
	}

	ride = map[string]interface{}{
		"id": id, "rider_id": riderID, "driver_id": driverID,
		"status": status, "vehicle_type": vehicleType,
		"pickup":  map[string]interface{}{"address": pickupAddr, "latitude": pickupLat, "longitude": pickupLng},
		"dropoff": map[string]interface{}{"address": dropoffAddr, "latitude": dropoffLat, "longitude": dropoffLng},
		"distance_km": distanceKm, "duration_minutes": durationMin,
		"suggested_price": suggestedPrice, "rider_price": riderPrice, "final_price": finalPrice,
		"payment_method": paymentMethod, "cancel_reason": cancelReason,
	}

	writeJSON(w, http.StatusOK, ride)
}

func (h *Handler) ListRides(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.Query(r.Context(),
		`SELECT id, rider_id, driver_id, status, vehicle_type, pickup_address, dropoff_address, final_price, distance_km, duration_minutes, created_at
		 FROM rides ORDER BY created_at DESC LIMIT 100`,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to list rides"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var rides []map[string]interface{}
	for rows.Next() {
		var id, riderID, status, vType, pickup, dropoff, createdAt string
		var driverID *string
		var price int
		var dist float64
		var dur int
		if err := rows.Scan(&id, &riderID, &driverID, &status, &vType, &pickup, &dropoff, &price, &dist, &dur, &createdAt); err != nil {
			continue
		}
		rides = append(rides, map[string]interface{}{
			"id": id, "rider_id": riderID, "driver_id": driverID,
			"status": status, "vehicle_type": vType,
			"pickup": pickup, "dropoff": dropoff,
			"final_price": price, "distance_km": dist, "duration_minutes": dur,
			"created_at": createdAt,
		})
	}
	if rides == nil {
		rides = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"rides": rides, "total": len(rides)})
}

func (h *Handler) GetOffers(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")

	rows, err := h.db.Query(r.Context(),
		`SELECT ro.id, ro.driver_id, ro.offered_price, ro.status, ro.created_at, d.name, d.rating
		 FROM ride_offers ro JOIN drivers d ON ro.driver_id=d.id WHERE ro.ride_id=$1 ORDER BY ro.created_at DESC`,
		rideID,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to get offers"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var offers []map[string]interface{}
	for rows.Next() {
		var id, driverID, offerStatus, createdAt, driverName string
		var price int
		var rating float64
		if err := rows.Scan(&id, &driverID, &price, &offerStatus, &createdAt, &driverName, &rating); err != nil {
			continue
		}
		offers = append(offers, map[string]interface{}{
			"id": id, "driver_id": driverID, "offered_price": price,
			"status": offerStatus, "created_at": createdAt,
			"driver_name": driverName, "driver_rating": rating,
		})
	}
	if offers == nil {
		offers = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"offers": offers})
}

// --- Helpers ---

func calculatePrice(baseFare, perKm, perMin int, distanceKm float64, durationMin int, surge float64) int {
	price := float64(baseFare) + float64(perKm)*distanceKm + float64(perMin)*float64(durationMin)
	price *= surge
	result := int(math.Round(price/50) * 50)
	if result < MinFare {
		return MinFare
	}
	return result
}

func (h *Handler) getSurgeMultiplier(lat, lng float64) float64 {
	return 1.0
}

func (h *Handler) countNearbyDrivers(ctx context.Context, lat, lng float64) int {
	return 5
}

func estimateETA(nearbyDrivers int, vehicleType string) int {
	base := 5
	if vehicleType == "plus" {
		base = 3
	} else if vehicleType == "xl" {
		base = 8
	}
	if nearbyDrivers > 10 {
		base -= 2
	} else if nearbyDrivers < 3 {
		base += 3
	}
	if base < 2 {
		base = 2
	}
	return base
}

func haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const R = 6371.0
	dLat := (lat2 - lat1) * math.Pi / 180
	dLon := (lon2 - lon1) * math.Pi / 180
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180)*math.Cos(lat2*math.Pi/180)*
			math.Sin(dLon/2)*math.Sin(dLon/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return R * c
}

func (h *Handler) broadcastToNearbyDrivers(lat, lng float64, rideID string, req CreateRideRequest, riderPrice int) {
	rideRequest := map[string]interface{}{
		"type": "ride_request",
		"payload": map[string]interface{}{
			"ride_id":      rideID,
			"vehicle_type": req.VehicleType,
			"pickup":       map[string]interface{}{"address": req.PickupAddress, "latitude": req.PickupLat, "longitude": req.PickupLng},
			"dropoff":      map[string]interface{}{"address": req.DropoffAddress, "latitude": req.DropoffLat, "longitude": req.DropoffLng},
			"rider_price":  riderPrice,
			"expires_in":   12,
		},
	}
	msg, _ := json.Marshal(rideRequest)
	h.hub.Broadcast <- msg
}

func (h *Handler) broadcastToNearbyDriversRaw(lat, lng float64, msg []byte) {
	h.hub.Broadcast <- msg
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
