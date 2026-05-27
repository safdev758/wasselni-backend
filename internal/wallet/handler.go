// Package wallet integrates Chargily Pay™ (EDAHABIA / CIB) for rider top-ups.
//
// Flow:
//  1. Rider calls POST /wallet/topup  → backend creates a Chargily checkout
//     and returns checkout_url.
//  2. App opens checkout_url in a browser; rider pays on Chargily's hosted page.
//  3. Chargily calls POST /wallet/webhook; backend verifies HMAC-SHA256
//     signature and marks the pending transaction as completed.
//
// API base:
//   - Test: https://pay.chargily.net/test/api/v2
//   - Live: https://pay.chargily.net/api/v2
package wallet

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
)

const chargilyTestBase = "https://pay.chargily.net/test/api/v2"
const chargilyLiveBase = "https://pay.chargily.net/api/v2"

// Handler exposes wallet HTTP endpoints.
type Handler struct {
	db          *pgxpool.Pool
	secretKey   string // Chargily secret key (test_sk_… or live_sk_…)
	baseURL     string // Chargily API base (test or live)
	successURL  string // deep-link or web URL after successful payment
	failureURL  string // deep-link or web URL after failed payment
	webhookURL  string // publicly reachable URL of POST /wallet/webhook
}

// NewHandler creates a wallet handler.
//
//   - secretKey: your Chargily secret key
//   - mode:      "test" | "live"
//   - appBaseURL: externally reachable base URL of this API (for success/failure redirect and webhook registration)
func NewHandler(db *pgxpool.Pool, secretKey, mode, appBaseURL, successURL, failureURL string) *Handler {
	base := chargilyTestBase
	if mode == "live" {
		base = chargilyLiveBase
	}
	if successURL == "" {
		successURL = "wasselni://wallet?status=success"
	}
	if failureURL == "" {
		failureURL = "wasselni://wallet?status=failure"
	}
	return &Handler{
		db:         db,
		secretKey:  secretKey,
		baseURL:    base,
		successURL: successURL,
		failureURL: failureURL,
		webhookURL: appBaseURL + "/api/v1/wallet/webhook",
	}
}

// ── helpers ──────────────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ── Balance ───────────────────────────────────────────────────────────────────

// GetBalance returns the rider's current wallet balance in DZD.
func (h *Handler) GetBalance(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())

	var balance float64
	err := h.db.QueryRow(r.Context(), `
		SELECT COALESCE(
			SUM(CASE type WHEN 'credit' THEN amount_dzd ELSE -amount_dzd END), 0
		)
		FROM wallet_transactions
		WHERE user_id = $1 AND status = 'completed'
	`, userID).Scan(&balance)
	if err != nil {
		slog.Error("wallet balance query", "err", err)
		writeErr(w, http.StatusInternalServerError, "failed to fetch balance")
		return
	}
	writeJSON(w, http.StatusOK, map[string]float64{"balance_dzd": balance})
}

// ── Transactions ──────────────────────────────────────────────────────────────

// ListTransactions returns paginated wallet transactions for the authenticated rider.
func (h *Handler) ListTransactions(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if limit <= 0 || limit > 100 {
		limit = 20
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, amount_dzd, type, description, status, created_at
		FROM wallet_transactions
		WHERE user_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`, userID, limit, offset)
	if err != nil {
		slog.Error("wallet txns query", "err", err)
		writeErr(w, http.StatusInternalServerError, "failed to fetch transactions")
		return
	}
	defer rows.Close()

	type txn struct {
		ID          string    `json:"id"`
		AmountDZD   float64   `json:"amount_dzd"`
		Type        string    `json:"type"`
		Description string    `json:"description"`
		Status      string    `json:"status"`
		CreatedAt   time.Time `json:"created_at"`
	}
	items := []txn{}
	for rows.Next() {
		var t txn
		if err := rows.Scan(&t.ID, &t.AmountDZD, &t.Type, &t.Description, &t.Status, &t.CreatedAt); err == nil {
			items = append(items, t)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"transactions": items, "limit": limit, "offset": offset})
}

// ── Top-up ────────────────────────────────────────────────────────────────────

type topupRequest struct {
	AmountDZD float64 `json:"amount_dzd"` // minimum 100 DZD
}

type chargilyCheckoutRequest struct {
	Amount          float64        `json:"amount"`
	Currency        string         `json:"currency"`
	SuccessURL      string         `json:"success_url"`
	FailureURL      string         `json:"failure_url"`
	WebhookEndpoint string         `json:"webhook_endpoint"`
	Locale          string         `json:"locale"`
	Description     string         `json:"description"`
	Metadata        map[string]any `json:"metadata"`
}

type chargilyCheckoutResponse struct {
	ID          string `json:"id"`
	CheckoutURL string `json:"checkout_url"`
	Status      string `json:"status"`
}

// CreateTopup creates a Chargily checkout and records a pending wallet transaction.
func (h *Handler) CreateTopup(w http.ResponseWriter, r *http.Request) {
	if h.secretKey == "" {
		writeErr(w, http.StatusServiceUnavailable, "payment gateway not configured")
		return
	}

	userID := middleware.GetUserID(r.Context())

	var req topupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.AmountDZD < 100 {
		writeErr(w, http.StatusBadRequest, "amount_dzd must be at least 100")
		return
	}

	// Create checkout on Chargily
	checkoutReq := chargilyCheckoutRequest{
		Amount:          req.AmountDZD,
		Currency:        "dzd",
		SuccessURL:      h.successURL,
		FailureURL:      h.failureURL,
		WebhookEndpoint: h.webhookURL,
		Locale:          "ar",
		Description:     fmt.Sprintf("Wasselni wallet top-up — %.0f DZD", req.AmountDZD),
		Metadata:        map[string]any{"user_id": userID},
	}

	body, _ := json.Marshal(checkoutReq)
	httpReq, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, h.baseURL+"/checkouts", bytes.NewReader(body))
	httpReq.Header.Set("Authorization", "Bearer "+h.secretKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		slog.Error("chargily create checkout", "err", err)
		writeErr(w, http.StatusBadGateway, "payment gateway unreachable")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, _ := io.ReadAll(resp.Body)
		slog.Error("chargily checkout rejected", "status", resp.StatusCode, "body", string(respBody))
		writeErr(w, http.StatusBadGateway, "payment gateway error")
		return
	}

	var checkout chargilyCheckoutResponse
	if err := json.NewDecoder(resp.Body).Decode(&checkout); err != nil {
		slog.Error("chargily checkout decode", "err", err)
		writeErr(w, http.StatusInternalServerError, "invalid gateway response")
		return
	}

	// Persist pending transaction
	_, err = h.db.Exec(r.Context(), `
		INSERT INTO wallet_transactions (user_id, amount_dzd, type, description, reference, status)
		VALUES ($1, $2, 'credit', $3, $4, 'pending')
	`, userID, req.AmountDZD,
		fmt.Sprintf("Top-up %.0f DZD via Chargily", req.AmountDZD),
		checkout.ID,
	)
	if err != nil {
		slog.Error("wallet insert pending", "err", err)
		// Don't fail — checkout was created; webhook will credit on completion
	}

	writeJSON(w, http.StatusCreated, map[string]string{
		"checkout_id":  checkout.ID,
		"checkout_url": checkout.CheckoutURL,
	})
}

// ── Webhook ───────────────────────────────────────────────────────────────────

// HandleWebhook receives Chargily payment events and updates wallet balances.
// The endpoint must be publicly reachable (no auth middleware).
func (h *Handler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	// Verify HMAC-SHA256 signature
	sig := r.Header.Get("signature")
	if sig == "" || h.secretKey == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	mac := hmac.New(sha256.New, []byte(h.secretKey))
	mac.Write(rawBody)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(expected)) {
		slog.Warn("chargily webhook: signature mismatch")
		w.WriteHeader(http.StatusForbidden)
		return
	}

	var event struct {
		Type string `json:"type"`
		Data struct {
			ID       string         `json:"id"`
			Status   string         `json:"status"`
			Amount   float64        `json:"amount"`
			Metadata map[string]any `json:"metadata"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &event); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	switch event.Type {
	case "checkout.paid":
		if _, err := h.db.Exec(r.Context(), `
			UPDATE wallet_transactions SET status = 'completed'
			WHERE reference = $1 AND status = 'pending'
		`, event.Data.ID); err != nil {
			slog.Error("wallet webhook: complete tx", "err", err, "checkout", event.Data.ID)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		slog.Info("wallet top-up completed", "checkout", event.Data.ID, "amount", event.Data.Amount)

	case "checkout.failed":
		if _, err := h.db.Exec(r.Context(), `
			UPDATE wallet_transactions SET status = 'failed'
			WHERE reference = $1 AND status = 'pending'
		`, event.Data.ID); err != nil {
			slog.Error("wallet webhook: fail tx", "err", err)
		}

	default:
		// Unhandled event type — acknowledge to avoid retries
	}

	w.WriteHeader(http.StatusOK)
}

// chargilyBalanceResponse mirrors Chargily Pay v2 balance object (DZD / USD / EUR wallets).
type chargilyBalanceResponse struct {
	Livemode bool `json:"livemode"`
	Wallets  []struct {
		Currency string  `json:"currency"`
		Balance  float64 `json:"balance"`
	} `json:"wallets"`
}

// GetMerchantBalance returns Chargily merchant wallet balances (rider top-ups land here).
// GET /admin/chargily/balance — admin only; drivers are paid out manually from platform ops.
func (h *Handler) GetMerchantBalance(w http.ResponseWriter, r *http.Request) {
	if h.secretKey == "" {
		writeErr(w, http.StatusServiceUnavailable, "Chargily not configured")
		return
	}
	httpReq, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, h.baseURL+"/balance", nil)
	httpReq.Header.Set("Authorization", "Bearer "+h.secretKey)

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "Chargily unreachable")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		writeErr(w, http.StatusBadGateway, "Chargily balance request failed")
		return
	}

	var bal chargilyBalanceResponse
	if err := json.NewDecoder(resp.Body).Decode(&bal); err != nil {
		writeErr(w, http.StatusInternalServerError, "invalid Chargily response")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"livemode": bal.Livemode,
		"wallets":  bal.Wallets,
		"note":     "Chargily accepts rider payments (EDAHABIA/CIB). Driver withdrawals use manual bank transfer.",
	})
}
