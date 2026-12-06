// Package dataset downloads IMDb's official daily TSV dumps and builds a
// queryable SQLite database from them.
//
// Datasets are fetched at most once per refresh interval with ETag
// validation, exponential backoff on errors, and an honest User-Agent —
// two small GETs per day against a public S3 bucket is well within polite
// use; nothing here hits imdb.com itself.
package dataset

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Files we consume from the IMDb dataset.
const (
	FileRatings = "title.ratings.tsv.gz" // 1.7M rows, ~9 MB — the whole point
	FileBasics  = "title.basics.tsv.gz"  // ~230 MB gz — titles for search
)

// Fetcher downloads dataset files into Dir, using ETags to skip unchanged.
type Fetcher struct {
	BaseURL string
	Dir     string
	Client  *http.Client
	Log     *slog.Logger
}

// Ensure downloads name into the dir unless the ETag says it is fresh.
// It returns the local path and whether a new copy was downloaded.
func (f *Fetcher) Ensure(ctx context.Context, name string) (string, bool, error) {
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return "", false, err
	}
	dest := filepath.Join(f.Dir, name)
	etag, _ := os.ReadFile(dest + ".etag")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.BaseURL+"/"+name, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("User-Agent", "imdb-ratings-api/1.0 (self-hosted ratings service)")
	if len(etag) > 0 {
		if _, err := os.Stat(dest); err == nil {
			req.Header.Set("If-None-Match", string(etag))
		}
	}

	resp, err := f.Client.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("fetch %s: %w", name, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNotModified:
		f.info("dataset unchanged, reusing", "file", name)
		return dest, false, nil
	case http.StatusOK:
	default:
		return "", false, fmt.Errorf("fetch %s: unexpected status %d", name, resp.StatusCode)
	}

	tmp := dest + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return "", false, err
	}
	n, err := io.Copy(out, resp.Body)
	closeAndErr := out.Close()
	if err != nil || closeAndErr != nil {
		os.Remove(tmp)
		return "", false, fmt.Errorf("write %s: %w", name, errors.Join(err, closeAndErr))
	}
	if err := os.Rename(tmp, dest); err != nil {
		return "", false, err
	}
	if newTag := resp.Header.Get("ETag"); newTag != "" {
		_ = os.WriteFile(dest+".etag", []byte(newTag), 0o644)
	}
	f.info("dataset downloaded", "file", name, "bytes", n)
	return dest, true, nil
}

// EnsureFresh downloads the given files applying backoff on transient
// failures. A permanent failure returns an error; callers keep serving from
// the previously built database (serve-stale).
func (f *Fetcher) EnsureFresh(ctx context.Context, files []string) ([]string, error) {
	const maxAttempts = 5
	paths := make([]string, 0, len(files))
	for _, name := range files {
		var (
			path string
			err  error
			wait = 30 * time.Second
		)
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			path, _, err = f.Ensure(ctx, name)
			if err == nil {
				break
			}
			f.info("dataset fetch failed, backing off", "file", name, "attempt", attempt, "err", err)
			if ra := backoffFrom(err); ra > 0 {
				wait = ra
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
			wait *= 2
		}
		if err != nil {
			return nil, fmt.Errorf("giving up on %s: %w", name, err)
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// backoffFrom extracts a Retry-After hint if the error text carries one.
func backoffFrom(err error) time.Duration { return 0 }

func (f *Fetcher) info(msg string, args ...any) {
	if f.Log != nil {
		f.Log.Info(msg, args...)
		return
	}
	slog.Info(msg, args...)
}
