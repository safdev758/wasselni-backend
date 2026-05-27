package ride

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/earnings"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	"github.com/safdev758/wasselni-backend/internal/wallet"
	"github.com/safdev758/wasselni-backend/internal/pricing"
	"github.com/safdev758/wasselni-backend/internal/realtime"
	"github.com/safdev758/wasselni-backend/internal/routing"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

type Handler struct {
	db     *pgxpool.Pool
	hub    *ws.Hub
	router *routing.Client
}

func NewHandler(db *pgxpool.Pool, hub *ws.Hub, router *routing.Client) *Handler {
	return &Handler{db: db, hub: hub, router: router}
}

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
	Description   string `json:"description"`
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
	WomenOnly      bool    `json:"women_only"`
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

	// Try ORS first for accurate distance + duration + polyline.
	// Fall back to haversine if ORS errors (rate limits, network).
	var (
		distanceKm  float64
		durationMin int
		polyline    string
		bbox        [4]float64
		provider    = "fallback"
	)
	if h.router != nil {
		if rt, err := h.router.RouteWithFallback(r.Context(), req.Pickup.Latitude, req.Pickup.Longitude, req.Dropoff.Latitude, req.Dropoff.Longitude); err == nil {
			distanceKm = rt.DistanceKm
			durationMin = rt.DurationMin
			polyline = rt.Polyline
			bbox = rt.BBox
			provider = rt.Provider
		} else {
			slog.Warn("ors estimate failed, falling back", "error", err)
		}
	}
	if distanceKm == 0 {
		distanceKm = haversine(req.Pickup.Latitude, req.Pickup.Longitude, req.Dropoff.Latitude, req.Dropoff.Longitude)
		durationMin = int(distanceKm * 2.5)
		if durationMin < 5 {
			durationMin = 5
		}
	}
	if distanceKm > pricing.MaxEstimateDistanceKm {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"error":           "trip_too_long",
			"message":         fmt.Sprintf("Trips longer than %.0f km are not supported yet", pricing.MaxEstimateDistanceKm),
			"distance_km":     math.Round(distanceKm*10) / 10,
			"max_distance_km": pricing.MaxEstimateDistanceKm,
		})
		return
	}

	// Resolve wilaya + canonical addresses via ORS Pelias reverse-geocode.
	// Falls back to coarse lat/lng → wilaya bbox if the geocoder errors.
	wilayaCode, pickupAddr, dropoffAddr := h.resolveWilayaAndAddresses(
		r.Context(),
		req.Pickup.Latitude, req.Pickup.Longitude, req.Pickup.Address,
		req.Dropoff.Latitude, req.Dropoff.Longitude, req.Dropoff.Address,
	)
	now := time.Now()
	traffic := pricing.TrafficFactor(distanceKm, durationMin)

	economy := pricing.Calculate(pricing.FareInputs{
		Vehicle: pricing.Economy, DistanceKm: distanceKm, DurationMin: durationMin,
		WilayaCode: wilayaCode, When: now, TrafficFactor: traffic,
	})
	plus := pricing.Calculate(pricing.FareInputs{
		Vehicle: pricing.Plus, DistanceKm: distanceKm, DurationMin: durationMin,
		WilayaCode: wilayaCode, When: now, TrafficFactor: traffic,
	})
	xl := pricing.Calculate(pricing.FareInputs{
		Vehicle: pricing.XL, DistanceKm: distanceKm, DurationMin: durationMin,
		WilayaCode: wilayaCode, When: now, TrafficFactor: traffic,
	})

	nearbyCount := h.countNearbyDrivers(r.Context(), req.Pickup.Latitude, req.Pickup.Longitude)

	fares := map[pricing.VehicleType]pricing.FareBreakdown{
		pricing.Economy: economy,
		pricing.Plus:    plus,
		pricing.XL:      xl,
	}
	options := make([]RideOption, 0, len(pricing.VehicleCatalog))
	for _, tier := range pricing.VehicleCatalog {
		fare := fares[tier.ID]
		options = append(options, RideOption{
			ID:            string(tier.ID),
			Name:          tier.Name,
			Description:   tier.Description,
			Seats:         tier.Seats,
			ETAMinutes:    estimateETA(nearbyCount, string(tier.ID)),
			Price:         fare.Total,
			OriginalPrice: fare.OriginalPrice,
		})
	}

	wilaya := pricing.LookupWilaya(wilayaCode)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"options":          options,
		"distance_km":      math.Round(distanceKm*10) / 10,
		"duration_minutes": durationMin,
		"surge_multiplier": economy.Surge,
		"traffic_factor":   traffic,
		"pickup": map[string]interface{}{
			"latitude":  req.Pickup.Latitude,
			"longitude": req.Pickup.Longitude,
			"address":   pickupAddr,
		},
		"dropoff": map[string]interface{}{
			"latitude":  req.Dropoff.Latitude,
			"longitude": req.Dropoff.Longitude,
			"address":   dropoffAddr,
		},
		"wilaya": map[string]interface{}{
			"code":       wilaya.Code,
			"name_en":    wilaya.NameEN,
			"name_ar":    wilaya.NameAR,
			"multiplier": wilaya.Multiplier,
		},
		"route": map[string]interface{}{
			"polyline": polyline,
			"bbox":     bbox,
			"provider": provider,
		},
		"breakdown": map[string]interface{}{
			"economy": economy,
			"plus":    plus,
			"xl":      xl,
		},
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
	// Normalize wallet alias from mobile clients
	if req.PaymentMethod == "wallet" || req.PaymentMethod == "card" {
		req.PaymentMethod = "wallet"
	}

	if req.WomenOnly {
		if err := riderCanBookWomenOnly(r.Context(), h.db, riderID); err != nil {
			if writeGenderHTTPError(w, err) {
				return
			}
			http.Error(w, `{"error":"failed to validate rider"}`, http.StatusInternalServerError)
			return
		}
	}

	// Route via ORS for accurate distance/duration/polyline.
	var (
		distanceKm  float64
		durationMin int
		polyline    string
		bbox        [4]float64
	)
	if h.router != nil {
		if rt, err := h.router.RouteWithFallback(r.Context(), req.PickupLat, req.PickupLng, req.DropoffLat, req.DropoffLng); err == nil {
			distanceKm = rt.DistanceKm
			durationMin = rt.DurationMin
			polyline = rt.Polyline
			bbox = rt.BBox
		} else {
			slog.Warn("ors create failed, falling back", "error", err)
		}
	}
	if distanceKm == 0 {
		distanceKm = haversine(req.PickupLat, req.PickupLng, req.DropoffLat, req.DropoffLng)
		durationMin = int(distanceKm * 2.5)
		if durationMin < 5 {
			durationMin = 5
		}
	}
	if distanceKm > pricing.MaxEstimateDistanceKm {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"error":           "trip_too_long",
			"message":         fmt.Sprintf("Trips longer than %.0f km are not supported yet", pricing.MaxEstimateDistanceKm),
			"distance_km":     math.Round(distanceKm*10) / 10,
			"max_distance_km": pricing.MaxEstimateDistanceKm,
		})
		return
	}

	wilayaCode, pickupAddr, dropoffAddr := h.resolveWilayaAndAddresses(
		r.Context(),
		req.PickupLat, req.PickupLng, req.PickupAddress,
		req.DropoffLat, req.DropoffLng, req.DropoffAddress,
	)
	// Persist whichever address we now have (geocoded if it was missing).
	req.PickupAddress = pickupAddr
	req.DropoffAddress = dropoffAddr
	traffic := pricing.TrafficFactor(distanceKm, durationMin)
	veh := pricing.VehicleType(req.VehicleType)
	if veh != pricing.Plus && veh != pricing.XL {
		veh = pricing.Economy
	}
	fare := pricing.Calculate(pricing.FareInputs{
		Vehicle: veh, DistanceKm: distanceKm, DurationMin: durationMin,
		WilayaCode: wilayaCode, When: time.Now(), TrafficFactor: traffic,
	})
	suggestedPrice := fare.Total

	riderPrice := req.RiderPrice
	if riderPrice <= 0 {
		riderPrice = suggestedPrice
	}

	if req.PaymentMethod == "wallet" {
		tx, err := h.db.Begin(r.Context())
		if err != nil {
			http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
			return
		}
		bal, err := wallet.RiderBalance(r.Context(), tx, riderID)
		tx.Rollback(r.Context())
		if err != nil {
			http.Error(w, `{"error":"failed to check wallet"}`, http.StatusInternalServerError)
			return
		}
		if bal < riderPrice {
			writeJSON(w, http.StatusPaymentRequired, map[string]interface{}{
				"error":            "insufficient wallet balance",
				"balance_dzd":      bal,
				"required_dzd":     riderPrice,
			})
			return
		}
	}

	var rideID string
	err := h.db.QueryRow(r.Context(),
		`INSERT INTO rides (rider_id, status, vehicle_type, pickup_address, pickup_lat, pickup_lng, dropoff_address, dropoff_lat, dropoff_lng, distance_km, duration_minutes, suggested_price, rider_price, payment_method, wilaya_code, surge_multiplier, traffic_factor, women_only)
		 VALUES ($1, 'searching', $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17) RETURNING id`,
		riderID, string(veh), req.PickupAddress, req.PickupLat, req.PickupLng,
		req.DropoffAddress, req.DropoffLat, req.DropoffLng,
		distanceKm, durationMin, suggestedPrice, riderPrice, req.PaymentMethod,
		wilayaCode, fare.Surge, traffic, req.WomenOnly,
	).Scan(&rideID)
	if err != nil {
		slog.Error("create ride", "error", err)
		http.Error(w, `{"error":"failed to create ride"}`, http.StatusInternalServerError)
		return
	}

	if polyline != "" {
		bboxJSON, _ := json.Marshal(bbox)
		_, _ = h.db.Exec(r.Context(),
			`INSERT INTO ride_routes (ride_id, distance_km, duration_minutes, polyline, bbox, provider) VALUES ($1,$2,$3,$4,$5,'ors')
			 ON CONFLICT (ride_id) DO UPDATE SET polyline=EXCLUDED.polyline, bbox=EXCLUDED.bbox`,
			rideID, distanceKm, durationMin, polyline, string(bboxJSON),
		)
	}

	h.broadcastToNearbyDriversWithRoute(req.PickupLat, req.PickupLng, rideID, req, riderPrice, distanceKm, durationMin, polyline, bbox)

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"ride_id":          rideID,
		"status":           "searching",
		"suggested_price":  suggestedPrice,
		"rider_price":      riderPrice,
		"distance_km":      math.Round(distanceKm*10) / 10,
		"duration_minutes": durationMin,
		"route": map[string]interface{}{
			"polyline": polyline,
			"bbox":     bbox,
		},
	})
}

func (h *Handler) AcceptRide(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())
	rideID := chi.URLParam(r, "id")

	var womenOnly bool
	_ = h.db.QueryRow(r.Context(), `SELECT women_only FROM rides WHERE id=$1`, rideID).Scan(&womenOnly)
	if err := driverEligibleForWomenOnly(r.Context(), h.db, driverID, womenOnly); err != nil {
		if writeGenderHTTPError(w, err) {
			return
		}
		http.Error(w, `{"error":"failed to validate driver"}`, http.StatusInternalServerError)
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(r.Context())

	// Atomically update and check status in one query to prevent race condition
	var riderID string
	var riderPrice int
	err = tx.QueryRow(r.Context(),
		`UPDATE rides 
		 SET driver_id=$2, status='accepted', final_price=rider_price,
		     started_at=COALESCE(started_at, NOW()), updated_at=NOW() 
		 WHERE id=$1 AND status='searching'
		 RETURNING rider_id, rider_price`,
		rideID, driverID,
	).Scan(&riderID, &riderPrice)
	
	if err != nil {
		if err.Error() == "no rows in result set" {
			http.Error(w, `{"error":"ride no longer available"}`, http.StatusConflict)
		} else {
			http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
		}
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
		"type": realtime.EventDriverAssigned,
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

	var womenOnly bool
	_ = h.db.QueryRow(r.Context(), `SELECT women_only FROM rides WHERE id=$1`, rideID).Scan(&womenOnly)
	if err := driverEligibleForWomenOnly(r.Context(), h.db, driverID, womenOnly); err != nil {
		if writeGenderHTTPError(w, err) {
			return
		}
		http.Error(w, `{"error":"failed to validate driver"}`, http.StatusInternalServerError)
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
		"type": realtime.EventPriceCounter,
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
	callerID := middleware.GetUserID(r.Context())

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(r.Context())

	// Verify ride is still available and caller is the rider
	var rideStatus, riderID string
	err = tx.QueryRow(r.Context(),
		`SELECT status, rider_id FROM rides WHERE id=$1 FOR UPDATE`, rideID,
	).Scan(&rideStatus, &riderID)
	if err != nil {
		http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
		return
	}

	if rideStatus != "searching" {
		http.Error(w, `{"error":"ride no longer available"}`, http.StatusConflict)
		return
	}

	if callerID != riderID {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusForbidden)
		return
	}

	var womenOnly bool
	_ = tx.QueryRow(r.Context(), `SELECT women_only FROM rides WHERE id=$1`, rideID).Scan(&womenOnly)

	// Get offer details
	var driverID string
	var offeredPrice int
	err = tx.QueryRow(r.Context(),
		`SELECT driver_id, offered_price FROM ride_offers WHERE id=$1 AND ride_id=$2 AND status='pending'`,
		offerID, rideID,
	).Scan(&driverID, &offeredPrice)
	if err != nil {
		http.Error(w, `{"error":"offer not found"}`, http.StatusNotFound)
		return
	}

	if err := driverEligibleForWomenOnly(r.Context(), h.db, driverID, womenOnly); err != nil {
		if writeGenderHTTPError(w, err) {
			return
		}
		http.Error(w, `{"error":"failed to validate driver"}`, http.StatusInternalServerError)
		return
	}

	// Update offer status
	_, err = tx.Exec(r.Context(), `UPDATE ride_offers SET status='accepted' WHERE id=$1`, offerID)
	if err != nil {
		http.Error(w, `{"error":"failed to accept offer"}`, http.StatusInternalServerError)
		return
	}

	// Reject other offers
	_, err = tx.Exec(r.Context(), `UPDATE ride_offers SET status='rejected' WHERE ride_id=$1 AND id!=$2`, rideID, offerID)
	if err != nil {
		http.Error(w, `{"error":"failed to reject other offers"}`, http.StatusInternalServerError)
		return
	}

	// Update ride
	_, err = tx.Exec(r.Context(),
		`UPDATE rides SET driver_id=$2, status='accepted', final_price=$3, updated_at=NOW() WHERE id=$1`,
		rideID, driverID, offeredPrice,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to update ride"}`, http.StatusInternalServerError)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		http.Error(w, `{"error":"failed to commit"}`, http.StatusInternalServerError)
		return
	}

	acceptMsg := map[string]interface{}{
		"type": realtime.EventOfferAccepted,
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
		"type": realtime.EventPriceUpdate,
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
			"type": realtime.EventRideCancelled,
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
	driverID := middleware.GetUserID(r.Context())

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(r.Context())

	var riderID, paymentMethod string
	var finalPrice int
	err = tx.QueryRow(r.Context(),
		`UPDATE rides SET status='completed', completed_at=NOW(), updated_at=NOW() 
		 WHERE id=$1 AND status IN ('accepted','in_progress') AND driver_id=$2
		 RETURNING rider_id, COALESCE(NULLIF(final_price, 0), rider_price), payment_method`,
		rideID, driverID,
	).Scan(&riderID, &finalPrice, &paymentMethod)
	if err != nil {
		http.Error(w, `{"error":"ride not found or already completed"}`, http.StatusNotFound)
		return
	}

	settlement, err := wallet.SettleRideFare(r.Context(), tx, riderID, rideID, finalPrice, paymentMethod)
	if err != nil {
		http.Error(w, `{"error":"`+err.Error()+`"}`, http.StatusPaymentRequired)
		return
	}

	earnH := earnings.NewHandler(h.db)
	if err := earnH.CreditDriverForRide(r.Context(), tx, driverID, rideID, finalPrice); err != nil {
		slog.Error("credit driver earning", "error", err)
		http.Error(w, `{"error":"failed to credit driver earnings"}`, http.StatusInternalServerError)
		return
	}

	_, err = tx.Exec(r.Context(), `UPDATE users SET total_rides=total_rides+1 WHERE id=$1`, riderID)
	if err != nil {
		http.Error(w, `{"error":"failed to update rider stats"}`, http.StatusInternalServerError)
		return
	}

	_, err = tx.Exec(r.Context(), `UPDATE drivers SET total_rides=total_rides+1 WHERE id=$1`, driverID)
	if err != nil {
		http.Error(w, `{"error":"failed to update driver stats"}`, http.StatusInternalServerError)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		http.Error(w, `{"error":"failed to commit"}`, http.StatusInternalServerError)
		return
	}

	paymentPayload := map[string]interface{}{
		"ride_id":        rideID,
		"amount_dzd":     finalPrice,
		"payment_method": settlement.PaymentMethod,
		"paid":           settlement.Paid,
		"message":        settlement.Message,
	}

	payMsg, _ := json.Marshal(map[string]interface{}{
		"type":    realtime.EventRidePaymentReceived,
		"payload": paymentPayload,
	})
	h.hub.SendToUser("driver", driverID, payMsg)

	// In-app notification envelope for driver push/WS clients
	notifMsg, _ := json.Marshal(map[string]interface{}{
		"type": "notification",
		"payload": map[string]interface{}{
			"notification_type": "ride_payment",
			"title":             "Payment received",
			"body": func() string {
				if settlement.PaymentMethod == "wallet" {
					return fmt.Sprintf("Rider paid %d DZD via wallet", finalPrice)
				}
				return fmt.Sprintf("Cash trip: collect %d DZD from rider", finalPrice)
			}(),
			"ride_id":        rideID,
			"amount_dzd":     finalPrice,
			"payment_method": settlement.PaymentMethod,
		},
	})
	h.hub.SendToUser("driver", driverID, notifMsg)

	completeMsg := map[string]interface{}{
		"type": realtime.EventRideCompleted,
		"payload": map[string]interface{}{
			"ride_id":        rideID,
			"amount_dzd":     finalPrice,
			"payment_method": settlement.PaymentMethod,
			"paid":           settlement.Paid,
		},
	}
	msg, _ := json.Marshal(completeMsg)
	h.hub.SendToUser("rider", riderID, msg)
	h.hub.SendToUser("driver", driverID, msg)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":     "completed",
		"settlement": settlement,
	})
}

func (h *Handler) GetRide(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")

	var ride map[string]interface{}
	var id, status, vehicleType, pickupAddr, dropoffAddr, paymentMethod, cancelReason string
	var riderID string
	var driverID *string
	var pickupLat, pickupLng, dropoffLat, dropoffLng, distanceKm float64
	var durationMin, suggestedPrice, riderPrice, finalPrice int

	var riderName, driverName, paymentStatus string
	var createdAt, completedAt *time.Time
	err := h.db.QueryRow(r.Context(),
		`SELECT r.id, r.rider_id, r.driver_id, r.status, r.vehicle_type, r.pickup_address, r.pickup_lat, r.pickup_lng,
		        r.dropoff_address, r.dropoff_lat, r.dropoff_lng, r.distance_km, r.duration_minutes,
		        r.suggested_price, r.rider_price, r.final_price, r.payment_method, r.payment_status, r.cancel_reason,
		        r.created_at, r.completed_at,
		        COALESCE(u.name, ''), COALESCE(d.name, '')
		 FROM rides r
		 LEFT JOIN users u ON u.id = r.rider_id
		 LEFT JOIN drivers d ON d.id = r.driver_id
		 WHERE r.id=$1`, rideID,
	).Scan(&id, &riderID, &driverID, &status, &vehicleType, &pickupAddr, &pickupLat, &pickupLng,
		&dropoffAddr, &dropoffLat, &dropoffLng, &distanceKm, &durationMin,
		&suggestedPrice, &riderPrice, &finalPrice, &paymentMethod, &paymentStatus, &cancelReason,
		&createdAt, &completedAt, &riderName, &driverName,
	)
	if err != nil {
		http.Error(w, `{"error":"ride not found"}`, http.StatusNotFound)
		return
	}

	ride = map[string]interface{}{
		"id": id, "rider_id": riderID, "driver_id": driverID,
		"rider_name": riderName, "driver_name": driverName,
		"status": status, "vehicle_type": vehicleType,
		"pickup_address": pickupAddr, "dropoff_address": dropoffAddr,
		"pickup":      map[string]interface{}{"address": pickupAddr, "latitude": pickupLat, "longitude": pickupLng},
		"dropoff":     map[string]interface{}{"address": dropoffAddr, "latitude": dropoffLat, "longitude": dropoffLng},
		"distance_km": distanceKm, "duration_minutes": durationMin,
		"duration_min": durationMin,
		"suggested_price": suggestedPrice, "rider_price": riderPrice, "final_price": finalPrice,
		"payment_method": paymentMethod, "payment_status": paymentStatus,
		"cancel_reason": cancelReason,
		"created_at": createdAt, "completed_at": completedAt,
	}

	writeJSON(w, http.StatusOK, ride)
}

// History returns completed/cancelled rides for the authenticated rider, paginated.
func (h *Handler) History(w http.ResponseWriter, r *http.Request) {
	riderID := middleware.GetUserID(r.Context())
	q := r.URL.Query()
	limit := 20
	offset := 0
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}

	rows, err := h.db.Query(r.Context(),
		`SELECT id, driver_id, status, vehicle_type,
		        pickup_address, dropoff_address,
		        rider_price, final_price, distance_km, duration_minutes, created_at
		 FROM rides
		 WHERE rider_id = $1 AND status IN ('completed','cancelled')
		 ORDER BY created_at DESC
		 LIMIT $2 OFFSET $3`,
		riderID, limit, offset,
	)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "query failed"})
		return
	}
	defer rows.Close()

	type rideRow struct {
		ID              string    `json:"id"`
		DriverID        *string   `json:"driver_id"`
		Status          string    `json:"status"`
		VehicleType     string    `json:"vehicle_type"`
		PickupAddress   string    `json:"pickup_address"`
		DropoffAddress  string    `json:"dropoff_address"`
		RiderPrice      int       `json:"rider_price"`
		FinalPrice      *int      `json:"final_price"`
		DistanceKm      float64   `json:"distance_km"`
		DurationMinutes int       `json:"duration_minutes"`
		CreatedAt       time.Time `json:"created_at"`
	}

	var rides []rideRow
	for rows.Next() {
		var row rideRow
		if err := rows.Scan(
			&row.ID, &row.DriverID, &row.Status, &row.VehicleType,
			&row.PickupAddress, &row.DropoffAddress,
			&row.RiderPrice, &row.FinalPrice,
			&row.DistanceKm, &row.DurationMinutes, &row.CreatedAt,
		); err != nil {
			continue
		}
		rides = append(rides, row)
	}
	if rides == nil {
		rides = []rideRow{}
	}

	var total int
	_ = h.db.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM rides WHERE rider_id=$1 AND status IN ('completed','cancelled')`, riderID,
	).Scan(&total)

	writeJSON(w, http.StatusOK, map[string]interface{}{"rides": rides, "total": total})
}

func (h *Handler) ListRides(w http.ResponseWriter, r *http.Request) {
	statusFilter := r.URL.Query().Get("status")
	query := `
		SELECT r.id, r.rider_id, r.driver_id, r.status, r.vehicle_type,
		       r.pickup_address, r.dropoff_address, r.pickup_lat, r.pickup_lng,
		       r.final_price, r.distance_km, r.duration_minutes, r.created_at,
		       COALESCE(u.name, 'Rider'), COALESCE(d.name, 'Unassigned')
		 FROM rides r
		 LEFT JOIN users u ON u.id = r.rider_id
		 LEFT JOIN drivers d ON d.id = r.driver_id`
	var args []interface{}
	if statusFilter == "active" {
		query += ` WHERE r.status IN ('searching','accepted','in_progress')`
	} else if statusFilter != "" {
		query += ` WHERE r.status=$1`
		args = append(args, statusFilter)
	}
	query += ` ORDER BY r.created_at DESC LIMIT 100`

	rows, err := h.db.Query(r.Context(), query, args...)
	if err != nil {
		http.Error(w, `{"error":"failed to list rides"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var rides []map[string]interface{}
	for rows.Next() {
		var id, riderID, status, vType, pickup, dropoff, createdAt, riderName, driverName string
		var driverID *string
		var pickupLat, pickupLng float64
		var price int
		var dist float64
		var dur int
		if err := rows.Scan(&id, &riderID, &driverID, &status, &vType, &pickup, &dropoff,
			&pickupLat, &pickupLng, &price, &dist, &dur, &createdAt, &riderName, &driverName); err != nil {
			continue
		}
		rides = append(rides, map[string]interface{}{
			"id": id, "rider_id": riderID, "driver_id": driverID,
			"rider_name": riderName, "driver_name": driverName,
			"status": status, "vehicle_type": vType,
			"pickup_address": pickup, "dropoff_address": dropoff,
			"pickup_lat": pickupLat, "pickup_lng": pickupLng,
			"final_price": price, "distance_km": dist, "duration_minutes": dur,
			"created_at": createdAt,
		})
	}
	if rides == nil {
		rides = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"rides": rides, "total": len(rides)})
}

// AdminListGPSTracks returns recent GPS points for a ride (admin).
func (h *Handler) AdminListGPSTracks(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	rows, err := h.db.Query(r.Context(),
		`SELECT sender_type, lat, lng, speed_kmh, recorded_at
		 FROM ride_gps_tracks WHERE ride_id=$1 ORDER BY recorded_at DESC LIMIT 500`,
		rideID,
	)
	if err != nil {
		http.Error(w, `{"error":"query failed"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	type pt struct {
		SenderType string    `json:"sender_type"`
		Lat        float64   `json:"lat"`
		Lng        float64   `json:"lng"`
		SpeedKmh   float64   `json:"speed_kmh"`
		RecordedAt time.Time `json:"recorded_at"`
	}
	var points []pt
	for rows.Next() {
		var p pt
		if err := rows.Scan(&p.SenderType, &p.Lat, &p.Lng, &p.SpeedKmh, &p.RecordedAt); err != nil {
			continue
		}
		points = append(points, p)
	}
	if points == nil {
		points = []pt{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"points": points, "total": len(points)})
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

// resolveWilayaAndAddresses determines the wilaya code (1..58) and the
// human-readable pickup/dropoff addresses for a ride.
//
// Strategy:
//  1. If both addresses are already provided by the client (it called
//     /locations/search before submitting), trust them.
//  2. Otherwise call ORS Pelias `/geocode/reverse` for the missing side(s)
//     and use Pelias's `region` field as the wilaya hint.
//  3. Fall back to the coarse coordinate-based lookup if the geocoder
//     errors (rate limits, network, etc.) so the booking flow never blocks.
func (h *Handler) resolveWilayaAndAddresses(
	ctx context.Context,
	pLat, pLng float64, pAddr string,
	dLat, dLng float64, dAddr string,
) (int, string, string) {
	wilayaCode := 0
	pickupAddr := pAddr
	dropoffAddr := dAddr

	if h.router != nil {
		if rev, err := h.router.ReverseGeocode(ctx, pLat, pLng); err == nil {
			if pickupAddr == "" {
				pickupAddr = rev.Label
			}
			if code := pricing.CodeFromName(rev.Region); code != 0 {
				wilayaCode = code
			}
		} else {
			slog.Warn("ors reverse-geocode pickup failed", "error", err)
		}

		if dropoffAddr == "" {
			if rev, err := h.router.ReverseGeocode(ctx, dLat, dLng); err == nil {
				dropoffAddr = rev.Label
			} else {
				slog.Warn("ors reverse-geocode dropoff failed", "error", err)
			}
		}
	}

	if wilayaCode == 0 {
		wilayaCode = wilayaFromLatLng(pLat, pLng)
	}
	if pickupAddr == "" {
		pickupAddr = "Pickup point"
	}
	if dropoffAddr == "" {
		dropoffAddr = "Dropoff point"
	}
	return wilayaCode, pickupAddr, dropoffAddr
}

// wilayaFromLatLng is the coarse coordinate-based fallback used when
// the geocoder is unavailable. Covers the major population centres only.
func wilayaFromLatLng(lat, lng float64) int {
	switch {
	// Algiers metro
	case lat >= 36.55 && lat <= 36.95 && lng >= 2.85 && lng <= 3.40:
		return 16
	// Oran
	case lat >= 35.55 && lat <= 35.85 && lng >= -0.80 && lng <= -0.45:
		return 31
	// Constantine
	case lat >= 36.25 && lat <= 36.45 && lng >= 6.50 && lng <= 6.80:
		return 25
	// Annaba
	case lat >= 36.80 && lat <= 37.05 && lng >= 7.65 && lng <= 7.95:
		return 23
	// Sétif
	case lat >= 36.05 && lat <= 36.30 && lng >= 5.30 && lng <= 5.55:
		return 19
	// Blida
	case lat >= 36.40 && lat <= 36.55 && lng >= 2.75 && lng <= 3.05:
		return 9
	// Tlemcen
	case lat >= 34.80 && lat <= 35.00 && lng >= -1.40 && lng <= -1.20:
		return 13
	// Béjaïa
	case lat >= 36.65 && lat <= 36.85 && lng >= 4.95 && lng <= 5.20:
		return 6
	// Tizi Ouzou
	case lat >= 36.65 && lat <= 36.85 && lng >= 4.00 && lng <= 4.20:
		return 15
	// Ouargla (south)
	case lat >= 31.85 && lat <= 32.05 && lng >= 5.20 && lng <= 5.50:
		return 30
	// Tamanrasset (deep south)
	case lat >= 22.40 && lat <= 23.00 && lng >= 5.30 && lng <= 5.80:
		return 11
	}
	return 16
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
	h.broadcastToNearbyDriversWithRoute(lat, lng, rideID, req, riderPrice, 0, 0, "", [4]float64{})
}

// broadcastToNearbyDriversWithRoute sends a ride_request WS event that
// includes the full route preview (polyline + bbox + distance/duration)
// so the driver app can render the pickup → dropoff path on the radar
// before deciding whether to accept.
func (h *Handler) broadcastToNearbyDriversWithRoute(
	lat, lng float64,
	rideID string,
	req CreateRideRequest,
	riderPrice int,
	distanceKm float64,
	durationMin int,
	polyline string,
	bbox [4]float64,
) {
	rideRequest := map[string]interface{}{
		"type": realtime.EventRideRequest,
		"payload": map[string]interface{}{
			"ride_id":          rideID,
			"vehicle_type":     req.VehicleType,
			"pickup":           map[string]interface{}{"address": req.PickupAddress, "latitude": req.PickupLat, "longitude": req.PickupLng},
			"dropoff":          map[string]interface{}{"address": req.DropoffAddress, "latitude": req.DropoffLat, "longitude": req.DropoffLng},
			"rider_price":      riderPrice,
			"expires_in":       12,
			"distance_km":      distanceKm,
			"duration_minutes": durationMin,
			"women_only":       req.WomenOnly,
			"route": map[string]interface{}{
				"polyline": polyline,
				"bbox":     bbox,
			},
		},
	}
	msg, _ := json.Marshal(rideRequest)
	
	// Query nearby drivers within 5km radius
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	driverSQL := `SELECT id FROM drivers 
		 WHERE is_online = true 
		 AND is_verified = true
		 AND location IS NOT NULL
		 AND ST_DWithin(
			location, 
			ST_SetSRID(ST_MakePoint($1, $2), 4326)::geography, 
			5000
		 )`
	if req.WomenOnly {
		driverSQL += ` AND gender = 'female' AND gender_verified = true`
	}

	rows, err := h.db.Query(ctx, driverSQL, lng, lat)
	if err != nil {
		slog.Warn("failed to query nearby drivers", "error", err)
		// Fallback to broadcast if query fails
		h.hub.Broadcast <- msg
		return
	}
	defer rows.Close()
	
	var nearbyDriverIDs []string
	for rows.Next() {
		var driverID string
		if err := rows.Scan(&driverID); err == nil {
			nearbyDriverIDs = append(nearbyDriverIDs, driverID)
		}
	}
	
	if len(nearbyDriverIDs) == 0 {
		slog.Info("no nearby drivers found", "lat", lat, "lng", lng)
		return
	}
	
	slog.Info("broadcasting to nearby drivers", "count", len(nearbyDriverIDs), "ride_id", rideID)
	h.hub.SendToUsers("driver", nearbyDriverIDs, msg)
}

func (h *Handler) broadcastToNearbyDriversRaw(lat, lng float64, msg []byte) {
	// Query nearby drivers for price updates too
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	
	rows, err := h.db.Query(ctx,
		`SELECT id FROM drivers 
		 WHERE is_online = true 
		 AND is_verified = true
		 AND location IS NOT NULL
		 AND ST_DWithin(
			location, 
			ST_SetSRID(ST_MakePoint($1, $2), 4326)::geography, 
			5000
		 )`,
		lng, lat,
	)
	if err != nil {
		slog.Warn("failed to query nearby drivers for price update", "error", err)
		h.hub.Broadcast <- msg
		return
	}
	defer rows.Close()
	
	var nearbyDriverIDs []string
	for rows.Next() {
		var driverID string
		if err := rows.Scan(&driverID); err == nil {
			nearbyDriverIDs = append(nearbyDriverIDs, driverID)
		}
	}
	
	if len(nearbyDriverIDs) > 0 {
		h.hub.SendToUsers("driver", nearbyDriverIDs, msg)
	}
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
