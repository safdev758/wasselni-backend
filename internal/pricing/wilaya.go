// Package pricing computes Wasselni ride fares using a model
// calibrated to the Algerian market: lower base fares, modest
// per-km / per-minute rates, wilaya-specific multipliers (rent,
// fuel, traffic differ between Algiers, Oran, Tamanrasset, etc.),
// time-of-day surge (rush hours + late nights), and a traffic
// factor inferred from the ORS-reported duration vs. distance.
//
// All prices are returned in DZD and rounded to 50 DZD for UX.
package pricing

import (
	"math"
	"strings"
	"time"
)

// VehicleType identifies one of the three Wasselni tiers.
type VehicleType string

const (
	Economy VehicleType = "economy" // Wasselni Go — Logan, Symbol, Picanto…
	Plus    VehicleType = "plus"    // Wasselni Plus — newer mid-range sedans
	XL      VehicleType = "xl"      // Wasselni XL — 6+ seats, vans
)

// MinFare is the absolute floor we'll ever charge.
const MinFare = 200

// rateCard holds the per-vehicle base + per-km + per-min rates (DZD).
type rateCard struct {
	Base, PerKm, PerMin int
}

var rates = map[VehicleType]rateCard{
	Economy: {Base: 120, PerKm: 28, PerMin: 8},
	Plus:    {Base: 200, PerKm: 42, PerMin: 12},
	XL:      {Base: 320, PerKm: 58, PerMin: 16},
}

// WilayaInfo holds pricing context for one of the 58 Algerian wilayas.
// Multiplier reflects the relative cost of operating there
// (fuel availability, vehicle wear, average rent, etc.).
//
// We ship a pragmatic set of multipliers — major cities sit around 1.0,
// southern + remote wilayas push above 1.2 to account for fuel logistics
// and lower driver supply.
type WilayaInfo struct {
	Code       int
	NameEN     string
	NameAR     string
	Multiplier float64
}

// Wilayas — all 58. Multipliers are an opinionated baseline you can
// tweak via admin tools later without changing code.
var Wilayas = map[int]WilayaInfo{
	1:  {1, "Adrar", "أدرار", 1.30},
	2:  {2, "Chlef", "الشلف", 1.00},
	3:  {3, "Laghouat", "الأغواط", 1.10},
	4:  {4, "Oum El Bouaghi", "أم البواقي", 1.05},
	5:  {5, "Batna", "باتنة", 1.05},
	6:  {6, "Béjaïa", "بجاية", 1.05},
	7:  {7, "Biskra", "بسكرة", 1.10},
	8:  {8, "Béchar", "بشار", 1.25},
	9:  {9, "Blida", "البليدة", 1.00},
	10: {10, "Bouira", "البويرة", 1.00},
	11: {11, "Tamanrasset", "تمنراست", 1.40},
	12: {12, "Tébessa", "تبسة", 1.10},
	13: {13, "Tlemcen", "تلمسان", 1.00},
	14: {14, "Tiaret", "تيارت", 1.05},
	15: {15, "Tizi Ouzou", "تيزي وزو", 1.00},
	16: {16, "Algiers", "الجزائر", 1.10}, // capital — slightly higher
	17: {17, "Djelfa", "الجلفة", 1.10},
	18: {18, "Jijel", "جيجل", 1.00},
	19: {19, "Sétif", "سطيف", 1.00},
	20: {20, "Saïda", "سعيدة", 1.05},
	21: {21, "Skikda", "سكيكدة", 1.00},
	22: {22, "Sidi Bel Abbès", "سيدي بلعباس", 1.00},
	23: {23, "Annaba", "عنابة", 1.00},
	24: {24, "Guelma", "قالمة", 1.00},
	25: {25, "Constantine", "قسنطينة", 1.05},
	26: {26, "Médéa", "المدية", 1.00},
	27: {27, "Mostaganem", "مستغانم", 1.00},
	28: {28, "M'Sila", "المسيلة", 1.05},
	29: {29, "Mascara", "معسكر", 1.00},
	30: {30, "Ouargla", "ورقلة", 1.20},
	31: {31, "Oran", "وهران", 1.05},
	32: {32, "El Bayadh", "البيض", 1.15},
	33: {33, "Illizi", "إليزي", 1.40},
	34: {34, "Bordj Bou Arreridj", "برج بوعريريج", 1.00},
	35: {35, "Boumerdès", "بومرداس", 1.00},
	36: {36, "El Tarf", "الطارف", 1.00},
	37: {37, "Tindouf", "تندوف", 1.45},
	38: {38, "Tissemsilt", "تيسمسيلت", 1.05},
	39: {39, "El Oued", "الوادي", 1.15},
	40: {40, "Khenchela", "خنشلة", 1.05},
	41: {41, "Souk Ahras", "سوق أهراس", 1.00},
	42: {42, "Tipaza", "تيبازة", 1.00},
	43: {43, "Mila", "ميلة", 1.00},
	44: {44, "Aïn Defla", "عين الدفلى", 1.00},
	45: {45, "Naâma", "النعامة", 1.20},
	46: {46, "Aïn Témouchent", "عين تموشنت", 1.00},
	47: {47, "Ghardaïa", "غرداية", 1.20},
	48: {48, "Relizane", "غليزان", 1.00},
	49: {49, "El M'Ghair", "المغير", 1.20},
	50: {50, "El Meniaa", "المنيعة", 1.30},
	51: {51, "Ouled Djellal", "أولاد جلال", 1.15},
	52: {52, "Bordj Baji Mokhtar", "برج باجي مختار", 1.45},
	53: {53, "Béni Abbès", "بني عباس", 1.30},
	54: {54, "Timimoun", "تيميمون", 1.35},
	55: {55, "Touggourt", "تقرت", 1.20},
	56: {56, "Djanet", "جانت", 1.45},
	57: {57, "In Salah", "عين صالح", 1.40},
	58: {58, "In Guezzam", "عين قزام", 1.50},
}

// LookupWilaya returns wilaya info or a safe fallback (Algiers).
func LookupWilaya(code int) WilayaInfo {
	if w, ok := Wilayas[code]; ok {
		return w
	}
	return Wilayas[16]
}

// CodeFromName resolves a free-text wilaya / region label (typically
// returned by ORS Pelias or Nominatim - e.g. "Algiers", "Wilaya
// d'Alger", Arabic names, "Algiers Province") into the numeric code.
// Returns 0 when no confident match is found, so callers can decide
// whether to fall back to a coordinate-based lookup.
func CodeFromName(name string) int {
	if name == "" {
		return 0
	}
	norm := strings.ToLower(strings.TrimSpace(name))
	for _, suffix := range []string{" province", " governorate"} {
		norm = strings.TrimSuffix(norm, suffix)
	}
	for _, prefix := range []string{"wilaya d'", "wilaya de ", "wilaya ", "province de ", "province d'"} {
		norm = strings.TrimPrefix(norm, prefix)
	}
	norm = strings.TrimSpace(norm)

	aliases := map[string]int{
		"alger": 16, "algiers": 16,
		"oran": 31,
		"constantine": 25,
		"annaba": 23,
		"setif": 19, "sétif": 19,
		"bejaia": 6, "béjaïa": 6, "bejaïa": 6, "béjaia": 6,
		"tlemcen": 13,
		"blida": 9,
		"tizi ouzou": 15, "tizi-ouzou": 15,
		"batna": 5,
		"biskra": 7,
		"ouargla": 30,
		"tamanrasset": 11,
		"tipaza": 42, "tipasa": 42,
	}
	if code, ok := aliases[norm]; ok {
		return code
	}
	for _, w := range Wilayas {
		if strings.EqualFold(w.NameEN, norm) {
			return w.Code
		}
		if strings.Contains(norm, strings.ToLower(w.NameEN)) {
			return w.Code
		}
	}
	return 0
}

// FareInputs captures everything we need to compute a price.
type FareInputs struct {
	Vehicle       VehicleType
	DistanceKm    float64
	DurationMin   int
	WilayaCode    int     // 1..58
	When          time.Time // used for time-of-day surge
	TrafficFactor float64 // 1.0 = free flow; >1 = congested. Pass 1 if unknown.
}

// FareBreakdown returns every component so the UI can show "why" the
// price is what it is (transparent pricing builds trust).
type FareBreakdown struct {
	Base            int     `json:"base"`
	Distance        int     `json:"distance"`
	Time            int     `json:"time"`
	WilayaMult      float64 `json:"wilaya_multiplier"`
	TimeOfDayMult   float64 `json:"time_of_day_multiplier"`
	TrafficMult     float64 `json:"traffic_multiplier"`
	Surge           float64 `json:"surge_multiplier"` // combined
	Subtotal        int     `json:"subtotal"`         // before rounding
	Total           int     `json:"total"`            // final rounded price
	OriginalPrice   *int    `json:"original_price,omitempty"`
}

// Calculate runs the full pricing pipeline and returns a breakdown.
func Calculate(in FareInputs) FareBreakdown {
	r, ok := rates[in.Vehicle]
	if !ok {
		r = rates[Economy]
	}

	wilaya := LookupWilaya(in.WilayaCode)

	// Time-of-day surge — Algerian traffic patterns:
	//   Morning rush  07:00–09:30  → 1.20
	//   Evening rush  16:30–19:30  → 1.25
	//   Late night    23:00–05:00  → 1.15 (lower supply, safety premium)
	//   Otherwise                  → 1.00
	timeMult := 1.0
	hour := in.When.Hour()
	min := in.When.Minute()
	mins := hour*60 + min
	switch {
	case mins >= 7*60 && mins < 9*60+30:
		timeMult = 1.20
	case mins >= 16*60+30 && mins < 19*60+30:
		timeMult = 1.25
	case mins >= 23*60 || mins < 5*60:
		timeMult = 1.15
	}

	// Traffic factor — clamp to a sensible range so a glitchy ORS
	// response can't 10x a fare.
	traffic := in.TrafficFactor
	if traffic <= 0 {
		traffic = 1.0
	}
	if traffic > 1.5 {
		traffic = 1.5
	}

	combinedSurge := wilaya.Multiplier * timeMult * traffic

	base := r.Base
	dist := int(math.Round(float64(r.PerKm) * in.DistanceKm))
	tm := r.PerMin * in.DurationMin
	subtotal := int(math.Round(float64(base+dist+tm) * combinedSurge))
	total := int(math.Round(float64(subtotal)/50.0) * 50)
	if total < MinFare {
		total = MinFare
	}

	out := FareBreakdown{
		Base:          base,
		Distance:      dist,
		Time:          tm,
		WilayaMult:    wilaya.Multiplier,
		TimeOfDayMult: timeMult,
		TrafficMult:   traffic,
		Surge:         combinedSurge,
		Subtotal:      subtotal,
		Total:         total,
	}
	// If we applied any surge above 1.0, expose the un-surged price
	// so the UI can show "1.25× surge applied".
	if combinedSurge > 1.01 {
		orig := int(math.Round(float64(base+dist+tm)/50.0) * 50)
		if orig < MinFare {
			orig = MinFare
		}
		out.OriginalPrice = &orig
	}
	return out
}

// TrafficFactor estimates congestion as the ratio of ORS-reported
// duration to the free-flow expectation (~50 km/h average).
// 1.0 means free flow; 1.4 means traffic is ~40% slower than expected.
func TrafficFactor(distanceKm float64, durationMin int) float64 {
	if distanceKm <= 0 || durationMin <= 0 {
		return 1.0
	}
	expected := distanceKm / 50.0 * 60.0 // minutes at 50 km/h
	if expected <= 0 {
		return 1.0
	}
	f := float64(durationMin) / expected
	if f < 1.0 {
		return 1.0
	}
	if f > 1.5 {
		return 1.5
	}
	return f
}
