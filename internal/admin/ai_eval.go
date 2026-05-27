package admin

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/safdev758/wasselni-backend/internal/admin/rag"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	"github.com/safdev758/wasselni-backend/pkg/gemini"
)

// POST /admin/drivers/{id}/ai-evaluate — RAG + Gemini case review for admins.
func (h *Handler) EvaluateDriverAI(w http.ResponseWriter, r *http.Request) {
	driverID := chi.URLParam(r, "id")
	if driverID == "" {
		writeError(w, http.StatusBadRequest, "driver id required")
		return
	}
	if h.geminiAPIKey == "" {
		writeError(w, http.StatusServiceUnavailable, "Gemini API key not configured (set OCR_API_KEY or GEMINI_API_KEY)")
		return
	}

	caseText, err := h.buildDriverCaseText(r, driverID)
	if err != nil {
		if err == pgx.ErrNoRows {
			writeError(w, http.StatusNotFound, "driver not found")
			return
		}
		slog.Error("build driver case", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load driver case")
		return
	}

	policyChunks := rag.Retrieve(caseText, 5)
	policyContext := strings.Join(policyChunks, "\n\n---\n\n")

	prompt := fmt.Sprintf(`You are a compliance analyst for RideFlow (Algeria ride-hailing). Evaluate this driver verification case for an admin reviewer.

Use ONLY the policy excerpts below and the case facts. Do not invent document data.

=== POLICY (retrieved) ===
%s

=== DRIVER CASE ===
%s

Return ONLY a TOON document (Token-Oriented Object Notation). Do NOT use JSON.
Wrap the response in a toon code fence (three backticks + the word toon).

Use this exact TOON structure (fill in real values; replace N,M,K with counts):
recommendation: approve
confidence: 0.85
summary: Two to four sentences for the admin
risk_flags[N]:
  short flag one
  short flag two
checks[M]{item,status,detail}:
  License validity,pass,One sentence
  Insurance expiry,warn,One sentence
cited_policy[K]:
  Policy section title one
  Policy section title two
suggested_admin_action: One sentence for the admin

Allowed recommendation values: approve, reject, flag, needs_more_info
Allowed check status values: pass, warn, fail
Quote strings that contain commas.

Rules:
- recommendation "approve" only if policy criteria for approval are met or clearly satisfied
- use "needs_more_info" if critical documents are missing
- use "flag" for suspicious but inconclusive cases
- confidence reflects certainty in your recommendation, not OCR scores
`, policyContext, caseText)

	result, err := gemini.GenerateTOON(h.geminiAPIKey, prompt, 2048)
	if err != nil {
		slog.Error("gemini driver eval", "driver_id", driverID, "error", err)
		msg := err.Error()
		if strings.Contains(msg, "models/") && strings.Contains(msg, "not found") {
			msg = "Gemini model unavailable — set GEMINI_MODEL=gemini-2.0-flash in .env and restart API"
		}
		writeError(w, http.StatusBadGateway, "AI evaluation failed: "+msg)
		return
	}

	adminID := middleware.GetUserID(r.Context())
	h.LogAudit(r.Context(), adminID, "AI Driver Evaluation", "driver", driverID, "medium", "success")

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"driver_id":      driverID,
		"evaluation":     result,
		"policy_excerpts": policyChunks,
	})
}

func (h *Handler) buildDriverCaseText(r *http.Request, driverID string) (string, error) {
	ctx := r.Context()
	var name, phone, email, status string
	var isVerified, isOnboarded, genderVerified bool
	var gender, genderSource string
	var rating float64
	var totalRides int
	var vMake, vModel, vPlate *string
	var vYear *int

	err := h.db.QueryRow(ctx,
		`SELECT d.name, d.phone, COALESCE(d.email,''), d.status, d.is_verified, d.is_onboarded,
		        COALESCE(d.gender,''), d.gender_verified, COALESCE(d.gender_verified_source,''), d.rating, d.total_rides,
		        v.make, v.model, v.year, v.plate
		 FROM drivers d
		 LEFT JOIN vehicles v ON d.vehicle_id = v.id
		 WHERE d.id=$1`,
		driverID,
	).Scan(
		&name, &phone, &email, &status, &isVerified, &isOnboarded,
		&gender, &genderVerified, &genderSource, &rating, &totalRides,
		&vMake, &vModel, &vYear, &vPlate,
	)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Driver ID: %s\n", driverID)
	fmt.Fprintf(&b, "Name: %s\nPhone: %s\nEmail: %s\n", name, phone, email)
	fmt.Fprintf(&b, "Status: %s | is_verified: %v | is_onboarded: %v\n", status, isVerified, isOnboarded)
	fmt.Fprintf(&b, "Rating: %.2f | Total rides: %d\n", rating, totalRides)
	if gender != "" {
		fmt.Fprintf(&b, "Gender: %s | gender_verified: %v", gender, genderVerified)
		if genderSource != "" {
			fmt.Fprintf(&b, " | source: %s", genderSource)
		}
		b.WriteString("\n")
	}
	if vMake != nil {
		fmt.Fprintf(&b, "Vehicle: %s %s", *vMake, *vModel)
		if vYear != nil {
			fmt.Fprintf(&b, " (%d)", *vYear)
		}
		if vPlate != nil {
			fmt.Fprintf(&b, " | plate: %s", *vPlate)
		}
		b.WriteString("\n")
	}

	rows, err := h.db.Query(ctx,
		`SELECT type, status, ocr_confidence, ocr_data, rejection_reason, created_at::text
		 FROM documents WHERE driver_id=$1 ORDER BY created_at`,
		driverID,
	)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	b.WriteString("\nDocuments:\n")
	docCount := 0
	for rows.Next() {
		var docType, docStatus, rejection, created string
		var confidence float64
		var ocrRaw json.RawMessage
		if err := rows.Scan(&docType, &docStatus, &confidence, &ocrRaw, &rejection, &created); err != nil {
			continue
		}
		docCount++
		fmt.Fprintf(&b, "- type=%s status=%s ocr_confidence=%.1f created=%s\n", docType, docStatus, confidence, created)
		if rejection != "" {
			fmt.Fprintf(&b, "  rejection_reason: %s\n", rejection)
		}
		if len(ocrRaw) > 2 {
			// Truncate huge OCR payloads
			ocrStr := string(ocrRaw)
			if len(ocrStr) > 1200 {
				ocrStr = ocrStr[:1200] + "…"
			}
			fmt.Fprintf(&b, "  ocr_data: %s\n", ocrStr)
		}
	}
	if docCount == 0 {
		b.WriteString("- (none uploaded)\n")
	}

	return b.String(), nil
}
