// Package api serves the HTTP surface: rating/search lookups plus health.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/rajkumaar23/imdb-ratings-api/internal/store"
)

// Server bundles the router with its dependencies.
type Server struct {
	mu       sync.RWMutex
	st       *store.Store
	asOf     time.Time // when the current db was built
	allowed  map[string]bool
	limiter  *rateLimiter
	started  time.Time
}

// New builds a Server. allowedOrigins may contain "*" to allow everything.
func New(st *store.Store, asOf time.Time, allowedOrigins []string, rps float64, burst int) *Server {
	allowed := map[string]bool{}
	for _, o := range allowedOrigins {
		allowed[o] = true
	}
	return &Server{
		st:      st,
		asOf:    asOf,
		allowed: allowed,
		limiter: newRateLimiter(rps, burst),
		started: time.Now(),
	}
}

// SwapStore hot-swaps the database after a rebuild.
func (s *Server) SwapStore(st *store.Store, asOf time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.st
	s.st, s.asOf = st, asOf
	if old != nil {
		_ = old.Close()
	}
}

// Handler returns the routed, middleware-wrapped handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/rating", s.handleRating)
	mux.HandleFunc("GET /v1/search", s.handleSearch)
	mux.HandleFunc("GET /v1/stats", s.handleStats)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	return s.withCommon(mux)
}

func (s *Server) store() *store.Store {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.st
}

func (s *Server) handleRating(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("imdb_id"))
	if !validIMDbID(id) {
		writeErr(w, http.StatusBadRequest, "imdb_id must look like tt1234567")
		return
	}
	// Cache 1h: ratings move slowly and clients poll per page view.
	w.Header().Set("Cache-Control", "public, max-age=3600")
	rot, err := s.store().RatingByIMDbID(r.Context(), id)
	if err == store.ErrNotFound {
		writeErr(w, http.StatusNotFound, "no rating for "+id)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	writeJSON(w, http.StatusOK, rot)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, http.StatusBadRequest, "q is required")
		return
	}
	year := atoiDefault(r.URL.Query().Get("y"), 0)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	res, err := s.store().Search(r.Context(), q, year)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "search failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"query": q, "results": res})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store().Stats(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "stats failed")
		return
	}
	stats["asOfBuild"] = s.buildTime().UTC().Format(time.RFC3339)
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"uptimeSec":  int(time.Since(s.started).Seconds()),
		"dbAsOf":     s.buildTime().UTC().Format(time.RFC3339),
	})
}

func (s *Server) buildTime() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.asOf
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func validIMDbID(s string) bool {
	if len(s) < 8 || s[0:2] != "tt" {
		return false
	}
	for _, r := range s[2:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return def
		}
		n = n*10 + int(r-'0')
	}
	return n
}

var _ context.Context // keep context import for future middleware signatures
