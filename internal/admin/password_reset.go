package admin

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"
)

func hashResetToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func generateResetToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ForgotPassword issues a one-time reset token for the admin email.
// POST /api/v1/admin/forgot-password  { "email": "..." }
// Always returns success to avoid email enumeration.
func (h *Handler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Email == "" {
		writeError(w, http.StatusBadRequest, "email required")
		return
	}
	body.Email = normalizeEmail(body.Email)

	token, err := generateResetToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}

	expires := time.Now().Add(1 * time.Hour)
	tag, err := h.db.Exec(r.Context(),
		`UPDATE admins SET reset_token_hash=$2, reset_token_expires_at=$3, updated_at=NOW()
		 WHERE lower(email)=lower($1) AND is_active=TRUE`,
		body.Email, hashResetToken(token), expires,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store reset token")
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"message": "If that email is registered, a reset link has been sent.",
		})
		return
	}

	resp := map[string]interface{}{
		"status":  "ok",
		"message": "If that email is registered, a reset link has been sent.",
	}
	if h.environment == "development" || h.environment == "test" {
		base := h.adminAppURL
		if base == "" {
			base = "http://localhost:5173"
		}
		resp["reset_url"] = base + "/reset-password?token=" + token + "&email=" + body.Email
		resp["dev_token"] = token
	}

	writeJSON(w, http.StatusOK, resp)
}

// ResetPasswordWithToken sets a new password using a valid reset token.
// POST /api/v1/admin/reset-password  { "email", "token", "new_password" }
func (h *Handler) ResetPasswordWithToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email       string `json:"email"`
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	body.Email = normalizeEmail(body.Email)
	if body.Email == "" || body.Token == "" || len(body.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "email, token, and new_password (min 8 chars) required")
		return
	}

	var storedHash, tokenHash string
	var expires *time.Time
	err := h.db.QueryRow(r.Context(),
		`SELECT password_hash, reset_token_hash, reset_token_expires_at FROM admins WHERE lower(email)=lower($1) AND is_active=TRUE`,
		body.Email,
	).Scan(&storedHash, &tokenHash, &expires)
	if err != nil || tokenHash == "" || expires == nil || time.Now().After(*expires) {
		writeError(w, http.StatusBadRequest, "invalid or expired reset token")
		return
	}
	if hashResetToken(body.Token) != tokenHash {
		writeError(w, http.StatusBadRequest, "invalid or expired reset token")
		return
	}

	newHash, err := HashPassword(body.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}
	_, err = h.db.Exec(r.Context(),
		`UPDATE admins SET password_hash=$2, reset_token_hash='', reset_token_expires_at=NULL, updated_at=NOW() WHERE lower(email)=lower($1)`,
		body.Email, newHash,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update password")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "password_updated"})
}
