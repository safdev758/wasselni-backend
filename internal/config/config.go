package config

import (
	"fmt"
	"os"
	"strconv"
)

type Config struct {
	Port                   int
	DatabaseURL            string
	RedisURL               string
	JWTSecret              string
	JWTExpirySecs          int
	SMSProvider            string // "smssak" | "mock"
	SMSAPIKey              string // generic API key (smssak: same)
	SMSCountry             string // ISO-2 lowercase, e.g. "dz"
	SMSProjectID           string // smssak project id
	SMSMessageType         string // "sms" | "whatsapp"
	OCRProvider            string
	OCRAPIKey              string
	GeminiAPIKey           string // same key as OCR when using Google AI Studio (OCR + admin RAG)
	MapsProvider           string
	MapsAPIKey             string
	ORSAPIKey              string // OpenRouteService for routing
	TURNServer             string
	TURNUser               string
	TURNPassword           string
	Environment            string
	AllowedOrigins         string
	MaxUploadSizeMB        int
	SkipVerification       bool   // when true, drivers are auto-verified (testing/dev)
	AdminBootstrapEmail    string // seed admin email
	AdminBootstrapPassword string // seed admin password
	AdminAppURL            string // admin SPA URL for password reset links
	SentryDSN              string // optional Sentry DSN for error tracking
	ChargilySecretKey      string // Chargily Pay secret key (test_sk_… or live_sk_…)
	ChargilyMode           string // "test" | "live"
	AppBaseURL             string // publicly reachable base URL of this API (for webhooks)
	WalletSuccessURL       string // Chargily redirect after success (app deep link)
	WalletFailureURL       string // Chargily redirect after failure
	SafetyAudioEvidenceDir string // retained WAV clips when ML flags harassment/aggression
	UploadDir              string // local storage for avatars and other uploads
}

func Load() *Config {
	return &Config{
		Port:                   getEnvInt("PORT", 8080),
		DatabaseURL:            getEnv("DATABASE_URL", "postgres://wasselni:wasselni@localhost:5432/wasselni?sslmode=disable"),
		RedisURL:               getEnv("REDIS_URL", "redis://localhost:6379/0"),
		JWTSecret:              getEnv("JWT_SECRET", "wasselni-dev-secret-change-in-prod"),
		JWTExpirySecs:          getEnvInt("JWT_EXPIRY_SECS", 86400),
		SMSProvider:            getEnv("SMS_PROVIDER", "mock"),
		SMSAPIKey:              getEnv("SMS_API_KEY", ""),
		SMSCountry:             getEnv("SMS_COUNTRY", "dz"),
		SMSProjectID:           getEnv("SMS_PROJECT_ID", ""),
		SMSMessageType:         getEnv("SMS_MESSAGE_TYPE", "sms"),
		OCRProvider:            getEnv("OCR_PROVIDER", "mock"),
		OCRAPIKey:              firstEnv("OCR_API_KEY", "GEMINI_API_KEY"),
		GeminiAPIKey:           firstEnv("OCR_API_KEY", "GEMINI_API_KEY"),
		MapsProvider:           getEnv("MAPS_PROVIDER", "nominatim"),
		MapsAPIKey:             getEnv("MAPS_API_KEY", ""),
		ORSAPIKey:              getEnv("ORS_API_KEY", ""),
		TURNServer:             getEnv("TURN_SERVER", "stun:stun.l.google.com:19302"),
		TURNUser:               getEnv("TURN_USER", ""),
		TURNPassword:           getEnv("TURN_PASSWORD", ""),
		Environment:            getEnv("ENVIRONMENT", "development"),
		AllowedOrigins:         getEnv("ALLOWED_ORIGINS", "*"),
		MaxUploadSizeMB:        getEnvInt("MAX_UPLOAD_SIZE_MB", 10),
		SkipVerification:       getEnv("SKIP_VERIFICATION", "false") == "true",
		SentryDSN:              getEnv("SENTRY_DSN", ""),
		AdminBootstrapEmail:    getEnv("ADMIN_BOOTSTRAP_EMAIL", ""),
		AdminBootstrapPassword: getEnv("ADMIN_BOOTSTRAP_PASSWORD", ""),
		AdminAppURL:            getEnv("ADMIN_APP_URL", "http://localhost:5173"),
		ChargilySecretKey:      getEnv("CHARGILY_SECRET_KEY", ""),
		ChargilyMode:           getEnv("CHARGILY_MODE", "test"),
		AppBaseURL:             getEnv("APP_BASE_URL", "http://localhost:8080"),
		WalletSuccessURL:       getEnv("WALLET_SUCCESS_URL", "wasselni://wallet?status=success"),
		WalletFailureURL:       getEnv("WALLET_FAILURE_URL", "wasselni://wallet?status=failure"),
		SafetyAudioEvidenceDir: getEnv("SAFETY_AUDIO_EVIDENCE_DIR", "./data/safety_audio_evidence"),
		UploadDir:              getEnv("UPLOAD_DIR", "./data/uploads"),
	}
}

func (c *Config) ListenAddr() string {
	return fmt.Sprintf(":%d", c.Port)
}

// Validate performs production-readiness checks. Call before starting the
// server; returns a non-nil error listing every misconfiguration.
func (c *Config) Validate() error {
	if c.Environment != "production" {
		return nil
	}
	var problems []string
	if c.JWTSecret == "" || c.JWTSecret == "wasselni-dev-secret-change-in-prod" {
		problems = append(problems, "JWT_SECRET must be set to a strong value")
	}
	if c.SMSProvider == "mock" {
		problems = append(problems, "SMS_PROVIDER=mock is not allowed in production")
	}
	if c.SMSProvider == "smssak" && (c.SMSProjectID == "" || c.SMSAPIKey == "") {
		problems = append(problems, "SMS_PROJECT_ID and SMS_API_KEY are required when SMS_PROVIDER=smssak")
	}
	if c.OCRProvider == "mock" {
		problems = append(problems, "OCR_PROVIDER=mock is not allowed in production")
	}
	if c.AllowedOrigins == "*" {
		problems = append(problems, "ALLOWED_ORIGINS must not be * in production")
	}
	if c.SkipVerification {
		problems = append(problems, "SKIP_VERIFICATION must be false in production")
	}
	// B-5: Nominatim public instance violates OSM policy for commercial use.
	if c.MapsProvider == "nominatim" {
		problems = append(problems, "MAPS_PROVIDER=nominatim is not allowed in production; use mapbox, locationiq, or google")
	}
	if c.ORSAPIKey == "" {
		problems = append(problems, "ORS_API_KEY is required in production")
	}
	// B-9: Without TURN, WebRTC calls fail across NAT.
	if c.TURNUser == "" || c.TURNPassword == "" {
		problems = append(problems, "TURN_USER and TURN_PASSWORD are required in production")
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("invalid production config:\n  - %s", joinStrings(problems, "\n  - "))
}

func joinStrings(parts []string, sep string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return out
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// firstEnv returns the first non-empty env var among keys.
func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return fallback
}
