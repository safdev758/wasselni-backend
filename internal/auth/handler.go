package auth

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/pkg/validator"
)

type Handler struct {
	db        *pgxpool.Pool
	jwtSecret string
	expiry    int
}

func NewHandler(db *pgxpool.Pool, jwtSecret string, expiry int) *Handler {
	return &Handler{db: db, jwtSecret: jwtSecret, expiry: expiry}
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

	if req.UserType == "" {
		req.UserType = "rider"
	}

	code := generateOTP()

	_, err := h.db.Exec(r.Context(),
		`INSERT INTO otp_codes (phone, code, user_type, expires_at) VALUES ($1, $2, $3, $4)`,
		req.Phone, code, req.UserType, time.Now().Add(5*time.Minute),
	)
	if err != nil {
		slog.Error("insert otp", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to send OTP")
		return
	}

	slog.Info("OTP generated", "phone", req.Phone, "code", code)

	writeJSON(w, http.StatusOK, map[string]string{"message": "OTP sent successfully"})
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

	var otpID string
	err := h.db.QueryRow(r.Context(),
		`SELECT id FROM otp_codes WHERE phone=$1 AND code=$2 AND user_type=$3 AND expires_at > NOW() AND used=FALSE ORDER BY created_at DESC LIMIT 1`,
		req.Phone, req.Code, req.UserType,
	).Scan(&otpID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid or expired OTP")
		return
	}

	_, _ = h.db.Exec(r.Context(), `UPDATE otp_codes SET used=TRUE WHERE id=$1`, otpID)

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

	writeJSON(w, http.StatusOK, AuthResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		User: map[string]interface{}{
			"id":    userID,
			"phone": req.Phone,
			"name":  name,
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

func generateOTP() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "123456"
	}
	return fmt.Sprintf("%06d", n.Int64()+100000)
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
