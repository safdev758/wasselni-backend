// Package admin handles the dashboard backend: bcrypt-style email+password
// login (no SMS OTP for staff) plus aggregate read endpoints used by the
// React admin dashboard.
package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/auth"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	"golang.org/x/crypto/bcrypt"
)

type Handler struct {
	db           *pgxpool.Pool
	jwtSecret    string
	expiry       int
	environment  string
	adminAppURL  string // admin SPA base for password reset links
	geminiAPIKey string // Google AI Studio key (OCR_API_KEY) for admin RAG evaluations
}

func NewHandler(db *pgxpool.Pool, jwtSecret string, expiry int, environment, adminAppURL, geminiAPIKey string) *Handler {
	return &Handler{
		db:           db,
		jwtSecret:    jwtSecret,
		expiry:       expiry,
		environment:  environment,
		adminAppURL:  adminAppURL,
		geminiAPIKey: geminiAPIKey,
	}
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// HashPassword returns a bcrypt hash (cost 12) suitable for storage.
func HashPassword(plain string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(plain), 12)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// checkPassword returns nil if plain matches the stored bcrypt hash.
func checkPassword(plain, hash string) error {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain))
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	req.Email = normalizeEmail(req.Email)
	if req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password required")
		return
	}

	var (
		id, name, role, storedHash string
		isActive                   bool
	)
	err := h.db.QueryRow(r.Context(),
		`SELECT id, name, role, password_hash, is_active FROM admins WHERE lower(email)=lower($1)`,
		req.Email,
	).Scan(&id, &name, &role, &storedHash, &isActive)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	if !isActive {
		writeError(w, http.StatusForbidden, "account disabled")
		return
	}

	if err := checkPassword(req.Password, storedHash); err != nil {
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	token, err := auth.GenerateToken(id, "admin", h.jwtSecret, h.expiry)
	if err != nil {
		slog.Error("admin token", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"access_token": token,
		"admin": map[string]interface{}{
			"id":    id,
			"email": req.Email,
			"name":  name,
			"role":  role,
		},
	})
}

// Stats returns top-level counts and revenue numbers for the dashboard.
func (h *Handler) Stats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var (
		users, drivers, ridesTotal, ridesActive, ridesCompleted, openReports, openSafety int
		revenueTotal, revenueToday                                           int
	)
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&users)
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM drivers`).Scan(&drivers)
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM rides`).Scan(&ridesTotal)
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM rides WHERE status IN ('searching','accepted','in_progress')`).Scan(&ridesActive)
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM rides WHERE status='completed'`).Scan(&ridesCompleted)
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM reports WHERE status='open'`).Scan(&openReports)
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM safety_incidents WHERE status='open'`).Scan(&openSafety)
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(SUM(final_price),0) FROM rides WHERE status='completed'`).Scan(&revenueTotal)
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(SUM(final_price),0) FROM rides WHERE status='completed' AND completed_at >= CURRENT_DATE`).Scan(&revenueToday)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"users":             users,
		"drivers":           drivers,
		"rides_total":       ridesTotal,
		"rides_active":      ridesActive,
		"rides_completed":   ridesCompleted,
		"open_reports":        openReports,
		"open_safety_incidents": openSafety,
		"revenue_total_dzd": revenueTotal,
		"revenue_today_dzd": revenueToday,
	})
}

// Revenue returns aggregated revenue data for a given period.
// GET /admin/revenue?period=7d|30d|ytd
func (h *Handler) Revenue(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	var since string
	switch period {
	case "ytd":
		since = "date_trunc('year', NOW())"
	case "7d":
		since = "NOW() - INTERVAL '7 days'"
	default:
		since = "NOW() - INTERVAL '30 days'"
	}
	ctx := r.Context()
	var totalRevenue, driverPayouts, netRevenue float64
	var completedRides, cancelledRides int
	_ = h.db.QueryRow(ctx,
		`SELECT COALESCE(SUM(final_price),0), COUNT(*) FROM rides WHERE status='completed' AND completed_at >= `+since,
	).Scan(&totalRevenue, &completedRides)
	_ = h.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM rides WHERE status='cancelled' AND created_at >= `+since,
	).Scan(&cancelledRides)
	_ = h.db.QueryRow(ctx,
		`SELECT COALESCE(SUM(amount),0) FROM payouts WHERE status='paid' AND COALESCE(processed_at, requested_at) >= `+since,
	).Scan(&driverPayouts)
	netRevenue = totalRevenue - driverPayouts

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"period":          period,
		"total_revenue":   totalRevenue,
		"driver_payouts":  driverPayouts,
		"net_revenue":     netRevenue,
		"completed_rides": completedRides,
		"cancelled_rides": cancelledRides,
	})
}

// ListTransactions returns a paginated list of completed ride fare transactions.
// GET /admin/transactions?limit=50&offset=0
func (h *Handler) ListTransactions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset := 50, 0
	if v := q.Get("limit"); v != "" {
		if n, _ := strconv.Atoi(v); n > 0 && n <= 200 {
			limit = n
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, _ := strconv.Atoi(v); n >= 0 {
			offset = n
		}
	}

	rows, err := h.db.Query(r.Context(),
		`SELECT r.id, r.created_at, r.final_price, r.status,
		        u.name AS rider_name, d.name AS driver_name
		 FROM rides r
		 LEFT JOIN users u ON r.rider_id = u.id
		 LEFT JOIN drivers d ON r.driver_id = d.id
		 WHERE r.final_price > 0
		 ORDER BY r.created_at DESC
		 LIMIT $1 OFFSET $2`, limit, offset,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	defer rows.Close()

	type txRow struct {
		ID         string  `json:"id"`
		CreatedAt  string  `json:"created_at"`
		Amount     float64 `json:"amount"`
		Status     string  `json:"status"`
		RiderName  string  `json:"rider_name"`
		DriverName string  `json:"driver_name"`
	}
	var txns []txRow
	for rows.Next() {
		var tx txRow
		if err := rows.Scan(&tx.ID, &tx.CreatedAt, &tx.Amount, &tx.Status, &tx.RiderName, &tx.DriverName); err != nil {
			continue
		}
		txns = append(txns, tx)
	}
	if txns == nil {
		txns = []txRow{}
	}
	var total int
	_ = h.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM rides WHERE final_price > 0`).Scan(&total)
	writeJSON(w, http.StatusOK, map[string]interface{}{"transactions": txns, "total": total})
}

// GetSettings returns the current platform configuration.
// GET /admin/settings
func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) {
	var commissionPct float64
	var baseFare float64
	var surgeEnabled bool
	err := h.db.QueryRow(r.Context(),
		`SELECT commission_pct, base_fare, surge_enabled FROM platform_settings WHERE id=1`,
	).Scan(&commissionPct, &baseFare, &surgeEnabled)
	if err != nil {
		// Return defaults if no row yet.
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"commission_pct": 25.0,
			"base_fare":      5.0,
			"surge_enabled":  false,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"commission_pct": commissionPct,
		"base_fare":      baseFare,
		"surge_enabled":  surgeEnabled,
	})
}

// UpdateSettings persists the platform configuration.
// PATCH /admin/settings  { "commission_pct": 25, "base_fare": 5.0, "surge_enabled": false }
func (h *Handler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CommissionPct float64 `json:"commission_pct"`
		BaseFare      float64 `json:"base_fare"`
		SurgeEnabled  bool    `json:"surge_enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	_, err := h.db.Exec(r.Context(),
		`INSERT INTO platform_settings (id, commission_pct, base_fare, surge_enabled, updated_at)
		 VALUES (1, $1, $2, $3, NOW())
		 ON CONFLICT (id) DO UPDATE SET commission_pct=$1, base_fare=$2, surge_enabled=$3, updated_at=NOW()`,
		body.CommissionPct, body.BaseFare, body.SurgeEnabled,
	)
	if err != nil {
		slog.Error("update settings", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to update settings")
		return
	}
	adminID := middleware.GetUserID(r.Context())
	h.LogAudit(r.Context(), adminID, "Update Platform Settings", "system", "platform_settings", "critical", "success")
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// GetProfile returns the calling admin's profile.
// GET /admin/profile
func (h *Handler) GetProfile(w http.ResponseWriter, r *http.Request) {
	adminID := middleware.GetUserID(r.Context())
	var name, email, role string
	err := h.db.QueryRow(r.Context(),
		`SELECT name, email, role FROM admins WHERE id=$1`,
		adminID,
	).Scan(&name, &email, &role)
	if err != nil {
		writeError(w, http.StatusNotFound, "admin not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"id":    adminID,
		"name":  name,
		"email": email,
		"role":  role,
	})
}

// UpdateProfile updates name and/or email for the calling admin.
// PATCH /admin/profile  { "name": "...", "email": "..." }
func (h *Handler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	adminID := middleware.GetUserID(r.Context())
	var body struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	body.Email = normalizeEmail(body.Email)
	body.Name = strings.TrimSpace(body.Name)
	if body.Email == "" {
		writeError(w, http.StatusBadRequest, "email required")
		return
	}
	_, err := h.db.Exec(r.Context(),
		`UPDATE admins SET name=$1, email=$2, updated_at=NOW() WHERE id=$3`,
		body.Name, body.Email, adminID,
	)
	if err != nil {
		if strings.Contains(err.Error(), "unique") || strings.Contains(err.Error(), "duplicate") {
			writeError(w, http.StatusConflict, "email already in use")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update profile")
		return
	}
	h.LogAudit(r.Context(), adminID, "Update Admin Profile", "admin", adminID, "medium", "success")
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// ChangePassword validates the current password then applies the new one.
// POST /admin/change-password  { "current_password": "...", "new_password": "..." }
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	adminID := middleware.GetUserID(r.Context())
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.CurrentPassword == "" || body.NewPassword == "" {
		writeError(w, http.StatusBadRequest, "current_password and new_password required")
		return
	}
	var storedHash string
	if err := h.db.QueryRow(r.Context(),
		`SELECT password_hash FROM admins WHERE id=$1`, adminID,
	).Scan(&storedHash); err != nil {
		writeError(w, http.StatusNotFound, "admin not found")
		return
	}
	if err := checkPassword(body.CurrentPassword, storedHash); err != nil {
		writeError(w, http.StatusUnauthorized, "current password incorrect")
		return
	}
	newHash, err := HashPassword(body.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}
	_, err = h.db.Exec(r.Context(),
		`UPDATE admins SET password_hash=$1 WHERE id=$2`, newHash, adminID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update password")
		return
	}
	h.LogAudit(r.Context(), adminID, "Change Admin Password", "admin", adminID, "high", "success")
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// EnsureSeedAdmin creates the bootstrap admin row if missing. Called on
// startup so a fresh database is always usable from the dashboard.
func EnsureSeedAdmin(ctx context.Context, db *pgxpool.Pool, email, password, name string) error {
	if email == "" || password == "" {
		return nil
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	email = normalizeEmail(email)
	_, err = db.Exec(ctx,
		`INSERT INTO admins (email, password_hash, name, role) VALUES ($1, $2, $3, 'super_admin')
		 ON CONFLICT (email) DO UPDATE SET password_hash=EXCLUDED.password_hash, name=EXCLUDED.name`,
		email, hash, name,
	)
	return err
}

// LogAudit writes one entry to audit_logs. Errors are non-fatal (fire-and-forget).
func (h *Handler) LogAudit(ctx context.Context, actor, action, entityType, entityID, severity, status string) {
	_, _ = h.db.Exec(ctx,
		`INSERT INTO audit_logs (actor, action, entity_type, entity_id, severity, status)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		actor, action, entityType, entityID, severity, status,
	)
}

// ListAuditLogs returns paginated, optionally-filtered audit log entries.
// GET /admin/audit?limit=50&offset=0&q=text&entity=entityID
func (h *Handler) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	search := q.Get("q")
	entity := q.Get("entity")

	query := `SELECT id, actor, action, entity_type, entity_id, severity, status, created_at
	          FROM audit_logs WHERE 1=1`
	args := []interface{}{}
	idx := 1

	if entity != "" {
		query += ` AND (entity_id=$` + strconv.Itoa(idx) + ` OR actor=$` + strconv.Itoa(idx) + `)`
		args = append(args, entity)
		idx++
	}
	if search != "" {
		query += ` AND (action ILIKE $` + strconv.Itoa(idx) + ` OR entity_id ILIKE $` + strconv.Itoa(idx) + ` OR actor ILIKE $` + strconv.Itoa(idx) + `)`
		args = append(args, "%"+search+"%")
		idx++
	}
	query += ` ORDER BY created_at DESC LIMIT $` + strconv.Itoa(idx) + ` OFFSET $` + strconv.Itoa(idx+1)
	args = append(args, limit, offset)

	rows, err := h.db.Query(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to query audit logs")
		return
	}
	defer rows.Close()

	type logRow struct {
		ID         string `json:"id"`
		Actor      string `json:"actor"`
		Action     string `json:"action"`
		EntityType string `json:"entity_type"`
		EntityID   string `json:"entity_id"`
		Severity   string `json:"severity"`
		Status     string `json:"status"`
		CreatedAt  string `json:"created_at"`
	}
	var logs []logRow
	for rows.Next() {
		var l logRow
		var ts interface{}
		if err := rows.Scan(&l.ID, &l.Actor, &l.Action, &l.EntityType, &l.EntityID, &l.Severity, &l.Status, &ts); err != nil {
			continue
		}
		l.CreatedAt = fmt.Sprintf("%v", ts)
		logs = append(logs, l)
	}
	if logs == nil {
		logs = []logRow{}
	}

	var total int
	_ = h.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM audit_logs`).Scan(&total)
	writeJSON(w, http.StatusOK, map[string]interface{}{"logs": logs, "total": total})
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
