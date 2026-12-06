// Command server exposes IMDb ratings from the official daily datasets as a
// small JSON API for self-hosted use (cinema listing bookmarklets, media apps).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rajkumaar23/imdb-ratings-api/internal/api"
	"github.com/rajkumaar23/imdb-ratings-api/internal/config"
	"github.com/rajkumaar23/imdb-ratings-api/internal/dataset"
	"github.com/rajkumaar23/imdb-ratings-api/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cfg := config.Default()

	if err := run(cfg, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(cfg config.Config, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fetcher := &dataset.Fetcher{
		BaseURL: cfg.DatasetBaseURL,
		Dir:     cfg.DatasetDir,
		Client:  &http.Client{Timeout: cfg.FetchTimeout},
		Log:     log,
	}

	// First boot must produce a database before we serve anything.
	if err := refresh(ctx, cfg, fetcher, log); err != nil {
		return err
	}
	srv := api.New(mustOpen(cfg, log), time.Now(), cfg.CORSAllowOrigin, cfg.RateLimitRPS, cfg.RateLimitBurst)

	go refreshLoop(ctx, cfg, fetcher, srv, log)

	httpSrv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "port", cfg.Port, "dir", cfg.DatasetDir)
		errCh <- httpSrv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpSrv.Shutdown(shutdownCtx)
}

// refreshLoop re-downloads and rebuilds on the configured interval. Failures
// are logged and the previous database keeps serving (serve-stale).
func refreshLoop(ctx context.Context, cfg config.Config, f *dataset.Fetcher, srv *api.Server, log *slog.Logger) {
	t := time.NewTicker(cfg.RefreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := refresh(ctx, cfg, f, log); err != nil {
				log.Error("refresh failed; serving stale data", "err", err)
				continue
			}
			srv.SwapStore(mustOpen(cfg, log), time.Now())
			log.Info("database refreshed")
		}
	}
}

func refresh(ctx context.Context, cfg config.Config, f *dataset.Fetcher, log *slog.Logger) error {
	paths, err := f.EnsureFresh(ctx, []string{dataset.FileRatings, dataset.FileBasics})
	if err != nil {
		return err
	}
	log.Info("building database", "ratings", paths[0], "basics", paths[1])
	start := time.Now()
	if err := dataset.Build(paths[0], paths[1], dataset.DBPath(cfg.DatasetDir), cfg.IncludeTypes); err != nil {
		return err
	}
	log.Info("build complete", "took", time.Since(start).Round(time.Second).String())
	return nil
}

func mustOpen(cfg config.Config, log *slog.Logger) *store.Store {
	st, err := store.Open(dataset.DBPath(cfg.DatasetDir))
	if err != nil {
		// Called only after a successful build; a failure here is fatal.
		log.Error("cannot open built db", "err", err)
		os.Exit(1)
	}
	return st
}
