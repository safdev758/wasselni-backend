// Package earnings manages driver wallet balances and manual payout requests.
//
// Riders fund trips via Chargily Pay (EDAHABIA/CIB) — see internal/wallet.
// Chargily does not expose outbound transfers to drivers; admins mark payouts
// as paid after manual bank transfer (RIB on file).
package earnings

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
)

type Handler struct {
	db *pgxpool.Pool
}

func NewHandler(db *pgxpool.Pool) *Handler {
	return &Handler{db: db}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// CommissionPct loads platform commission (default 25%).
func (h *Handler) CommissionPct(ctx context.Context) (float64, error) {
	var pct float64
	err := h.db.QueryRow(ctx,
		`SELECT commission_pct FROM platform_settings WHERE id=1`,
	).Scan(&pct)
	if err != nil {
		return 25.0, nil
	}
	return pct, nil
}

// CreditDriverForRide adds net fare to driver wallet after a completed ride.
func (h *Handler) CreditDriverForRide(ctx context.Context, tx pgx.Tx, driverID, rideID string, finalPrice int) error {
	if finalPrice <= 0 {
		return nil
	}
	pct, _ := h.CommissionPct(ctx)
	net := int(float64(finalPrice) * (1 - pct/100))
	if net <= 0 {
		return nil
	}

	_, err := tx.Exec(ctx,
		`UPDATE drivers SET wallet_balance = wallet_balance + $2, updated_at = NOW() WHERE id = $1`,
		driverID, net,
	)
	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx,
		`INSERT INTO driver_earnings_ledger (driver_id, ride_id, amount_dzd, type, description)
		 VALUES ($1, $2, $3, 'ride_earning', $4)`,
		driverID, rideID, net,
		fmt.Sprintf("Trip earning (%.0f%% commission applied)", pct),
	)
	return err
}

func (h *Handler) driverBalance(ctx context.Context, driverID string) (balance int, pendingWithdraw int, err error) {
	err = h.db.QueryRow(ctx, `SELECT wallet_balance FROM drivers WHERE id=$1`, driverID).Scan(&balance)
	if err != nil {
		return 0, 0, err
	}
	_ = h.db.QueryRow(ctx,
		`SELECT COALESCE(SUM(amount),0) FROM payouts WHERE driver_id=$1 AND status='pending'`,
		driverID,
	).Scan(&pendingWithdraw)
	return balance, pendingWithdraw, nil
}

// GET /driver/earnings/wallet
func (h *Handler) GetDriverWallet(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())
	bal, pending, err := h.driverBalance(r.Context(), driverID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load balance")
		return
	}
	available := bal - pending
	if available < 0 {
		available = 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"balance_dzd":          bal,
		"pending_withdraw_dzd": pending,
		"available_dzd":        available,
		"payout_note":          "Withdrawals are processed manually to your bank account (RIB). Chargily is used for rider payments only.",
	})
}

type withdrawRequest struct {
	AmountDZD int    `json:"amount_dzd"`
	Method    string `json:"method"` // bank | cash
	Notes     string `json:"notes"`
}

// POST /driver/earnings/withdraw
func (h *Handler) RequestWithdraw(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())

	var req withdrawRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.AmountDZD <= 0 {
		writeErr(w, http.StatusBadRequest, "amount_dzd required")
		return
	}
	if req.Method == "" {
		req.Method = "bank"
	}

	var minPayout int
	_ = h.db.QueryRow(r.Context(), `SELECT min_payout_dzd FROM platform_settings WHERE id=1`).Scan(&minPayout)
	if minPayout <= 0 {
		minPayout = 500
	}
	if req.AmountDZD < minPayout {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("minimum withdrawal is %d DZD", minPayout))
		return
	}

	var rib string
	if err := h.db.QueryRow(r.Context(), `SELECT bank_rib FROM drivers WHERE id=$1`, driverID).Scan(&rib); err != nil {
		writeErr(w, http.StatusInternalServerError, "driver not found")
		return
	}
	if req.Method == "bank" && rib == "" {
		writeErr(w, http.StatusBadRequest, "add your bank RIB in profile before withdrawing")
		return
	}

	bal, pending, err := h.driverBalance(r.Context(), driverID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load balance")
		return
	}
	available := bal - pending
	if req.AmountDZD > available {
		writeErr(w, http.StatusBadRequest, "insufficient available balance")
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer tx.Rollback(r.Context())

	var payoutID string
	err = tx.QueryRow(r.Context(),
		`INSERT INTO payouts (driver_id, amount, method, status, notes, reference)
		 VALUES ($1, $2, $3, 'pending', $4, '')
		 RETURNING id`,
		driverID, req.AmountDZD, req.Method, req.Notes,
	).Scan(&payoutID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to create withdrawal request")
		return
	}

	_, err = tx.Exec(r.Context(),
		`INSERT INTO driver_earnings_ledger (driver_id, payout_id, amount_dzd, type, description)
		 VALUES ($1, $2, $3, 'withdrawal_hold', $4)`,
		driverID, payoutID, 0,
		fmt.Sprintf("Withdrawal request %d DZD (%s)", req.AmountDZD, req.Method),
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to record ledger")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to commit")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"payout_id": payoutID,
		"status":    "pending",
		"message":   "Withdrawal submitted. Admin will transfer funds to your bank account.",
	})
}

// GET /driver/earnings/withdrawals
func (h *Handler) ListDriverWithdrawals(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())
	rows, err := h.db.Query(r.Context(),
		`SELECT id, amount, method, status, notes, payment_reference, requested_at, processed_at
		 FROM payouts WHERE driver_id=$1 ORDER BY requested_at DESC LIMIT 50`,
		driverID,
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "query failed")
		return
	}
	defer rows.Close()

	type row struct {
		ID                string  `json:"id"`
		AmountDZD         int     `json:"amount_dzd"`
		Method            string  `json:"method"`
		Status            string  `json:"status"`
		Notes             string  `json:"notes"`
		PaymentReference  string  `json:"payment_reference"`
		RequestedAt       string  `json:"requested_at"`
		ProcessedAt       *string `json:"processed_at,omitempty"`
	}
	items := []row{}
	for rows.Next() {
		var item row
		var reqAt time.Time
		var procAt *time.Time
		if err := rows.Scan(&item.ID, &item.AmountDZD, &item.Method, &item.Status, &item.Notes,
			&item.PaymentReference, &reqAt, &procAt); err == nil {
			item.RequestedAt = reqAt.Format(time.RFC3339)
			if procAt != nil {
				s := procAt.Format(time.RFC3339)
				item.ProcessedAt = &s
			}
			items = append(items, item)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"withdrawals": items})
}

// --- Admin ---

// GET /admin/payouts/weekly — drivers with pending requests + weekly earnings summary
func (h *Handler) AdminWeeklyPayouts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Pending withdrawal queue
	pendingRows, err := h.db.Query(ctx,
		`SELECT p.id, p.driver_id, d.name, d.phone, d.bank_rib, p.amount, p.method, p.status, p.notes, p.requested_at
		 FROM payouts p
		 JOIN drivers d ON d.id = p.driver_id
		 WHERE p.status = 'pending'
		 ORDER BY p.requested_at ASC`,
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "query failed")
		return
	}
	defer pendingRows.Close()

	type pendingItem struct {
		ID          string `json:"id"`
		DriverID    string `json:"driver_id"`
		DriverName  string `json:"driver_name"`
		Phone       string `json:"phone"`
		BankRIB     string `json:"bank_rib"`
		AmountDZD   int    `json:"amount_dzd"`
		Method      string `json:"method"`
		Status      string `json:"status"`
		Notes       string `json:"notes"`
		RequestedAt string `json:"requested_at"`
	}
	pending := []pendingItem{}
	for pendingRows.Next() {
		var p pendingItem
		var at time.Time
		if err := pendingRows.Scan(&p.ID, &p.DriverID, &p.DriverName, &p.Phone, &p.BankRIB,
			&p.AmountDZD, &p.Method, &p.Status, &p.Notes, &at); err == nil {
			p.RequestedAt = at.Format(time.RFC3339)
			pending = append(pending, p)
		}
	}

	// Weekly completed rides per driver (calendar week, Mon–Sun)
	summaryRows, err := h.db.Query(ctx,
		`SELECT d.id, d.name, d.phone, d.bank_rib, d.wallet_balance,
		        COALESCE(SUM(r.final_price), 0) AS gross_week,
		        COUNT(r.id) AS trips_week
		 FROM drivers d
		 LEFT JOIN rides r ON r.driver_id = d.id
		   AND r.status = 'completed'
		   AND r.completed_at >= date_trunc('week', NOW())
		 GROUP BY d.id, d.name, d.phone, d.bank_rib, d.wallet_balance
		 HAVING COUNT(r.id) > 0 OR d.wallet_balance > 0
		 ORDER BY gross_week DESC`,
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "summary query failed")
		return
	}
	defer summaryRows.Close()

	pct, _ := h.CommissionPct(ctx)
	type summaryItem struct {
		DriverID       string  `json:"driver_id"`
		DriverName     string  `json:"driver_name"`
		Phone          string  `json:"phone"`
		BankRIB        string  `json:"bank_rib"`
		WalletBalance  int     `json:"wallet_balance_dzd"`
		GrossWeekDZD   int     `json:"gross_week_dzd"`
		NetWeekDZD     int     `json:"net_week_dzd"`
		TripsWeek      int     `json:"trips_week"`
		CommissionPct  float64 `json:"commission_pct"`
	}
	summary := []summaryItem{}
	for summaryRows.Next() {
		var s summaryItem
		if err := summaryRows.Scan(&s.DriverID, &s.DriverName, &s.Phone, &s.BankRIB,
			&s.WalletBalance, &s.GrossWeekDZD, &s.TripsWeek); err == nil {
			s.CommissionPct = pct
			s.NetWeekDZD = int(float64(s.GrossWeekDZD) * (1 - pct/100))
			summary = append(summary, s)
		}
	}

	var pendingTotal int
	for _, p := range pending {
		pendingTotal += p.AmountDZD
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"week_start":        time.Now().Truncate(24*time.Hour).AddDate(0, 0, -int(time.Now().Weekday())+1).Format("2006-01-02"),
		"pending_total_dzd": pendingTotal,
		"pending_requests":  pending,
		"weekly_summary":    summary,
		"chargily_note":     "Rider payments use Chargily Pay. Driver payouts are manual bank transfers.",
	})
}

// GET /admin/payouts?status=pending|paid&limit=50
func (h *Handler) AdminListPayouts(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	q := `SELECT p.id, p.driver_id, d.name, d.phone, d.bank_rib, p.amount, p.method, p.status,
	             p.notes, p.payment_reference, p.requested_at, p.processed_at
	      FROM payouts p JOIN drivers d ON d.id = p.driver_id WHERE 1=1`
	args := []any{}
	if status != "" {
		q += ` AND p.status = $1`
		args = append(args, status)
	}
	q += ` ORDER BY p.requested_at DESC LIMIT ` + strconv.Itoa(limit)

	var rows pgx.Rows
	var err error
	if status != "" {
		rows, err = h.db.Query(r.Context(), q, status)
	} else {
		rows, err = h.db.Query(r.Context(), q)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "query failed")
		return
	}
	defer rows.Close()

	var items []map[string]any
	for rows.Next() {
		var id, driverID, name, phone, rib, method, st, notes, ref string
		var amount int
		var reqAt time.Time
		var procAt *time.Time
		if err := rows.Scan(&id, &driverID, &name, &phone, &rib, &amount, &method, &st, &notes, &ref, &reqAt, &procAt); err == nil {
			item := map[string]any{
				"id": id, "driver_id": driverID, "driver_name": name, "phone": phone,
				"bank_rib": rib, "amount_dzd": amount, "method": method, "status": st,
				"notes": notes, "payment_reference": ref, "requested_at": reqAt.Format(time.RFC3339),
			}
			if procAt != nil {
				item["processed_at"] = procAt.Format(time.RFC3339)
			}
			items = append(items, item)
		}
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"payouts": items})
}

type markPaidRequest struct {
	PaymentReference string `json:"payment_reference"`
	Notes            string `json:"notes"`
}

// PATCH /admin/payouts/{id}/pay — mark withdrawal as paid (manual transfer done)
func (h *Handler) AdminMarkPayoutPaid(w http.ResponseWriter, r *http.Request) {
	payoutID := chi.URLParam(r, "id")
	adminID := middleware.GetUserID(r.Context())

	var req markPaidRequest
	_ = json.NewDecoder(r.Body).Decode(&req)

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer tx.Rollback(r.Context())

	var driverID string
	var amount int
	err = tx.QueryRow(r.Context(),
		`SELECT driver_id, amount FROM payouts WHERE id=$1 AND status='pending' FOR UPDATE`,
		payoutID,
	).Scan(&driverID, &amount)
	if err != nil {
		writeErr(w, http.StatusNotFound, "pending payout not found")
		return
	}

	var walletBal int
	if err := tx.QueryRow(r.Context(), `SELECT wallet_balance FROM drivers WHERE id=$1 FOR UPDATE`, driverID).Scan(&walletBal); err != nil {
		writeErr(w, http.StatusInternalServerError, "driver not found")
		return
	}
	if amount > walletBal {
		writeErr(w, http.StatusBadRequest, "driver wallet balance too low")
		return
	}

	_, err = tx.Exec(r.Context(),
		`UPDATE payouts SET status='paid', processed_at=NOW(), paid_by_admin_id=$2,
		 payment_reference=$3, notes=COALESCE(NULLIF($4,''), notes)
		 WHERE id=$1`,
		payoutID, adminID, req.PaymentReference, req.Notes,
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to update payout")
		return
	}

	_, err = tx.Exec(r.Context(),
		`UPDATE drivers SET wallet_balance = wallet_balance - $2, updated_at=NOW() WHERE id=$1`,
		driverID, amount,
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to debit wallet")
		return
	}

	_, err = tx.Exec(r.Context(),
		`INSERT INTO driver_earnings_ledger (driver_id, payout_id, amount_dzd, type, description)
		 VALUES ($1, $2, $3, 'withdrawal_release', $4)`,
		driverID, payoutID, -amount,
		fmt.Sprintf("Payout sent — ref: %s", req.PaymentReference),
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "ledger failed")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, "commit failed")
		return
	}

	slog.Info("driver payout marked paid", "payout", payoutID, "driver", driverID, "amount", amount)
	writeJSON(w, http.StatusOK, map[string]string{"status": "paid"})
}

// PATCH /admin/payouts/{id}/reject
func (h *Handler) AdminRejectPayout(w http.ResponseWriter, r *http.Request) {
	payoutID := chi.URLParam(r, "id")
	var body struct {
		Notes string `json:"notes"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	res, err := h.db.Exec(r.Context(),
		`UPDATE payouts SET status='rejected', processed_at=NOW(), notes=COALESCE(NULLIF($2,''), notes)
		 WHERE id=$1 AND status='pending'`,
		payoutID, body.Notes,
	)
	if err != nil || res.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "pending payout not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "rejected"})
}
