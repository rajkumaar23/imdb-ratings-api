// Package config loads service configuration from environment variables.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all tunables for the service.
type Config struct {
	// Port is the HTTP listen port.
	Port string
	// DatasetDir is where downloaded datasets and the built database live.
	DatasetDir string
	// DatasetBaseURL is the IMDb public dataset host.
	DatasetBaseURL string
	// RefreshInterval is how often datasets are re-fetched. IMDb publishes
	// daily; anything below 12h is wasteful and considered rude.
	RefreshInterval time.Duration
	// IncludeTypes filters title.basics (comma-separated).
	IncludeTypes []string
	// CORSAllowOrigin is a comma-separated allow-list; "*" allows all.
	CORSAllowOrigin []string
	// RateLimitRPS and RateLimitBurst configure the per-client token bucket.
	RateLimitRPS   float64
	RateLimitBurst int
	// FetchTimeout bounds a single dataset download.
	FetchTimeout time.Duration
}

// Default returns configuration with sane defaults.
func Default() Config {
	return Config{
		Port:            getEnv("PORT", "8080"),
		DatasetDir:      getEnv("DATASET_DIR", "/data"),
		DatasetBaseURL:  getEnv("DATASET_BASE_URL", "https://datasets.imdbws.com"),
		RefreshInterval: getEnvDuration("REFRESH_INTERVAL", 24*time.Hour),
		IncludeTypes:    split(getEnv("INCLUDE_TYPES", "movie,tvMovie,tvSeries,tvMiniSeries,tvShort")),
		CORSAllowOrigin: split(getEnv("CORS_ALLOW_ORIGIN", "https://www.cinemark.com")),
		RateLimitRPS:    getEnvFloat("RATE_LIMIT_RPS", 10),
		RateLimitBurst:  getEnvInt("RATE_LIMIT_BURST", 60),
		FetchTimeout:    getEnvDuration("FETCH_TIMEOUT", 15*time.Minute),
	}
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func getEnv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func getEnvInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return def
}

func getEnvFloat(k string, def float64) float64 {
	if f, err := strconv.ParseFloat(os.Getenv(k), 64); err == nil {
		return f
	}
	return def
}

func getEnvDuration(k string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(os.Getenv(k)); err == nil {
		return d
	}
	return def
}
