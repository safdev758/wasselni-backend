package user

import (
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/safdev758/wasselni-backend/internal/middleware"
)

type uploadAvatarRequest struct {
	ImageBase64 string `json:"image_base64"`
	MimeType    string `json:"mime_type"`
}

const maxAvatarBytes = 5 << 20 // 5 MiB

func (h *Handler) UploadAvatar(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())

	var req uploadAvatarRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(req.ImageBase64)
	if i := strings.Index(raw, ","); i >= 0 {
		raw = raw[i+1:]
	}
	if raw == "" {
		http.Error(w, `{"error":"image_base64 is required"}`, http.StatusBadRequest)
		return
	}

	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		http.Error(w, `{"error":"invalid image data"}`, http.StatusBadRequest)
		return
	}
	if len(data) > maxAvatarBytes {
		http.Error(w, `{"error":"image too large (max 5MB)"}`, http.StatusBadRequest)
		return
	}

	ext, _ := extFromMime(req.MimeType)
	if ext == "" {
		http.Error(w, `{"error":"unsupported image type (use JPEG or PNG)"}`, http.StatusBadRequest)
		return
	}

	avatarDir := filepath.Join(h.uploadDir, "avatars")
	if err := os.MkdirAll(avatarDir, 0o755); err != nil {
		slog.Error("mkdir avatars", "error", err)
		http.Error(w, `{"error":"failed to store avatar"}`, http.StatusInternalServerError)
		return
	}

	filename := userID + ext
	fullPath := filepath.Join(avatarDir, filename)
	if err := os.WriteFile(fullPath, data, 0o644); err != nil {
		slog.Error("write avatar", "error", err)
		http.Error(w, `{"error":"failed to store avatar"}`, http.StatusInternalServerError)
		return
	}

	// Store a relative path; mobile clients prefix their API host (see resolveMediaUrl).
	avatarPath := "/uploads/avatars/" + filename

	_, err = h.db.Exec(r.Context(),
		`UPDATE users SET avatar_url=$2, updated_at=NOW() WHERE id=$1`,
		userID, avatarPath,
	)
	if err != nil {
		slog.Error("update avatar url", "error", err)
		http.Error(w, `{"error":"failed to update profile"}`, http.StatusInternalServerError)
		return
	}

	h.GetProfile(w, r)
}

func extFromMime(mime string) (ext, contentType string) {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/jpeg", "image/jpg":
		return ".jpg", "image/jpeg"
	case "image/png":
		return ".png", "image/png"
	case "image/webp":
		return ".webp", "image/webp"
	default:
		return "", ""
	}
}
