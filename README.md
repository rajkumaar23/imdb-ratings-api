# imdb-ratings-api

Self-hosted IMDb ratings API. Answers *“what’s this movie’s IMDb rating?”* from **IMDb’s own official daily datasets** — no scraping, no OMDb staleness, no API keys, no third parties.

[![Build and publish](https://github.com/rajkumaar23/imdb-ratings-api/actions/workflows/build.yml/badge.svg)](https://github.com/rajkumaar23/imdb-ratings-api/actions/workflows/build.yml)
[![Version v1.0.0](https://img.shields.io/github/v/tag/rajkumaar23/imdb-ratings-api?label=version&color=blue)](https://github.com/rajkumaar23/imdb-ratings-api/tags)
![Go 1.24](https://img.shields.io/badge/Go-1.24-00ADD8?logo=go&logoColor=white)
![Multi-arch Docker](https://img.shields.io/badge/Docker-amd64%20%C2%B7%20arm64-2496ED?logo=docker&logoColor=white)
[![Source: IMDb datasets](https://img.shields.io/badge/Source-datasets.imdbws.com-E50914)](https://datasets.imdbws.com)

Built for self-hosted media apps, cinema listings, and local automations that need IMDb ratings without depending on a scraped page or a key-gated third-party API.

## Why not scrape imdb.com or use OMDb?

- `imdb.com` sits behind an AWS WAF that JS-challenges every non-browser client (verified: curl → 202 challenge, Go/TLS-spoof → 403, headless Chromium → 403). Server-side scraping is a maintenance treadmill you lose.
- OMDb’s `imdbRating` is a periodic re-crawl of IMDb, so new releases can sit at `N/A` for **days-to-weeks** after IMDb itself has a rating.
- IMDb publishes `title.ratings.tsv.gz` + `title.basics.tsv.gz` at [datasets.imdbws.com](https://datasets.imdbws.com) daily. Ratings here lag IMDb by **at most 24 h** — and vote counts are fresher than OMDb’s too.

The service makes two polite GETs per day with ETag validation and backoff against a public S3 bucket. Nothing here touches imdb.com’s HTML.

## Quick start

### Docker

```bash
docker run -d --name imdb-ratings-api \
  -p 8080:8080 \
  -v imdb-data:/data \
  ghcr.io/rajkumaar23/imdb-ratings-api:latest
```

First boot downloads roughly 240 MB of IMDb datasets and builds the SQLite database. Wait for readiness, then try the API:

```bash
until curl -fsS localhost:8080/healthz >/dev/null; do sleep 5; done

curl -fsS 'localhost:8080/v1/rating?imdb_id=tt0111161'
curl -fsS 'localhost:8080/v1/search?q=The+Odyssey&y=2026'
```

`/data` is a pure cache: it holds dataset downloads and the built database, and both are re-derived on a cold start if needed.

### From source

```bash
go test ./...
go run ./cmd/server
```

## API

All endpoints are GETs and return JSON.

| Endpoint | Parameters | Returns |
|---|---|---|
| `GET /v1/rating` | `imdb_id=tt17055444` | One rating object, or `400` for a malformed ID / `404` for an unknown ID |
| `GET /v1/search` | `q=<title>` and optional `y=<year>` | Up to 5 matching titles |
| `GET /v1/stats` | — | Dataset row counts and build metadata |
| `GET /healthz` | — | Liveness, uptime, and current database build time |

### Rating response shape

Values move with each daily dataset refresh:

```json
{
  "imdbId": "tt0111161",
  "title": "The Shawshank Redemption",
  "year": 1994,
  "rating": 9.3,
  "votes": 1800000
}
```

Unrated titles return `rating: 0, votes: 0`.

### Search response shape

```json
{
  "query": "The Odyssey",
  "results": [
    {
      "imdbId": "tt17055444",
      "title": "The Odyssey",
      "year": 2026,
      "rating": 0,
      "votes": 0
    }
  ]
}
```

Search behavior:

- Matching is normalized: case is ignored and runs of non-alphanumeric characters collapse to single spaces, so punctuation-heavy titles still match.
- With `y=<year>`, results are ranked by closest release year first.
- Without `y`, results are ranked by prominence: rating, then vote count, then year.
- Cinema-listing noise such as duplicated words in quoted titles falls back to a token-AND match.

## Configuration (env)

| Var | Default | Notes |
|---|---|---|
| `PORT` | `8080` | HTTP listen port |
| `DATASET_DIR` | `/data` | Holds downloads and built `imdb.db` |
| `DATASET_BASE_URL` | `https://datasets.imdbws.com` | IMDb dataset host |
| `REFRESH_INTERVAL` | `24h` | IMDb publishes daily; don’t go below 12h |
| `INCLUDE_TYPES` | `movie,tvMovie,tvSeries,tvMiniSeries,tvShort` | Comma-separated title types to keep |
| `CORS_ALLOW_ORIGIN` | `https://www.cinemark.com` | Comma list or `*`; set this to your own client origin in production |
| `RATE_LIMIT_RPS` | `10` | Sustained requests/sec per client IP |
| `RATE_LIMIT_BURST` | `60` | Burst allowance per client IP |
| `FETCH_TIMEOUT` | `15m` | Timeout for one dataset download |

## Architecture

```text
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

- `cmd/server` wires config → fetch → build → serve; keeps serving the previous database if a refresh fails (serve-stale).
- SQLite is `modernc.org/sqlite` (pure Go, no cgo), which makes cross-architecture Docker images simple.
- Datasets have no CSV quoting: the parser splits lines on tabs. Parsing these dumps with `encoding/csv` silently merges rows after titles containing unbalanced quotes — there is a regression test pinning the correct behavior.

## Container

The included GitHub Actions workflow builds multi-arch images (`linux/amd64` and `linux/arm64`) and publishes to GitHub Container Registry:

```bash
docker run -d -p 8080:8080 -v imdb-data:/data ghcr.io/rajkumaar23/imdb-ratings-api:latest
```

For Kubernetes: use a single-replica Deployment with `Recreate` strategy, a writable volume at `/data`, a readiness probe on `/healthz`, and a generous startup probe for the first dataset download/build. `emptyDir` is fine because the database is rebuilt from public datasets; nothing user-created lives in `/data`.

## Rate-limit posture

**Outbound (toward IMDb/S3):** two conditional GETs per day per pod (ETag → usually `304`), exponential backoff on failure, never parallel, honest User-Agent. This cannot anger IMDb.

**Inbound (toward this service):** per-IP token bucket (`429` + `Retry-After: 2`), plus `Cache-Control: public, max-age=3600` so client re-renders hit browser cache instead.

## Notes

- 1.74 M rated titles, ~1.3 M searchable (types filtered by `INCLUDE_TYPES`); built DB ≈ 350 MB, RAM typically < 256 MiB.
- Titles search can’t find (for example a local promo title) return an empty `results` array, not an error.
- The dataset refresh interval is deliberately conservative: IMDb’s official datasets are the source of truth, and daily is usually enough.
