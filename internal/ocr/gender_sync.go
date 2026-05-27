package ocr

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/gender"
)

// syncDriverGenderFromLicense reads OCR gender from an approved license doc and verifies driver gender.
func syncDriverGenderFromLicense(ctx context.Context, db *pgxpool.Pool, driverID, docType string, ocrData map[string]interface{}) {
	if docType != "drivers_license_front" {
		return
	}
	raw, _ := ocrData["gender"].(string)
	if raw == "" {
		return
	}
	ocrGender := gender.FromOCR(raw)
	if !gender.Valid(ocrGender) {
		return
	}

	var declared string
	_ = db.QueryRow(ctx, `SELECT gender FROM drivers WHERE id=$1`, driverID).Scan(&declared)
	declared = gender.Normalize(declared)

	verified := true
	if declared != "" && declared != ocrGender {
		slog.Warn("driver gender mismatch with license OCR", "driver_id", driverID, "declared", declared, "ocr", ocrGender)
		verified = false
	}

	_, err := db.Exec(ctx,
		`UPDATE drivers SET gender=$2,
		 gender_verified=$3,
		 gender_verified_source=CASE WHEN $3 THEN 'ocr' ELSE gender_verified_source END,
		 gender_verified_at=CASE WHEN $3 THEN NOW() ELSE gender_verified_at END,
		 updated_at=NOW()
		 WHERE id=$1`,
		driverID, ocrGender, verified,
	)
	if err != nil {
		slog.Error("sync driver gender from ocr", "driver_id", driverID, "error", err)
	}
}

func ocrDataMap(raw json.RawMessage) map[string]interface{} {
	if len(raw) == 0 {
		return map[string]interface{}{}
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return map[string]interface{}{}
	}
	return m
}
