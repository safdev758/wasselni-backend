package report

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/middleware"
)

type Handler struct {
	db *pgxpool.Pool
}

func NewHandler(db *pgxpool.Pool) *Handler {
	return &Handler{db: db}
}

type CreateReportRequest struct {
	SubjectType  string   `json:"subject_type"`
	SubjectID    string   `json:"subject_id"`
	RideID       string   `json:"ride_id"`
	Category     string   `json:"category"`
	Description  string   `json:"description"`
	EvidenceURLs []string `json:"evidence_urls"`
}

type ResolveRequest struct {
	AdminNotes string `json:"admin_notes"`
	Status     string `json:"status"`
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	reporterID := middleware.GetUserID(r.Context())
	reporterType := middleware.GetUserType(r.Context())

	var req CreateReportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	if req.EvidenceURLs == nil {
		req.EvidenceURLs = []string{}
	}

	var reportID string
	err := h.db.QueryRow(r.Context(),
		`INSERT INTO reports (reporter_type, reporter_id, subject_type, subject_id, ride_id, category, description, evidence_urls)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		reporterType, reporterID, req.SubjectType, req.SubjectID,
		nilIfEmpty(req.RideID), req.Category, req.Description, req.EvidenceURLs,
	).Scan(&reportID)
	if err != nil {
		slog.Error("create report", "error", err)
		http.Error(w, `{"error":"failed to create report"}`, http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]string{"report_id": reportID})
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	statusFilter := r.URL.Query().Get("status")

	query := `SELECT id, reporter_type, reporter_id, subject_type, subject_id, ride_id, category, description, status, created_at
	          FROM reports`
	var args []interface{}

	if statusFilter != "" {
		query += ` WHERE status=$1`
		args = append(args, statusFilter)
	}
	query += ` ORDER BY created_at DESC LIMIT 100`

	rows, err := h.db.Query(r.Context(), query, args...)
	if err != nil {
		http.Error(w, `{"error":"failed to list reports"}`, http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var reports []map[string]interface{}
	for rows.Next() {
		var id, rType, rID, sType, sID, category, desc, status, createdAt string
		var rideID *string
		if err := rows.Scan(&id, &rType, &rID, &sType, &sID, &rideID, &category, &desc, &status, &createdAt); err != nil {
			continue
		}
		reports = append(reports, map[string]interface{}{
			"id": id, "reporter_type": rType, "reporter_id": rID,
			"subject_type": sType, "subject_id": sID, "ride_id": rideID,
			"category": category, "description": desc, "status": status,
			"created_at": createdAt,
		})
	}
	if reports == nil {
		reports = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"reports": reports, "total": len(reports)})
}

func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	reportID := chi.URLParam(r, "id")

	var id, rType, rID, sType, sID, category, desc, status, adminNotes, createdAt string
	var rideID *string
	var evidenceURLs []string
	err := h.db.QueryRow(r.Context(),
		`SELECT id, reporter_type, reporter_id, subject_type, subject_id, ride_id, category, description, evidence_urls, status, admin_notes, created_at
		 FROM reports WHERE id=$1`, reportID,
	).Scan(&id, &rType, &rID, &sType, &sID, &rideID, &category, &desc, &evidenceURLs, &status, &adminNotes, &createdAt)
	if err != nil {
		http.Error(w, `{"error":"report not found"}`, http.StatusNotFound)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"id": id, "reporter_type": rType, "reporter_id": rID,
		"subject_type": sType, "subject_id": sID, "ride_id": rideID,
		"category": category, "description": desc, "evidence_urls": evidenceURLs,
		"status": status, "admin_notes": adminNotes, "created_at": createdAt,
	})
}

func (h *Handler) Resolve(w http.ResponseWriter, r *http.Request) {
	reportID := chi.URLParam(r, "id")

	var req ResolveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}

	if req.Status == "" {
		req.Status = "resolved"
	}

	_, err := h.db.Exec(r.Context(),
		`UPDATE reports SET status=$2, admin_notes=$3, resolved_at=NOW(), updated_at=NOW() WHERE id=$1`,
		reportID, req.Status, req.AdminNotes,
	)
	if err != nil {
		http.Error(w, `{"error":"failed to resolve report"}`, http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": req.Status})
}

func nilIfEmpty(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
