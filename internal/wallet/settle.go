package wallet

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// SettlementResult describes how a ride fare was settled at completion.
type SettlementResult struct {
	PaymentMethod string `json:"payment_method"` // cash | wallet
	Paid          bool   `json:"paid"`           // true when wallet debited or cash acknowledged
	AmountDZD     int    `json:"amount_dzd"`
	RiderBalance  int    `json:"rider_balance_dzd,omitempty"`
	Message       string `json:"message"`
}

// RiderBalance returns completed wallet credits minus debits for a rider.
func RiderBalance(ctx context.Context, tx pgx.Tx, riderID string) (int, error) {
	var bal float64
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(
			SUM(CASE type WHEN 'credit' THEN amount_dzd ELSE -amount_dzd END), 0
		)
		FROM wallet_transactions
		WHERE user_id = $1 AND status = 'completed'
	`, riderID).Scan(&bal)
	if err != nil {
		return 0, err
	}
	return int(bal), nil
}

// SettleRideFare debits rider wallet when payment_method is wallet, or records cash settlement.
func SettleRideFare(ctx context.Context, tx pgx.Tx, riderID, rideID string, amountDZD int, paymentMethod string) (*SettlementResult, error) {
	if amountDZD <= 0 {
		return &SettlementResult{
			PaymentMethod: paymentMethod,
			Paid:          true,
			AmountDZD:     0,
			Message:       "no fare to settle",
		}, nil
	}

	switch paymentMethod {
	case "wallet":
		bal, err := RiderBalance(ctx, tx, riderID)
		if err != nil {
			return nil, err
		}
		if bal < amountDZD {
			return nil, fmt.Errorf("insufficient wallet balance: have %d need %d", bal, amountDZD)
		}
		meta, _ := json.Marshal(map[string]string{"ride_id": rideID, "kind": "ride_fare"})
		_, err = tx.Exec(ctx, `
			INSERT INTO wallet_transactions (user_id, amount_dzd, type, description, reference, status, metadata)
			VALUES ($1, $2, 'debit', $3, $4, 'completed', $5)
		`, riderID, amountDZD,
			fmt.Sprintf("Ride fare %d DZD", amountDZD),
			rideID,
			meta,
		)
		if err != nil {
			return nil, err
		}
		newBal := bal - amountDZD
		return &SettlementResult{
			PaymentMethod: "wallet",
			Paid:          true,
			AmountDZD:     amountDZD,
			RiderBalance:  newBal,
			Message:       "rider wallet debited",
		}, nil

	default:
		// cash — driver collects in person; platform records trip as cash-settled
		return &SettlementResult{
			PaymentMethod: "cash",
			Paid:          true,
			AmountDZD:     amountDZD,
			Message:       "cash — collect from rider",
		}, nil
	}
}
