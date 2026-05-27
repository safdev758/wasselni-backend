package pricing

// MaxEstimateDistanceKm caps routing used for fare quotes (urban / regional rides).
const MaxEstimateDistanceKm = 100.0

// VehicleTier is the catalog entry returned to mobile clients.
// Tiers are defined in code (not the database); vehicle_type on rides stores the id.
type VehicleTier struct {
	ID          VehicleType
	Name        string
	Description string
	Seats       int
}

// VehicleCatalog is the single source of truth for ride product tiers.
var VehicleCatalog = []VehicleTier{
	{
		ID:          Economy,
		Name:        "Wasselni Go",
		Description: "Everyday ride · standard sedans (Renault Symbol, Hyundai i10…)",
		Seats:       4,
	},
	{
		ID:          Plus,
		Name:        "Wasselni Plus",
		Description: "Comfort ride · newer mid-range sedans (Dacia Logan MCV, Corolla…)",
		Seats:       4,
	},
	{
		ID:          XL,
		Name:        "Wasselni XL",
		Description: "Extra space · 6+ seats (van / SUV)",
		Seats:       6,
	},
}
