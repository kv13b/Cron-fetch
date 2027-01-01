// Command api is the CronFetch backend entrypoint.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kv13b/Crontfetch/internal/config"
	"github.com/kv13b/Crontfetch/internal/db"
	"github.com/kv13b/Crontfetch/internal/fetcher"
	"github.com/kv13b/Crontfetch/internal/geo"
	"github.com/kv13b/Crontfetch/internal/handlers"
	"github.com/kv13b/Crontfetch/internal/jobsync"
	"github.com/kv13b/Crontfetch/internal/middleware"
	"github.com/kv13b/Crontfetch/internal/platforms"
	"github.com/kv13b/Crontfetch/internal/telegrambot"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		slog.Error("loading config", "error", err)
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("connecting to database", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	slog.Info("connected to database")

	// Before the job sync starts, so its first run already uses the recipes.
	platforms.Start(ctx, pool, 5*time.Minute)
	fetcher.SetFirecrawl(cfg.FirecrawlAPIKey, cfg.FirecrawlBaseURL, cfg.FirecrawlMinInterval)
	fetcher.SetFirecrawlStore(platforms.FirecrawlReads{Pool: pool})
	slog.Info("firecrawl fallback", "enabled", cfg.FirecrawlAPIKey != "", "min_interval", cfg.FirecrawlMinInterval)

	if cfg.TelegramBotToken == "" {
		slog.Warn("jobsync and telegram bot: disabled, TELEGRAM_BOT_TOKEN not set")
	} else {
		go runJobSync(ctx, pool, cfg)
		go telegrambot.Listen(ctx, pool, cfg.TelegramBotToken)
	}

	geocoder := geo.NewNominatim()
	// Offices imported with cmd/importplaces come first: instant and
	// independent of public servers. Areas the import doesn't cover fall
	// back to Overpass, then Photon (public servers, often overloaded).
	photon := geo.NewPhoton()
	places := geo.NewPlaces(&geo.DBSource{Pool: pool}, geo.NewOverpass(), photon)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", handlers.Health(pool))
	mux.HandleFunc("POST /signup", handlers.Signup(pool, cfg.JWTSecret))
	mux.HandleFunc("POST /login", handlers.Login(pool, cfg.JWTSecret))
	mux.Handle("GET /me", middleware.Auth(cfg.JWTSecret)(handlers.Me(pool)))
	mux.Handle("GET /me/preferences", middleware.Auth(cfg.JWTSecret)(handlers.GetPreferences(pool)))
	mux.Handle("PUT /me/preferences", middleware.Auth(cfg.JWTSecret)(handlers.UpdatePreferences(pool)))
	mux.Handle("GET /me/telegram", middleware.Auth(cfg.JWTSecret)(handlers.TelegramStatus(pool)))
	mux.Handle("POST /me/telegram/link", middleware.Auth(cfg.JWTSecret)(handlers.TelegramLink(pool, cfg.TelegramBotToken)))
	mux.Handle("DELETE /me/telegram", middleware.Auth(cfg.JWTSecret)(handlers.TelegramDisconnect(pool)))
	mux.Handle("POST /companies", middleware.Auth(cfg.JWTSecret)(handlers.CreateCompany(pool)))
	mux.Handle("GET /companies", middleware.Auth(cfg.JWTSecret)(handlers.ListCompanies(pool)))
	mux.Handle("PATCH /companies/{id}", middleware.Auth(cfg.JWTSecret)(handlers.UpdateCompany(pool)))
	mux.Handle("GET /companies/{id}/jobs", middleware.Auth(cfg.JWTSecret)(handlers.CompanyJobs(pool)))
	mux.Handle("DELETE /companies/{id}", middleware.Auth(cfg.JWTSecret)(handlers.DeleteCompany(pool)))
	mux.Handle("PUT /companies/{id}/location", middleware.Auth(cfg.JWTSecret)(handlers.SetCompanyLocation(pool, geocoder)))
	mux.Handle("GET /geocode", middleware.Auth(cfg.JWTSecret)(handlers.Geocode(geocoder)))
	mux.Handle("GET /geocode/suggest", middleware.Auth(cfg.JWTSecret)(handlers.SuggestAreas(photon)))
	mux.Handle("GET /nearby", middleware.Auth(cfg.JWTSecret)(handlers.Nearby(pool)))
	mux.Handle("GET /career-page", middleware.Auth(cfg.JWTSecret)(handlers.FindCareerPage()))
	mux.Handle("GET /nearby/places", middleware.Auth(cfg.JWTSecret)(handlers.NearbyPlaces(places)))
	mux.Handle("POST /run-now", middleware.Auth(cfg.JWTSecret)(handlers.RunNowHandler(pool, cfg.TelegramBotToken)))
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	addr := ":" + port
	slog.Info("CronFetch listening", "addr", addr)
	handler := middleware.Logging(middleware.CORS(cfg.CORSAllowedOrigins)(mux))
	if err := http.ListenAndServe(addr, handler); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

// runJobSync checks tracked companies for new matching jobs on a timer,
// starting immediately rather than waiting a full interval for the first run.
func runJobSync(ctx context.Context, pool *pgxpool.Pool, cfg config.Config) {
	slog.Info("jobsync: enabled", "interval", cfg.FetchInterval)

	ticker := time.NewTicker(cfg.FetchInterval)
	defer ticker.Stop()

	for {
		jobsync.SyncAll(ctx, pool, cfg.TelegramBotToken)
		<-ticker.C
	}
}
