package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/sms"
	"github.com/safdev758/wasselni-backend/pkg/validator"
)

// phoneRateLimiter prevents OTP brute force attacks
type phoneRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newPhoneRateLimiter() *phoneRateLimiter {
	limiter := &phoneRateLimiter{
		attempts: make(map[string][]time.Time),
	}
	// Cleanup old entries every 10 minutes
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			limiter.cleanup()
		}
	}()
	return limiter
}

func (p *phoneRateLimiter) allow(phone string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	
	now := time.Now()
	cutoff := now.Add(-15 * time.Minute)
	
	// Clean old attempts for this phone
	var recent []time.Time
	for _, t := range p.attempts[phone] {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	
	// Max 5 OTP requests per 15 minutes per phone
	if len(recent) >= 5 {
		return false
	}
	
	p.attempts[phone] = append(recent, now)
	return true
}

func (p *phoneRateLimiter) cleanup() {
	p.mu.Lock()
	defer p.mu.Unlock()
	
	now := time.Now()
	cutoff := now.Add(-15 * time.Minute)
	
	for phone, attempts := range p.attempts {
		var recent []time.Time
		for _, t := range attempts {
			if t.After(cutoff) {
				recent = append(recent, t)
			}
		}
		if len(recent) == 0 {
			delete(p.attempts, phone)
		} else {
			p.attempts[phone] = recent
		}
	}
}

type Handler struct {
	db            *pgxpool.Pool
	sms           sms.Provider
	jwtSecret     string
	expiry        int
	phoneLimiter  *phoneRateLimiter
}

func NewHandler(db *pgxpool.Pool, smsProvider sms.Provider, jwtSecret string, expiry int) *Handler {
	return &Handler{
		db:           db,
		sms:          smsProvider,
		jwtSecret:    jwtSecret,
		expiry:       expiry,
		phoneLimiter: newPhoneRateLimiter(),
	}
}

type SendOTPRequest struct {
	Phone       string `json:"phone"`
	CountryCode string `json:"country_code"`
	UserType    string `json:"user_type"`
}

type VerifyOTPRequest struct {
	Phone      string `json:"phone"`
	Code       string `json:"code"`
	DeviceID   string `json:"device_id"`
	DeviceType string `json:"device_type"`
	UserType   string `json:"user_type"`
}

type AuthResponse struct {
	AccessToken  string      `json:"access_token"`
	RefreshToken string      `json:"refresh_token"`
	User         interface{} `json:"user,omitempty"`
	Driver       interface{} `json:"driver,omitempty"`
}

func (h *Handler) SendOTP(w http.ResponseWriter, r *http.Request) {
	var req SendOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if err := validator.ValidatePhone(req.Phone); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Check phone-based rate limit
	if !h.phoneLimiter.allow(req.Phone) {
		writeError(w, http.StatusTooManyRequests, "too many OTP requests for this phone number, please try again later")
		return
	}

	if req.UserType == "" {
		req.UserType = "rider"
	}

	if err := h.sms.SendOTP(r.Context(), req.Phone); err != nil {
		slog.Error("send otp", "provider", h.sms.Name(), "phone", req.Phone, "error", err)
		writeError(w, http.StatusBadGateway, "failed to send OTP")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"message":  "OTP sent successfully",
		"provider": h.sms.Name(),
	})
}

func (h *Handler) VerifyOTP(w http.ResponseWriter, r *http.Request) {
	var req VerifyOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if err := validator.ValidatePhone(req.Phone); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.UserType == "" {
		req.UserType = "rider"
	}

	if err := h.sms.VerifyOTP(r.Context(), req.Phone, req.Code); err != nil {
		if errors.Is(err, sms.ErrInvalidOTP) {
			writeError(w, http.StatusBadRequest, "invalid or expired OTP")
			return
		}
		slog.Error("verify otp", "provider", h.sms.Name(), "phone", req.Phone, "error", err)
		writeError(w, http.StatusBadGateway, "OTP verification failed")
		return
	}

	if req.UserType == "driver" {
		h.handleDriverAuth(w, r.Context(), req)
	} else {
		h.handleRiderAuth(w, r.Context(), req)
	}
}

func (h *Handler) handleRiderAuth(w http.ResponseWriter, ctx context.Context, req VerifyOTPRequest) {
	var userID, name string
	err := h.db.QueryRow(ctx,
		`SELECT id, name FROM users WHERE phone=$1`, req.Phone,
	).Scan(&userID, &name)

	if err != nil {
		err = h.db.QueryRow(ctx,
			`INSERT INTO users (phone) VALUES ($1) RETURNING id, name`, req.Phone,
		).Scan(&userID, &name)
		if err != nil {
			slog.Error("create user", "error", err)
			writeError(w, http.StatusInternalServerError, "failed to create user")
			return
		}
	}

	accessToken, err := GenerateToken(userID, "rider", h.jwtSecret, h.expiry)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}

	refreshToken, err := GenerateRefreshToken(userID, "rider", h.jwtSecret)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate refresh token")
		return
	}

	var riderGender string
	_ = h.db.QueryRow(ctx, `SELECT gender FROM users WHERE id=$1`, userID).Scan(&riderGender)

	writeJSON(w, http.StatusOK, AuthResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		User: map[string]interface{}{
			"id":     userID,
			"phone":  req.Phone,
			"name":   name,
			"gender": riderGender,
		},
	})
}

func (h *Handler) handleDriverAuth(w http.ResponseWriter, ctx context.Context, req VerifyOTPRequest) {
	var driverID, name string
	var isVerified, isOnboarded bool
	err := h.db.QueryRow(ctx,
		`SELECT id, name, is_verified, is_onboarded FROM drivers WHERE phone=$1`, req.Phone,
	).Scan(&driverID, &name, &isVerified, &isOnboarded)

	if err != nil {
		err = h.db.QueryRow(ctx,
			`INSERT INTO drivers (phone) VALUES ($1) RETURNING id, name, is_verified, is_onboarded`, req.Phone,
		).Scan(&driverID, &name, &isVerified, &isOnboarded)
		if err != nil {
			slog.Error("create driver", "error", err)
			writeError(w, http.StatusInternalServerError, "failed to create driver")
			return
		}
	}

	accessToken, err := GenerateToken(driverID, "driver", h.jwtSecret, h.expiry)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}

	refreshToken, err := GenerateRefreshToken(driverID, "driver", h.jwtSecret)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate refresh token")
		return
	}

	writeJSON(w, http.StatusOK, AuthResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		Driver: map[string]interface{}{
			"id":           driverID,
			"phone":        req.Phone,
			"name":         name,
			"is_verified":  isVerified,
			"is_onboarded": isOnboarded,
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
