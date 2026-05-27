package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/safdev758/wasselni-backend/internal/auth"
)

type contextKey string

const (
	UserIDKey   contextKey = "user_id"
	UserTypeKey contextKey = "user_type"
)

func Logger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		slog.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"duration", time.Since(start).String(),
			"remote", r.RemoteAddr,
		)
	})
}

func CORS(allowedOrigins string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", allowedOrigins)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, PATCH, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Allow-Credentials", "true")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func Auth(jwtSecret string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := r.Header.Get("Authorization")
			if header == "" {
				http.Error(w, `{"error":"missing authorization header"}`, http.StatusUnauthorized)
				return
			}

			parts := strings.SplitN(header, " ", 2)
			if len(parts) != 2 || parts[0] != "Bearer" {
				http.Error(w, `{"error":"invalid authorization format"}`, http.StatusUnauthorized)
				return
			}

			claims, err := auth.ValidateToken(parts[1], jwtSecret)
			if err != nil {
				http.Error(w, `{"error":"invalid or expired token"}`, http.StatusUnauthorized)
				return
			}

			ctx := context.WithValue(r.Context(), UserIDKey, claims.UserID)
			ctx = context.WithValue(ctx, UserTypeKey, claims.UserType)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func GetUserID(ctx context.Context) string {
	v, _ := ctx.Value(UserIDKey).(string)
	return v
}

func GetUserType(ctx context.Context) string {
	v, _ := ctx.Value(UserTypeKey).(string)
	return v
}

// RequireAdmin middleware ensures the authenticated user is an admin
func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userType := GetUserType(r.Context())
		if userType != "admin" {
			http.Error(w, `{"error":"admin access required"}`, http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RateLimitConfig tunes the token-bucket for a route group.
type RateLimitConfig struct {
	// Max requests allowed per window.
	Requests int
	// Window duration.
	Window time.Duration
}

type ipBucket struct {
	tokens  int
	resetAt time.Time
}

type limiter struct {
	mu      sync.Mutex
	buckets map[string]*ipBucket
	cfg     RateLimitConfig
}

// RateLimit builds a per-IP sliding-window rate limiter middleware.
// Use the convenience wrappers RateLimitAuth and RateLimitStrict for
// the standard auth and admin-login presets.
func RateLimit(cfg RateLimitConfig) func(http.Handler) http.Handler {
	l := &limiter{
		buckets: make(map[string]*ipBucket),
		cfg:     cfg,
	}
	// Background cleanup to avoid unbounded map growth.
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		for range ticker.C {
			now := time.Now()
			l.mu.Lock()
			for ip, b := range l.buckets {
				if now.After(b.resetAt) {
					delete(l.buckets, ip)
				}
			}
			l.mu.Unlock()
		}
	}()

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := realIP(r)
			now := time.Now()

			l.mu.Lock()
			b, ok := l.buckets[ip]
			if !ok || now.After(b.resetAt) {
				b = &ipBucket{tokens: l.cfg.Requests, resetAt: now.Add(l.cfg.Window)}
				l.buckets[ip] = b
			}
			if b.tokens <= 0 {
				l.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(http.StatusTooManyRequests)
				w.Write([]byte(`{"error":"too many requests"}`))
				return
			}
			b.tokens--
			l.mu.Unlock()

			next.ServeHTTP(w, r)
		})
	}
}

// RateLimitAuth applies a 10 req/min limit — suitable for OTP send/verify.
func RateLimitAuth() func(http.Handler) http.Handler {
	return RateLimit(RateLimitConfig{Requests: 10, Window: time.Minute})
}

// RateLimitStrict applies a 3 req/min limit — suitable for admin login.
func RateLimitStrict() func(http.Handler) http.Handler {
	return RateLimit(RateLimitConfig{Requests: 3, Window: time.Minute})
}

// realIP extracts the client IP, respecting X-Forwarded-For if behind a proxy.
func realIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.SplitN(xff, ",", 2)
		return strings.TrimSpace(parts[0])
	}
	ip := r.RemoteAddr
	if i := strings.LastIndex(ip, ":"); i != -1 {
		ip = ip[:i]
	}
	return ip
}
