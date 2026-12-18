package config

import (
	"reflect"
	"testing"
	"time"
)

func TestLoad_FirecrawlMinInterval(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("JWT_SECRET", "x")
	t.Setenv("FIRECRAWL_API_KEY", "")
	t.Setenv("FIRECRAWL_BASE_URL", "")

	tests := []struct {
		name    string
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{"unset defaults to 6h", "", 6 * time.Hour, false},
		{"fractional hours", "0.5", 30 * time.Minute, false},
		{"zero is rejected", "0", 0, true},
		{"negative is rejected", "-1", 0, true},
		{"non-number is rejected", "abc", 0, true},
		{"NaN is rejected", "NaN", 0, true},
		{"Inf is rejected", "Inf", 0, true},
		{"1e300 is rejected", "1e300", 0, true},
		{"just above cap is rejected", "8761", 0, true},
		{"cap is allowed", "8760", 8760 * time.Hour, false},
		{"surrounding spaces trimmed", " 2 ", 2 * time.Hour, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("FIRECRAWL_MIN_INTERVAL_HOURS", tt.raw)
			cfg, err := Load()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if cfg.FirecrawlMinInterval != tt.want {
				t.Errorf("FirecrawlMinInterval = %v, want %v", cfg.FirecrawlMinInterval, tt.want)
			}
			if cfg.FirecrawlAPIKey != "" || cfg.FirecrawlBaseURL != "" {
				t.Errorf("key/base URL should be empty when unset, got %q / %q", cfg.FirecrawlAPIKey, cfg.FirecrawlBaseURL)
			}
		})
	}
}

func TestLoad_FirecrawlTrimsKeyAndBaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("JWT_SECRET", "x")
	t.Setenv("FIRECRAWL_API_KEY", "  k \r")
	t.Setenv("FIRECRAWL_BASE_URL", " https://x.example ")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.FirecrawlAPIKey != "k" || cfg.FirecrawlBaseURL != "https://x.example" {
		t.Errorf("got %q / %q, want trimmed values", cfg.FirecrawlAPIKey, cfg.FirecrawlBaseURL)
	}
}

func TestLoad_CORSAllowedOrigins(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("JWT_SECRET", "x")

	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{"single origin", "https://app.example.com", []string{"https://app.example.com"}},
		{"several origins, spaces and empties ignored", " https://a.com , https://b.com,, ", []string{"https://a.com", "https://b.com"}},
		{"unset means no origins", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CORS_ALLOWED_ORIGINS", tt.raw)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !reflect.DeepEqual(cfg.CORSAllowedOrigins, tt.want) {
				t.Errorf("CORSAllowedOrigins = %#v, want %#v", cfg.CORSAllowedOrigins, tt.want)
			}
		})
	}
}
