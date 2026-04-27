package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/safdev758/wasselni-backend/internal/auth"
	"github.com/safdev758/wasselni-backend/internal/chat"
	"github.com/safdev758/wasselni-backend/internal/config"
	"github.com/safdev758/wasselni-backend/internal/driver"
	"github.com/safdev758/wasselni-backend/internal/location"
	"github.com/safdev758/wasselni-backend/internal/middleware"
	"github.com/safdev758/wasselni-backend/internal/notification"
	"github.com/safdev758/wasselni-backend/internal/ocr"
	"github.com/safdev758/wasselni-backend/internal/rating"
	"github.com/safdev758/wasselni-backend/internal/realtime"
	"github.com/safdev758/wasselni-backend/internal/report"
	"github.com/safdev758/wasselni-backend/internal/ride"
	"github.com/safdev758/wasselni-backend/internal/user"
	"github.com/safdev758/wasselni-backend/internal/webrtc"
	"github.com/safdev758/wasselni-backend/pkg/database"
	ws "github.com/safdev758/wasselni-backend/pkg/websocket"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg := config.Load()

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

	hub := ws.NewHub()
	go hub.Run()

	// Handlers
	authH := auth.NewHandler(db, cfg.JWTSecret, cfg.JWTExpirySecs)
	userH := user.NewHandler(db)
	driverH := driver.NewHandler(db)
	rideH := ride.NewHandler(db, hub)
	chatH := chat.NewHandler(db, hub)
	ratingH := rating.NewHandler(db)
	reportH := report.NewHandler(db)
	locationH := location.NewHandler(db, cfg.MapsProvider, cfg.MapsAPIKey)
	ocrH := ocr.NewHandler(db, cfg.OCRProvider, cfg.OCRAPIKey)
	realtimeH := realtime.NewHandler(hub)
	webrtcH := webrtc.NewHandler(hub, cfg.TURNServer, cfg.TURNUser, cfg.TURNPassword)
	notifH := notification.NewHandler(db, hub)
	_ = notifH

	r := chi.NewRouter()

	// Global middleware
	r.Use(middleware.Logger)
	r.Use(middleware.CORS(cfg.AllowedOrigins))

	// Health check
	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	})

	// Public auth routes
	r.Route("/api/v1/auth", func(r chi.Router) {
		r.Post("/phone/send", authH.SendOTP)
		r.Post("/phone/verify", authH.VerifyOTP)
	})

	// Driver-specific auth
	r.Route("/api/v1/driver/auth", func(r chi.Router) {
		r.Post("/phone/send", authH.SendOTP)
		r.Post("/phone/verify", authH.VerifyOTP)
	})

	// Authenticated routes
	r.Group(func(r chi.Router) {
		r.Use(middleware.Auth(cfg.JWTSecret))

		// User (rider) profile
		r.Route("/api/v1/user", func(r chi.Router) {
			r.Get("/profile", userH.GetProfile)
			r.Put("/profile", userH.UpdateProfile)
		})

		// Driver profile & operations
		r.Route("/api/v1/driver", func(r chi.Router) {
			r.Get("/profile", driverH.GetProfile)
			r.Put("/status", driverH.UpdateStatus)
			r.Post("/onboarding/personal-info", driverH.OnboardPersonal)
			r.Post("/onboarding/vehicle-info", driverH.OnboardVehicle)
			r.Get("/earnings/today", driverH.GetEarningsToday)
			r.Get("/earnings/transactions", driverH.GetTransactions)
			r.Post("/documents/verify", ocrH.UploadAndVerify)
			r.Get("/documents", ocrH.GetDocuments)
		})

		// Rides
		r.Route("/api/v1/rides", func(r chi.Router) {
			r.Post("/estimate", rideH.Estimate)
			r.Post("/", rideH.Create)
			r.Get("/", rideH.ListRides)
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

		// Admin / Dashboard
		r.Route("/api/v1/admin", func(r chi.Router) {
			r.Get("/users", userH.List)
			r.Get("/users/{id}", userH.GetByID)
			r.Get("/drivers", driverH.List)
			r.Get("/drivers/{id}", driverH.GetByID)
			r.Get("/drivers/{driverId}/documents", ocrH.GetDocuments)
			r.Get("/rides", rideH.ListRides)
			r.Get("/rides/{id}", rideH.GetRide)
			r.Get("/reports", reportH.List)
			r.Get("/reports/{id}", reportH.GetByID)
			r.Put("/reports/{id}/resolve", reportH.Resolve)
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
