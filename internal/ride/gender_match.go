package ride

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/safdev758/wasselni-backend/internal/gender"
)

var (
	errWomenOnlyRider       = errors.New("women-only rides require a female rider profile")
	errWomenOnlyDriver      = errors.New("only verified female drivers can take this ride")
	errDriverGenderRequired = errors.New("set your gender in onboarding before accepting rides")
)

func riderCanBookWomenOnly(ctx context.Context, db *pgxpool.Pool, riderID string) error {
	var g string
	var verified bool
	err := db.QueryRow(ctx,
		`SELECT gender, gender_verified FROM users WHERE id=$1`, riderID,
	).Scan(&g, &verified)
	if err != nil {
		return err
	}
	if gender.Normalize(g) != gender.Female {
		return errWomenOnlyRider
	}
	// Self-declared female is enough for booking; stricter checks can require verified.
	_ = verified
	return nil
}

func driverEligibleForWomenOnly(ctx context.Context, db *pgxpool.Pool, driverID string, womenOnly bool) error {
	if !womenOnly {
		return nil
	}
	var g string
	var verified bool
	err := db.QueryRow(ctx,
		`SELECT gender, gender_verified FROM drivers WHERE id=$1`, driverID,
	).Scan(&g, &verified)
	if err != nil {
		return err
	}
	if gender.Normalize(g) == "" {
		return errDriverGenderRequired
	}
	if gender.Normalize(g) != gender.Female || !verified {
		return errWomenOnlyDriver
	}
	return nil
}

func writeGenderHTTPError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, errWomenOnlyRider):
		http.Error(w, `{"error":"women-only rides require a female rider profile"}`, http.StatusForbidden)
		return true
	case errors.Is(err, errWomenOnlyDriver), errors.Is(err, errDriverGenderRequired):
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusForbidden)
		return true
	}
	return false
}
