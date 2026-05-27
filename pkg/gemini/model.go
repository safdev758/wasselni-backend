package gemini

import (
	"fmt"
	"os"
)

// ModelID returns the Gemini model id (env GEMINI_MODEL, default gemini-2.0-flash).
func ModelID() string {
	if m := os.Getenv("GEMINI_MODEL"); m != "" {
		return m
	}
	return "gemini-2.5-flash"
}

// GenerateContentURL builds the v1beta generateContent endpoint for the configured model.
func GenerateContentURL() string {
	return fmt.Sprintf(
		"https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent",
		ModelID(),
	)
}
