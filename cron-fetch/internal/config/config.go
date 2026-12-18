// Package config loads CronFetch's runtime configuration from the environment.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// defaultFetchInterval is used when FETCH_INTERVAL_HOURS isn't set.
const defaultFetchInterval = time.Hour

// defaultFirecrawlMinInterval is used when FIRECRAWL_MIN_INTERVAL_HOURS isn't set.
const defaultFirecrawlMinInterval = 6 * time.Hour

// maxFirecrawlIntervalHours (one year) keeps the Duration conversion from overflowing.
const maxFirecrawlIntervalHours = 8760

// Config holds everything CronFetch reads from the environment at startup.
type Config struct {
	DatabaseURL      string
	TelegramBotToken string
	JWTSecret        string
	FetchInterval    time.Duration
	// Firecrawl fallback is disabled when FirecrawlAPIKey is empty.
	FirecrawlAPIKey string
	// FirecrawlBaseURL is the server root without /v2; empty means the default host.
	FirecrawlBaseURL     string
	FirecrawlMinInterval time.Duration
	// CORSAllowedOrigins lists the browser origins allowed to call the API.
	CORSAllowedOrigins []string
}

// Load reads .env (if present) into the process environment, then builds a Config.
func Load() (Config, error) {
	// Ignore the error: in production there may be no .env file, and real
	// env vars set by the host/container should be used instead.
	_ = godotenv.Load()

	cfg := Config{
		DatabaseURL:      os.Getenv("DATABASE_URL"),
		TelegramBotToken: os.Getenv("TELEGRAM_BOT_TOKEN"),
		JWTSecret:        os.Getenv("JWT_SECRET"),
		FetchInterval:    defaultFetchInterval,

		FirecrawlAPIKey:      strings.TrimSpace(os.Getenv("FIRECRAWL_API_KEY")),
		FirecrawlBaseURL:     strings.TrimSpace(os.Getenv("FIRECRAWL_BASE_URL")),
		FirecrawlMinInterval: defaultFirecrawlMinInterval,
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is not set")
	}
	if cfg.JWTSecret == "" {
		return Config{}, fmt.Errorf("JWT_SECRET is not set")
	}

	if raw := os.Getenv("FETCH_INTERVAL_HOURS"); raw != "" {
		hours, err := strconv.ParseFloat(raw, 64)
		if err != nil || hours <= 0 {
			return Config{}, fmt.Errorf("FETCH_INTERVAL_HOURS must be a positive number, got %q", raw)
		}
		cfg.FetchInterval = time.Duration(hours * float64(time.Hour))
	}

	if raw := strings.TrimSpace(os.Getenv("FIRECRAWL_MIN_INTERVAL_HOURS")); raw != "" {
		hours, err := strconv.ParseFloat(raw, 64)
		if err != nil || !(hours > 0 && hours <= maxFirecrawlIntervalHours) {
			return Config{}, fmt.Errorf("FIRECRAWL_MIN_INTERVAL_HOURS must be a positive number up to %d, got %q", maxFirecrawlIntervalHours, raw)
		}
		cfg.FirecrawlMinInterval = time.Duration(hours * float64(time.Hour))
	}

	for _, o := range strings.Split(os.Getenv("CORS_ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			cfg.CORSAllowedOrigins = append(cfg.CORSAllowedOrigins, o)
		}
	}

	return cfg, nil
}
