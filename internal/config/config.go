package config

import (
	"fmt"
	"os"
	"strconv"
)

type Config struct {
	Port            int
	DatabaseURL     string
	RedisURL        string
	JWTSecret       string
	JWTExpirySecs   int
	SMSProvider     string
	SMSAPIKey       string
	OCRProvider     string
	OCRAPIKey       string
	MapsProvider    string
	MapsAPIKey      string
	TURNServer      string
	TURNUser        string
	TURNPassword    string
	Environment     string
	AllowedOrigins  string
	MaxUploadSizeMB int
}

func Load() *Config {
	return &Config{
		Port:            getEnvInt("PORT", 8080),
		DatabaseURL:     getEnv("DATABASE_URL", "postgres://wasselni:wasselni@localhost:5432/wasselni?sslmode=disable"),
		RedisURL:        getEnv("REDIS_URL", "redis://localhost:6379/0"),
		JWTSecret:       getEnv("JWT_SECRET", "wasselni-dev-secret-change-in-prod"),
		JWTExpirySecs:   getEnvInt("JWT_EXPIRY_SECS", 86400),
		SMSProvider:     getEnv("SMS_PROVIDER", "mock"),
		SMSAPIKey:       getEnv("SMS_API_KEY", ""),
		OCRProvider:     getEnv("OCR_PROVIDER", "mock"),
		OCRAPIKey:       getEnv("OCR_API_KEY", ""),
		MapsProvider:    getEnv("MAPS_PROVIDER", "nominatim"),
		MapsAPIKey:      getEnv("MAPS_API_KEY", ""),
		TURNServer:      getEnv("TURN_SERVER", "stun:stun.l.google.com:19302"),
		TURNUser:        getEnv("TURN_USER", ""),
		TURNPassword:    getEnv("TURN_PASSWORD", ""),
		Environment:     getEnv("ENVIRONMENT", "development"),
		AllowedOrigins:  getEnv("ALLOWED_ORIGINS", "*"),
		MaxUploadSizeMB: getEnvInt("MAX_UPLOAD_SIZE_MB", 10),
	}
}

func (c *Config) ListenAddr() string {
	return fmt.Sprintf(":%d", c.Port)
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return fallback
}
