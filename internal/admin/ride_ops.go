package admin

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/safdev758/wasselni-backend/internal/earnings"
	"github.com/safdev758/wasselni-backend/internal/middleware"
)

// AdjustRideFare updates final_price on a ride (admin correction before/after completion).
// PATCH /admin/rides/{id}/fare  { "final_price_dzd": 1200, "notes": "..." }
func (h *Handler) AdjustRideFare(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	adminID := middleware.GetUserID(r.Context())

	var body struct {
		FinalPriceDZD int    `json:"final_price_dzd"`
		Notes         string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if body.FinalPriceDZD < 0 {
		writeError(w, http.StatusBadRequest, "final_price_dzd must be >= 0")
		return
	}

	var status string
	var oldPrice int
	err := h.db.QueryRow(r.Context(),
		`SELECT status, COALESCE(NULLIF(final_price, 0), rider_price) FROM rides WHERE id=$1`,
		rideID,
	).Scan(&status, &oldPrice)
	if err != nil {
		writeError(w, http.StatusNotFound, "ride not found")
		return
	}
	if status == "cancelled" {
		writeError(w, http.StatusConflict, "cannot adjust fare on cancelled ride")
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer tx.Rollback(r.Context())

	_, err = tx.Exec(r.Context(),
		`UPDATE rides SET final_price=$2, updated_at=NOW() WHERE id=$1`,
		rideID, body.FinalPriceDZD,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update fare")
		return
	}

	_, err = tx.Exec(r.Context(),
		`INSERT INTO ride_admin_actions (ride_id, admin_id, action_type, amount_dzd, notes)
		 VALUES ($1, $2, 'fare_adjust', $3, $4)`,
		rideID, adminID, body.FinalPriceDZD, body.Notes,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to log action")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit")
		return
	}

	h.LogAudit(r.Context(), adminID, "Adjust Ride Fare", "ride", rideID, "medium", "success")
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":          "updated",
		"ride_id":         rideID,
		"previous_price":  oldPrice,
		"final_price_dzd": body.FinalPriceDZD,
		"note":            "Wallet settlement is unchanged; use refund if rider was already charged.",
	})
}

// RefundRide credits the rider wallet and reverses driver net earning when applicable.
// POST /admin/rides/{id}/refund  { "amount_dzd": 0, "notes": "..." }
// amount_dzd 0 = full final_price refund.
func (h *Handler) RefundRide(w http.ResponseWriter, r *http.Request) {
	rideID := chi.URLParam(r, "id")
	adminID := middleware.GetUserID(r.Context())

	var body struct {
		AmountDZD int    `json:"amount_dzd"`
		Notes     string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}

	var riderID string
	var driverID *string
	var status, paymentMethod, paymentStatus string
	var finalPrice int
	err := h.db.QueryRow(r.Context(),
		`SELECT rider_id, driver_id, status, payment_method, payment_status,
		        COALESCE(NULLIF(final_price, 0), rider_price)
		 FROM rides WHERE id=$1`, rideID,
	).Scan(&riderID, &driverID, &status, &paymentMethod, &paymentStatus, &finalPrice)
	if err != nil {
		writeError(w, http.StatusNotFound, "ride not found")
		return
	}
	if status != "completed" {
		writeError(w, http.StatusConflict, "only completed rides can be refunded")
		return
	}
	if paymentStatus == "refunded" {
		writeError(w, http.StatusConflict, "ride already refunded")
		return
	}

	refundAmt := body.AmountDZD
	if refundAmt <= 0 {
		refundAmt = finalPrice
	}
	if refundAmt <= 0 {
		writeError(w, http.StatusBadRequest, "nothing to refund")
		return
	}
	if refundAmt > finalPrice {
		writeError(w, http.StatusBadRequest, "refund cannot exceed ride fare")
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer tx.Rollback(r.Context())

	meta, _ := json.Marshal(map[string]string{
		"ride_id": rideID, "kind": "admin_refund", "admin_id": adminID,
	})
	_, err = tx.Exec(r.Context(),
		`INSERT INTO wallet_transactions (user_id, amount_dzd, type, description, reference, status, metadata)
		 VALUES ($1, $2, 'credit', $3, $4, 'completed', $5)`,
		riderID, refundAmt,
		fmt.Sprintf("Admin refund %d DZD — %s", refundAmt, body.Notes),
		rideID, meta,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to credit rider wallet")
		return
	}

	if driverID != nil && *driverID != "" {
		earnH := earnings.NewHandler(h.db)
		pct, _ := earnH.CommissionPct(r.Context())
		net := int(float64(refundAmt) * (1 - pct/100))
		if net > 0 {
			_, _ = tx.Exec(r.Context(),
				`UPDATE drivers SET wallet_balance = GREATEST(0, wallet_balance - $2), updated_at=NOW() WHERE id=$1`,
				*driverID, net,
			)
			_, _ = tx.Exec(r.Context(),
				`INSERT INTO driver_earnings_ledger (driver_id, ride_id, amount_dzd, type, description)
				 VALUES ($1, $2, $3, 'adjustment', $4)`,
				*driverID, rideID, -net,
				fmt.Sprintf("Refund reversal (ride %s)", rideID[:8]),
			)
		}
	}

	_, err = tx.Exec(r.Context(),
		`UPDATE rides SET payment_status='refunded', updated_at=NOW() WHERE id=$1`,
		rideID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update ride")
		return
	}

	_, err = tx.Exec(r.Context(),
		`INSERT INTO ride_admin_actions (ride_id, admin_id, action_type, amount_dzd, notes)
		 VALUES ($1, $2, 'refund', $3, $4)`,
		rideID, adminID, refundAmt, body.Notes,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to log action")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit")
		return
	}

	h.LogAudit(r.Context(), adminID, "Refund Ride", "ride", rideID, "high", "success")
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":           "refunded",
		"ride_id":          rideID,
		"refund_amount_dzd": refundAmt,
		"rider_id":         riderID,
		"payment_method":   paymentMethod,
	})
}
