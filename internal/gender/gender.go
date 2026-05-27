// Package gender normalizes self-reported and verified gender for matching.
package gender

import "strings"

const (
	Female = "female"
	Male   = "male"
)

// Normalize maps common inputs to female, male, or "".
func Normalize(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	switch s {
	case "f", "female", "woman", "women", "femme":
		return Female
	case "m", "male", "man", "men", "homme":
		return Male
	default:
		return ""
	}
}

// FromOCR maps license OCR values (e.g. M/F) to normalized gender.
func FromOCR(raw string) string {
	s := strings.TrimSpace(strings.ToUpper(raw))
	switch s {
	case "F", "FEMALE", "FEMME":
		return Female
	case "M", "MALE", "HOMME":
		return Male
	default:
		return Normalize(raw)
	}
}

func Valid(g string) bool {
	return g == Female || g == Male
}
