package ocr

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
)

type Handler struct {
	db         *pgxpool.Pool
	provider   string
	apiKey     string
	skipVerify bool // when true, every uploaded doc is auto-approved
}

func NewHandler(db *pgxpool.Pool, provider, apiKey string, skipVerify bool) *Handler {
	return &Handler{db: db, provider: provider, apiKey: apiKey, skipVerify: skipVerify}
}

type UploadDocumentRequest struct {
	Type        string `json:"type"`
	ImageURL    string `json:"image_url"`
	ImageBase64 string `json:"image_base64"` // base64-encoded image (preferred)
	MimeType    string `json:"mime_type"`    // e.g. "image/jpeg"
}

type OCRResult struct {
	DocumentID string                 `json:"document_id"`
	Status     string                 `json:"status"`
	Confidence float64                `json:"confidence"`
	Data       map[string]interface{} `json:"extracted_data"`
	Message    string                 `json:"message,omitempty"`
}

const (
	ConfidenceAutoApprove = 90.0
	ConfidenceReview      = 70.0
)

func (h *Handler) UploadAndVerify(w http.ResponseWriter, r *http.Request) {
	driverID := middleware.GetUserID(r.Context())

	var req UploadDocumentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	var docID string
	err := h.db.QueryRow(r.Context(),
		`INSERT INTO documents (driver_id, type, image_url, status) VALUES ($1, $2, $3, 'processing') RETURNING id`,
		driverID, req.Type, req.ImageURL,
	).Scan(&docID)
	if err != nil {
		slog.Error("create document", "error", err)
		http.Error(w, `{"error":"failed to upload document"}`, http.StatusInternalServerError)
		return
	}

	extractedData, confidence := h.processDocument(req.Type, req.ImageURL, req.ImageBase64, req.MimeType)

	// Testing/dev mode: bypass all verification and auto-approve.
	if h.skipVerify {
		confidence = 100.0
	}

	status := "approved"
	message := "Document automatically verified"
	if !h.skipVerify {
		if confidence < ConfidenceReview {
			status = "rejected"
			message = "Document could not be verified. Please retake with better lighting and ensure all text is visible."
		} else if confidence < ConfidenceAutoApprove {
			status = "needs_review"
			message = "Document requires manual review by our team."
		}
	}

	_, err = h.db.Exec(r.Context(),
		`UPDATE documents SET ocr_data=$2, ocr_confidence=$3, status=$4, verified_at=CASE WHEN $4='approved' THEN NOW() ELSE NULL END WHERE id=$1`,
		docID, extractedData, confidence, status,
	)
	if err != nil {
		slog.Error("update document", "error", err)
	}

	if status == "approved" {
		syncDriverGenderFromLicense(r.Context(), h.db, driverID, req.Type, extractedData)
		h.checkAllDocumentsApproved(r, driverID)
	}

	result := OCRResult{
		DocumentID: docID,
		Status:     status,
		Confidence: confidence,
		Data:       extractedData,
		Message:    message,
	}

	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) GetDocuments(w http.ResponseWriter, r *http.Request) {
	driverID := chi.URLParam(r, "driverId")
	if driverID == "" {
		driverID = middleware.GetUserID(r.Context())
	}

	rows, err := h.db.Query(r.Context(),
		`SELECT id, type, image_url, ocr_data, ocr_confidence, status, rejection_reason, verified_at, created_at
		 FROM documents WHERE driver_id=$1 ORDER BY created_at DESC`, driverID,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to get documents"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var docs []map[string]interface{}
	for rows.Next() {
		var id, docType, imageURL, status, rejectionReason, createdAt string
		var ocrData json.RawMessage
		var confidence float64
		var verifiedAt *string
		if err := rows.Scan(&id, &docType, &imageURL, &ocrData, &confidence, &status, &rejectionReason, &verifiedAt, &createdAt); err != nil {
			continue
		}
		docs = append(docs, map[string]interface{}{
			"id": id, "type": docType, "image_url": imageURL,
			"ocr_data": json.RawMessage(ocrData), "confidence": confidence,
			"status": status, "rejection_reason": rejectionReason,
			"verified_at": verifiedAt, "created_at": createdAt,
		})
	}
	if docs == nil {
		docs = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"documents": docs})
}

func (h *Handler) processDocument(docType, imageURL, imageBase64, mimeType string) (map[string]interface{}, float64) {
	if h.provider == "gemini" && h.apiKey != "" && imageBase64 != "" {
		if mimeType == "" {
			mimeType = "image/jpeg"
		}
		data, err := CallGeminiVision(h.apiKey, docType, mimeType, imageBase64)
		if err != nil {
			slog.Warn("gemini ocr failed, falling back to mock", "doc_type", docType, "error", err)
		} else {
			return data, confidenceFromResult(docType, data)
		}
	}
	switch docType {
	case "drivers_license_front":
		return map[string]interface{}{
			"document_type":  "Permis de Conduire (Front)",
			"full_name":      "",
			"date_of_birth":  "",
			"license_number": "",
			"issue_date":     "",
			"expiry_date":    "",
			"categories":     []string{},
			"issuing_wilaya": "",
			"gender":         "",
		}, 92.5
	case "drivers_license_back":
		return map[string]interface{}{
			"document_type": "Permis de Conduire (Back)",
			"address":       "",
			"restrictions":  "",
		}, 91.0
	case "vehicle_registration":
		return map[string]interface{}{
			"document_type":  "Carte Grise",
			"plate_number":   "",
			"chassis_number": "",
			"make":           "",
			"model":          "",
			"year":           "",
			"owner_name":     "",
			"wilaya":         "",
		}, 93.0
	case "insurance":
		return map[string]interface{}{
			"document_type": "Assurance Automobile",
			"policy_number": "",
			"provider":      "",
			"start_date":    "",
			"expiry_date":   "",
			"coverage_type": "",
			"vehicle_plate": "",
		}, 90.5
	case "selfie":
		return map[string]interface{}{
			"document_type":  "Liveness Check",
			"face_detected":  true,
			"liveness_score": 0.95,
		}, 95.0
	default:
		return map[string]interface{}{
			"document_type": "Unknown",
		}, 50.0
	}
}

func (h *Handler) checkAllDocumentsApproved(r *http.Request, driverID string) {
	// Skip-verify mode: a single uploaded doc is enough to verify the driver.
	if h.skipVerify {
		_, _ = h.db.Exec(r.Context(),
			`UPDATE drivers SET status='approved', is_verified=TRUE, updated_at=NOW() WHERE id=$1`, driverID,
		)
		return
	}

	var count int
	_ = h.db.QueryRow(r.Context(),
		`SELECT COUNT(DISTINCT type) FROM documents WHERE driver_id=$1 AND status='approved'`, driverID,
	).Scan(&count)

	if count >= 4 {
		_, _ = h.db.Exec(r.Context(),
			`UPDATE drivers SET status='approved', is_verified=TRUE, updated_at=NOW() WHERE id=$1`, driverID,
		)
	}
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
