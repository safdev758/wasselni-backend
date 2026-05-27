// Package realtime defines the WebSocket message types shared across the
// Wasselni platform. These constants must stay in sync with the TypeScript
// definitions in wsEvents.ts (rider-app / driver-app / ride_flow-admin).
package realtime

// Event type constants emitted over the WebSocket connection.
// All values are UPPER_SNAKE_CASE strings in the "type" field of every message.
const (
	// ── Ride lifecycle ────────────────────────────────────────────────────
	EventRideRequest    = "ride_request"    // driver receives a new ride offer
	EventDriverAssigned = "driver_assigned" // rider notified driver accepted
	EventPriceCounter   = "price_counter"  // driver counter-offered a price
	EventOfferAccepted  = "offer_accepted"  // rider accepted counter-offer
	EventPriceUpdate    = "ride_price_update" // rider updated their price offer
	EventRideCancelled  = "ride_cancelled"  // ride cancelled by either party
	EventRideCompleted        = "ride_completed"         // ride marked complete
	EventRidePaymentReceived  = "ride_payment_received"  // driver: rider paid fare (wallet or cash)

	// ── Location ─────────────────────────────────────────────────────────
	EventLocationUpdate = "location_update" // driver GPS tick during ride

	// ── Safety ───────────────────────────────────────────────────────────
	EventSafetyAlert  = "SAFETY_ALERT"  // ML-detected threat (audio / route)
	EventRouteChange  = "ROUTE_CHANGE"  // unexpected route deviation detected
	EventHarassment   = "HARASSMENT"    // ML-detected verbal harassment
	EventReportButton = "REPORT_BUTTON" // rider/driver pressed in-app report

	// ── Admin ────────────────────────────────────────────────────────────
	EventAdminRideUpdate = "admin_ride_update" // broadcast to admin WS clients
)
