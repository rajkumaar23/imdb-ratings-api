# imdb-ratings-api

Self-hosted IMDb ratings API. Answers *"what's this movie's IMDb rating?"*
from **IMDb's own official daily datasets** — no scraping, no OMDb
staleness, no API keys, no third parties.

## Why not scrape imdb.com or use OMDb?

- `imdb.com` sits behind an AWS WAF that JS-challenges every non-browser
  client (verified: curl → 202 challenge, Go/TLS-spoof → 403, headless
  Chromium → 403). Server-side scraping is a maintenance treadmill you lose.
- OMDb's `imdbRating` is a periodic re-crawl of IMDb, so new releases sit at
  `N/A` for **days-to-weeks** after IMDb itself has a rating (observed:
  new 2026 releases showed `N/A` in OMDb while IMDb displayed live scores).
- IMDb publishes `title.ratings.tsv.gz` + `title.basics.tsv.gz` at
  [datasets.imdbws.com](https://datasets.imdbws.com) daily. Ratings here lag
  IMDb by **at most 24 h** — and vote counts are fresher than OMDb's too.

Two polite GETs per day with ETag validation and backoff against a public
S3 bucket. Nothing here touches imdb.com's HTML.

## Architecture

```
datasets.imdbws.com (S3, daily TSVs)
        |  1x/day, ETag, backoff, honest UA
        v
 internal/dataset   fetch -> stream-parse -> SQLite (atomic swap)
        v
 internal/store     read-only queries (exact tt-id, normalized title search)
        v
 internal/api       /v1/rating  /v1/search  /v1/stats  /healthz
                    CORS allow-list + per-IP token-bucket limiter
```

- `cmd/server` wires config → fetch → build → serve; keeps serving the
  previous database if a refresh fails (serve-stale).
- SQLite is `modernc.org/sqlite` (pure Go, no cgo) → trivial
  cross-architecture Docker images.
- Title search normalizes both sides (lowercase, non-alphanumeric → single
  space), so `Spider-Man: Brand New Day` matches the dataset entry.
- Datasets have no CSV quoting: the parser splits lines on tabs. Parsing
  these dumps with `encoding/csv` silently **merges rows after titles
  containing unbalanced quotes** (~16% data loss — there is a regression
  test pinning this).

## API

| Endpoint | Params | Example |
|---|---|---|
| `GET /v1/rating` | `imdb_id=tt17055444` | `{"imdbId":"tt17055444","title":"...","year":2026,"rating":6.9,"votes":1161}` |
| `GET /v1/search` | `q=<title>&y=<year>` | `{"query":"...","results":[{...}]}` (max 5, year-nearest first) |
| `GET /v1/stats` | – | row counts + build time |
| `GET /healthz` | – | liveness |

Unrated titles return `rating: 0, votes: 0`. Responses are cached
(`Cache-Control: public, max-age=3600`).

## Configuration (env)

| Var | Default | Notes |
|---|---|---|
| `PORT` | `8080` | |
| `DATASET_DIR` | `/data` | holds downloads + built `imdb.db` |
| `DATASET_BASE_URL` | `https://datasets.imdbws.com` | |
| `REFRESH_INTERVAL` | `24h` | IMDb publishes daily; don't go below 12h |
| `INCLUDE_TYPES` | `movie,tvMovie,tvSeries,tvMiniSeries,tvShort` | |
| `CORS_ALLOW_ORIGIN` | `https://www.cinemark.com` | comma list or `*` |
| `RATE_LIMIT_RPS` / `RATE_LIMIT_BURST` | `10` / `20` | per client IP token bucket |
| `FETCH_TIMEOUT` | `15m` | one dataset download |

## Run locally

```bash
go test ./...
go run ./cmd/server            # first boot downloads ~240 MB and builds (~20 s)
curl 'localhost:8080/v1/search?q=Hershey&y=2026'
```

## Container

The included GitHub Actions workflow builds multi-arch (amd64 + arm64) and
publishes to your own registry (`${{ github.repository }}`-derived).

```bash
docker build -t imdb-ratings-api .
docker run -d -p 8080:8080 -v imdb-data:/data imdb-ratings-api
# /data is a pure cache: re-derived from the datasets on every cold start
```

For Kubernetes: single-replica Deployment (Recreate), writable volume at
`/data` (emptyDir is fine — nothing to back up), readiness probe on
`/healthz`, generous startup probe for first boot (~1 min build).

## Rate-limit posture

**Outbound (toward IMDb/S3):** two conditional GETs per day per pod (ETag →
usually 304), exponential backoff x5 on failure, never parallel, honest
User-Agent. This cannot anger IMDb.

**Inbound (toward this service):** per-IP token bucket (`429` +
`Retry-After: 2`), `Cache-Control: max-age=3600` so client re-renders hit
the browser cache instead.

## Notes

- 1.74 M rated titles, ~1.3 M searchable (types filtered by
  `INCLUDE_TYPES`); built DB ≈ 350 MB, RAM < 256 MiB.
- Titles search can't find (e.g. a local promo title) → the client gets an
  empty `results` array, not an error.
