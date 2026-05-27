package admin

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

func csvAttachment(w http.ResponseWriter, filename string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
}

// ExportRidesCSV GET /admin/rides/export
func (h *Handler) ExportRidesCSV(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	query := `
		SELECT r.id, r.status, r.payment_method, r.payment_status,
		       COALESCE(NULLIF(r.final_price, 0), r.rider_price),
		       u.name, COALESCE(d.name, ''), r.pickup_address, r.dropoff_address, r.created_at
		 FROM rides r
		 LEFT JOIN users u ON u.id = r.rider_id
		 LEFT JOIN drivers d ON d.id = r.driver_id`
	var args []interface{}
	if status == "active" {
		query += ` WHERE r.status IN ('searching','accepted','in_progress')`
	} else if status != "" {
		query += ` WHERE r.status=$1`
		args = append(args, status)
	}
	query += ` ORDER BY r.created_at DESC LIMIT 5000`

	rows, err := h.db.Query(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export failed")
		return
	}
	defer rows.Close()

	csvAttachment(w, "rides-export.csv")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "status", "payment_method", "payment_status", "fare_dzd", "rider", "driver", "pickup", "dropoff", "created_at"})
	for rows.Next() {
		var id, st, pm, ps, rider, driver, pickup, dropoff string
		var fare int
		var created time.Time
		if err := rows.Scan(&id, &st, &pm, &ps, &fare, &rider, &driver, &pickup, &dropoff, &created); err != nil {
			continue
		}
		_ = cw.Write([]string{
			id, st, pm, ps, strconv.Itoa(fare), rider, driver, pickup, dropoff,
			created.Format(time.RFC3339),
		})
	}
	cw.Flush()
}

// ExportDriversCSV GET /admin/drivers/export
func (h *Handler) ExportDriversCSV(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.Query(r.Context(),
		`SELECT d.id, d.name, d.phone, d.status, d.is_online, d.is_verified, d.rating, d.total_rides,
		        d.wallet_balance, COALESCE(v.plate, ''), d.created_at
		 FROM drivers d
		 LEFT JOIN vehicles v ON d.vehicle_id = v.id
		 ORDER BY d.created_at DESC LIMIT 5000`,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export failed")
		return
	}
	defer rows.Close()

	csvAttachment(w, "drivers-export.csv")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "name", "phone", "status", "online", "verified", "rating", "total_rides", "wallet_balance_dzd", "plate", "created_at"})
	for rows.Next() {
		var id, name, phone, status, plate string
		var online, verified bool
		var rating float64
		var totalRides, walletBal int
		var created time.Time
		if err := rows.Scan(&id, &name, &phone, &status, &online, &verified, &rating, &totalRides, &walletBal, &plate, &created); err != nil {
			continue
		}
		_ = cw.Write([]string{
			id, name, phone, status,
			strconv.FormatBool(online), strconv.FormatBool(verified),
			fmt.Sprintf("%.2f", rating), strconv.Itoa(totalRides), strconv.Itoa(walletBal),
			plate, created.Format(time.RFC3339),
		})
	}
	cw.Flush()
}

// ExportSafetyIncidentsCSV GET /admin/safety/incidents/export
func (h *Handler) ExportSafetyIncidentsCSV(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	query := `
		SELECT si.id, si.ride_id, si.incident_type, si.severity, si.reason_code, si.status, si.source,
		       si.reporter_type, si.reporter_id, COALESCE(r.driver_id::text, ''), si.created_at
		 FROM safety_incidents si
		 LEFT JOIN rides r ON r.id = si.ride_id`
	var args []interface{}
	if status != "" {
		query += ` WHERE si.status=$1`
		args = append(args, status)
	}
	query += ` ORDER BY si.created_at DESC LIMIT 5000`

	rows, err := h.db.Query(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export failed")
		return
	}
	defer rows.Close()

	csvAttachment(w, "safety-incidents-export.csv")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "ride_id", "type", "severity", "reason", "status", "source", "reporter_type", "reporter_id", "driver_id", "created_at"})
	for rows.Next() {
		var id, rideID, iType, sev, reason, st, source, rType, rID, driverID string
		var created time.Time
		if err := rows.Scan(&id, &rideID, &iType, &sev, &reason, &st, &source, &rType, &rID, &driverID, &created); err != nil {
			continue
		}
		_ = cw.Write([]string{
			id, rideID, iType, sev, reason, st, source, rType, rID, driverID,
			created.Format(time.RFC3339),
		})
	}
	cw.Flush()
}
