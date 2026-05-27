package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	sentry "github.com/getsentry/sentry-go"
	"github.com/go-chi/chi/v5"
	"github.com/safdev758/wasselni-backend/internal/admin"
	"github.com/safdev758/wasselni-backend/internal/auth"
	"github.com/safdev758/wasselni-backend/internal/chat"
	"github.com/safdev758/wasselni-backend/internal/config"
	"github.com/safdev758/wasselni-backend/internal/driver"
	"github.com/safdev758/wasselni-backend/internal/earnings"
	"github.com/safdev758/wasselni-backend/internal/location"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	"github.com/safdev758/wasselni-backend/internal/notification"
	"github.com/safdev758/wasselni-backend/internal/ocr"
	"github.com/safdev758/wasselni-backend/internal/rating"
	"github.com/safdev758/wasselni-backend/internal/realtime"
	"github.com/safdev758/wasselni-backend/internal/report"
	"github.com/safdev758/wasselni-backend/internal/ride"
	"github.com/safdev758/wasselni-backend/internal/routing"
	"github.com/safdev758/wasselni-backend/internal/safety"
	"github.com/safdev758/wasselni-backend/internal/sms"
	"github.com/safdev758/wasselni-backend/internal/user"
	"github.com/safdev758/wasselni-backend/internal/wallet"
	"github.com/safdev758/wasselni-backend/internal/webrtc"
	"github.com/safdev758/wasselni-backend/pkg/database"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg := config.Load()

	if cfg.SentryDSN != "" {
		if err := sentry.Init(sentry.ClientOptions{
			Dsn:         cfg.SentryDSN,
			Environment: cfg.Environment,
			Release:     os.Getenv("GIT_COMMIT"),
		}); err != nil {
			slog.Warn("sentry init failed", "error", err)
		} else {
			defer sentry.Flush(2 * time.Second)
			slog.Info("sentry enabled", "env", cfg.Environment)
		}
	}

	if err := cfg.Validate(); err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	smsProvider, err := sms.New(sms.Config{
		Provider:  cfg.SMSProvider,
		Country:   cfg.SMSCountry,
		ProjectID: cfg.SMSProjectID,
		APIKey:    cfg.SMSAPIKey,
		Type:      sms.MessageType(cfg.SMSMessageType),
	})
	if err != nil {
		slog.Error("sms provider init", "error", err)
		os.Exit(1)
	}
	slog.Info("sms provider ready", "provider", smsProvider.Name())

	db, err := database.NewPool(cfg.DatabaseURL)
	if err != nil {
		slog.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := database.RunMigrations(context.Background(), db, "migrations"); err != nil {
		slog.Error("failed to run migrations", "error", err)
		os.Exit(1)
	}

	// B-6: Bootstrap the first admin account when env vars are set.
	if err := admin.EnsureSeedAdmin(
		context.Background(), db,
		cfg.AdminBootstrapEmail, cfg.AdminBootstrapPassword, "Bootstrap Admin",
	); err != nil {
		slog.Error("seed admin", "error", err)
		os.Exit(1)
	}

	hub := ws.NewHub()
	go hub.Run()

	// Routing (OpenRouteService)
	routingClient := routing.NewClient(cfg.ORSAPIKey)

	// Handlers
	authH := auth.NewHandler(db, smsProvider, cfg.JWTSecret, cfg.JWTExpirySecs)
	userH := user.NewHandler(db, cfg.UploadDir, cfg.AppBaseURL)
	driverH := driver.NewHandler(db)
	rideH := ride.NewHandler(db, hub, routingClient)
	chatH := chat.NewHandler(db, hub)
	ratingH := rating.NewHandler(db)
	reportH := report.NewHandler(db)
	locationH := location.NewHandler(db, cfg.MapsProvider, cfg.MapsAPIKey, routingClient)
	ocrH := ocr.NewHandler(db, cfg.OCRProvider, cfg.GeminiAPIKey, cfg.SkipVerification)
	realtimeH := realtime.NewHandler(hub, cfg.AllowedOrigins, cfg.JWTSecret)
	webrtcH := webrtc.NewHandler(hub, db, cfg.TURNServer, cfg.TURNUser, cfg.TURNPassword)
	notifH := notification.NewHandler(db, hub)
	safetyH := safety.NewHandler(db, hub, cfg.SafetyAudioEvidenceDir)
	adminH := admin.NewHandler(db, cfg.JWTSecret, cfg.JWTExpirySecs, cfg.Environment, cfg.AdminAppURL, cfg.GeminiAPIKey)
	walletH := wallet.NewHandler(db, cfg.ChargilySecretKey, cfg.ChargilyMode, cfg.AppBaseURL, cfg.WalletSuccessURL, cfg.WalletFailureURL)
	earningsH := earnings.NewHandler(db)

	r := chi.NewRouter()

	// Global middleware
	r.Use(middleware.Logger)
	r.Use(middleware.CORS(cfg.AllowedOrigins))

	// Chargily webhook — public (no JWT), signature verified inside handler
	r.Post("/api/v1/wallet/webhook", walletH.HandleWebhook)

	// Uploaded files (avatars, etc.)
	if err := os.MkdirAll(filepath.Join(cfg.UploadDir, "avatars"), 0o755); err != nil {
		slog.Warn("upload dir", "error", err)
	}
	r.Handle("/uploads/*", http.StripPrefix("/uploads/", http.FileServer(http.Dir(cfg.UploadDir))))

	// Health check
	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	})

	// Public auth routes — rate-limited to 10 req/min per IP
	r.Route("/api/v1/auth", func(r chi.Router) {
		r.Use(middleware.RateLimitAuth())
		r.Post("/phone/send", authH.SendOTP)
		r.Post("/phone/verify", authH.VerifyOTP)
	})

	// Driver-specific auth — same rate limit
	r.Route("/api/v1/driver/auth", func(r chi.Router) {
		r.Use(middleware.RateLimitAuth())
		r.Post("/phone/send", authH.SendOTP)
		r.Post("/phone/verify", authH.VerifyOTP)
	})

	// Public guest-accessible endpoints (no auth required).
	// Guests can preview the experience: search locations, reverse-geocode
	// their current position, and get a fare estimate before signing up.
	r.Route("/api/v1/public", func(r chi.Router) {
		r.Get("/locations/search", locationH.Search)
		r.Get("/locations/reverse", locationH.ReverseGeocode)
		r.Post("/rides/estimate", rideH.Estimate)
	})

	// Admin login / password reset — strict rate limit (3 req/min per IP)
	r.With(middleware.RateLimitStrict()).Post("/api/v1/admin/login", adminH.Login)
	r.With(middleware.RateLimitStrict()).Post("/api/v1/admin/forgot-password", adminH.ForgotPassword)
	r.With(middleware.RateLimitStrict()).Post("/api/v1/admin/reset-password", adminH.ResetPasswordWithToken)

	// Authenticated routes
	r.Group(func(r chi.Router) {
		r.Use(middleware.Auth(cfg.JWTSecret))

		// User (rider) profile
		r.Route("/api/v1/user", func(r chi.Router) {
			r.Get("/profile", userH.GetProfile)
			r.Put("/profile", userH.UpdateProfile)
			r.Post("/profile/avatar", userH.UploadAvatar)
		})

		// Driver profile & operations
		r.Route("/api/v1/driver", func(r chi.Router) {
			r.Get("/profile", driverH.GetProfile)
			r.Put("/status", driverH.UpdateStatus)
			r.Post("/onboarding/personal-info", driverH.OnboardPersonal)
			r.Post("/onboarding/vehicle-info", driverH.OnboardVehicle)
			r.Get("/earnings/today", driverH.GetEarningsToday)
			r.Get("/earnings/transactions", driverH.GetTransactions)
			r.Get("/earnings/wallet", earningsH.GetDriverWallet)
			r.Post("/earnings/withdraw", earningsH.RequestWithdraw)
			r.Get("/earnings/withdrawals", earningsH.ListDriverWithdrawals)
			r.Post("/documents/verify", ocrH.UploadAndVerify)
			r.Get("/documents", ocrH.GetDocuments)
		})

		// Rides
		r.Route("/api/v1/rides", func(r chi.Router) {
			r.Post("/estimate", rideH.Estimate)
			r.Post("/", rideH.Create)
			r.Get("/", rideH.ListRides)
			r.Get("/history", rideH.History)
			r.Get("/{id}", rideH.GetRide)
			r.Delete("/{id}", rideH.CancelRide)
			r.Post("/{id}/accept", rideH.AcceptRide)
			r.Post("/{id}/complete", rideH.CompleteRide)
			r.Put("/{id}/price", rideH.UpdateRiderPrice)
			r.Post("/{id}/counter", rideH.CounterOffer)
			r.Post("/{id}/offers/{offerId}/accept", rideH.AcceptCounterOffer)
			r.Get("/{id}/offers", rideH.GetOffers)
			r.Post("/{id}/rate", ratingH.RateRide)
			r.Post("/{id}/messages", chatH.SendMessage)
			r.Get("/{id}/messages", chatH.GetMessages)
			r.Post("/{id}/call/signal", webrtcH.Signal)
			// Safety
			r.Post("/{id}/track", safetyH.TrackGPS)
			r.Post("/{id}/safety/audio", safetyH.AnalyseAudio)
			r.Post("/{id}/safety/audio/confirm", safetyH.ConfirmAudioReport)
			r.Post("/{id}/safety/audio/dismiss", safetyH.DismissAudioPending)
			r.Post("/{id}/safety/report", safetyH.ReportButton)
		})

		// Ratings
		r.Get("/api/v1/ratings/{id}", ratingH.GetRatings)
		r.Get("/api/v1/ratings/compliments", ratingH.GetCompliments)

		// Reports
		r.Route("/api/v1/reports", func(r chi.Router) {
			r.Post("/", reportH.Create)
			r.Get("/", reportH.List)
			r.Get("/{id}", reportH.GetByID)
			r.Put("/{id}/resolve", reportH.Resolve)
		})

		// Locations
		r.Route("/api/v1/locations", func(r chi.Router) {
			r.Get("/search", locationH.Search)
			r.Get("/reverse", locationH.ReverseGeocode)
			r.Get("/saved", locationH.GetSaved)
			r.Post("/saved", locationH.SaveLocation)
			r.Delete("/saved", locationH.DeleteSaved)
		})

		// WebRTC
		r.Get("/api/v1/webrtc/ice-servers", webrtcH.GetICEServers)

		// WebSocket
		r.Get("/api/v1/ws", realtimeH.Connect)

		// Wallet (Chargily Pay)
		r.Route("/api/v1/wallet", func(r chi.Router) {
			r.Get("/balance", walletH.GetBalance)
			r.Get("/transactions", walletH.ListTransactions)
			r.Post("/topup", walletH.CreateTopup)
		})

		// Notifications (B-8)
		r.Get("/api/v1/notifications/health", notifH.HealthCheck)
		r.Route("/api/v1/notifications", func(r chi.Router) {
			r.Post("/push-token", notifH.RegisterPushToken)
			r.Get("/preferences", notifH.GetPreferences)
			r.Put("/preferences", notifH.UpdatePreferences)
		})

		// Admin / Dashboard
		r.Route("/api/v1/admin", func(r chi.Router) {
			r.Use(middleware.RequireAdmin)
			r.Get("/stats", adminH.Stats)
			r.Get("/users", userH.List)
			r.Get("/users/{id}", userH.GetByID)
			r.Get("/drivers", driverH.List)
			r.Get("/drivers/export", adminH.ExportDriversCSV)
			// More specific driver routes before GET /drivers/{id}
			r.Post("/drivers/{id}/ai-evaluate", adminH.EvaluateDriverAI)
			r.Patch("/drivers/{id}/verification", driverH.UpdateVerification)
			r.Get("/drivers/{driverId}/documents", ocrH.GetDocuments)
			r.Get("/drivers/{id}", driverH.GetByID)
			r.Get("/rides", rideH.ListRides)
			r.Get("/rides/export", adminH.ExportRidesCSV)
			r.Get("/rides/{id}", rideH.GetRide)
			r.Get("/rides/{id}/gps-tracks", rideH.AdminListGPSTracks)
			r.Patch("/rides/{id}/fare", adminH.AdjustRideFare)
			r.Post("/rides/{id}/refund", adminH.RefundRide)
			r.Get("/reports", reportH.List)
			r.Get("/reports/{id}", reportH.GetByID)
			r.Put("/reports/{id}/resolve", reportH.Resolve)
			r.Get("/revenue", adminH.Revenue)
			r.Get("/transactions", adminH.ListTransactions)
			r.Get("/payouts/weekly", earningsH.AdminWeeklyPayouts)
			r.Get("/payouts", earningsH.AdminListPayouts)
			r.Patch("/payouts/{id}/pay", earningsH.AdminMarkPayoutPaid)
			r.Patch("/payouts/{id}/reject", earningsH.AdminRejectPayout)
			r.Get("/chargily/balance", walletH.GetMerchantBalance)
			r.Get("/audit", adminH.ListAuditLogs)
			r.Get("/settings", adminH.GetSettings)
			r.Patch("/settings", adminH.UpdateSettings)
			r.Get("/profile", adminH.GetProfile)
			r.Patch("/profile", adminH.UpdateProfile)
			r.Post("/change-password", adminH.ChangePassword)
			// Safety system — admin views
			r.Get("/safety/incidents", safetyH.ListIncidents)
			r.Get("/safety/incidents/export", adminH.ExportSafetyIncidentsCSV)
			r.Get("/safety/incidents/{iid}", safetyH.GetIncident)
			r.Get("/safety/anomalies", safetyH.ListAnomalies)
			r.Put("/safety/incidents/{iid}/resolve", safetyH.ResolveIncident)
			r.Get("/safety/incidents/{iid}/audio", safetyH.GetIncidentAudio)
		})
	})

	srv := &http.Server{
		Addr:         cfg.ListenAddr(),
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		slog.Info("starting server", "addr", cfg.ListenAddr(), "env", cfg.Environment)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	slog.Info("shutting down server")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
}
