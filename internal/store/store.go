// Package store exposes read queries over the built SQLite database.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a lookup has no match.
var ErrNotFound = errors.New("not found")

// Rating is an IMDb rating for one title.
type Rating struct {
	IMDbID string  `json:"imdbId"`
	Title  string  `json:"title,omitempty"`
	Year   int     `json:"year,omitempty"`
	Rating float64 `json:"rating"`
	Votes  int     `json:"votes"`
}

// Store is a read-only handle on a built database. Safe for concurrent use.
type Store struct{ db *sql.DB }

// Open opens dir/imdb.db read-only.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(true)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open db: %w", err)
	}
	return &Store{db: db}, nil
}

// Close releases the underlying handle.
func (s *Store) Close() error { return s.db.Close() }

// RatingByIMDbID returns the rating for an exact tt-id.
func (s *Store) RatingByIMDbID(ctx context.Context, id string) (Rating, error) {
	var r Rating
	err := s.db.QueryRowContext(ctx, `
		SELECT r.imdb_id, COALESCE(b.title, ''), COALESCE(b.year, 0), r.rating, r.votes
		FROM ratings r LEFT JOIN basics b USING (imdb_id)
		WHERE r.imdb_id = ?`, id).
		Scan(&r.IMDbID, &r.Title, &r.Year, &r.Rating, &r.Votes)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// Search finds titles by normalized title, preferring an exact match and the
// closest release year. Year 0 means "any". When the exact match finds
// nothing it falls back to a token-AND match (every query token must appear
// somewhere in the title), which absorbs cinema-listing noise such as
// duplicated words from quoted titles ('Brand New Brand New Day').
func (s *Store) Search(ctx context.Context, query string, year int) ([]Rating, error) {
	norm := normalize(query)
	if norm == "" {
		return nil, nil
	}
	if res, err := s.query(ctx, `b.norm = ?`, []any{norm}, year); err != nil || len(res) > 0 {
		return res, err
	}
	// Token-AND fallback: single-character tokens (possessive remnants like
	// the "s" in "disney's") carry no signal and cause absurd matches, so
	// they are dropped — unless they are all we have.
	seen := map[string]bool{}
	var toks []string
	for _, t := range strings.Fields(norm) {
		if t != "" && !seen[t] {
			seen[t] = true
			toks = append(toks, t)
		}
	}
	var sig []string
	for _, t := range toks {
		if len(t) > 1 {
			sig = append(sig, t)
		}
	}
	if len(sig) > 0 {
		toks = sig
	}
	conds := make([]string, 0, len(toks))
	args := make([]any, 0, len(toks))
	for _, t := range toks {
		conds = append(conds, `b.norm LIKE ?`)
		args = append(args, "%"+t+"%")
	}
	return s.query(ctx, strings.Join(conds, " AND "), args, year)
}

// query runs one basics⋈ratings lookup with the given WHERE clause.
// year > 0: rank by release-year distance (nearest first). year == 0
// (client doesn't know the year): rank by prominence instead — rating,
// then votes. "Closest to year 0" would mean oldest-first, which surfaces
// obscure same-name entries over the actual current film.
func (s *Store) query(ctx context.Context, where string, args []any, year int) ([]Rating, error) {
	var orderBy string
	if year > 0 {
		orderBy = "ABS(b.year - ?), b.year DESC"
		args = append(args, year)
	} else {
		orderBy = "COALESCE(r.rating, -1) DESC, COALESCE(r.votes, 0) DESC, b.year DESC"
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT b.imdb_id, b.title, b.year, COALESCE(r.rating, -1), COALESCE(r.votes, 0)
		FROM basics b LEFT JOIN ratings r USING (imdb_id)
		WHERE `+where+`
		ORDER BY `+orderBy+`
		LIMIT 5`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Rating
	for rows.Next() {
		var r Rating
		if err := rows.Scan(&r.IMDbID, &r.Title, &r.Year, &r.Rating, &r.Votes); err != nil {
			return nil, err
		}
		if r.Rating < 0 {
			r.Rating = 0 // unrated
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Stats reports row counts for the /v1/stats endpoint.
func (s *Store) Stats(ctx context.Context) (map[string]any, error) {
	out := map[string]any{"asOf": time.Now().UTC().Format(time.RFC3339)}
	for _, q := range []struct{ key, sql string }{
		{"ratings", `SELECT COUNT(*) FROM ratings`},
		{"titles", `SELECT COUNT(*) FROM basics`},
	} {
		var n int
		if err := s.db.QueryRowContext(ctx, q.sql).Scan(&n); err != nil {
			return nil, err
		}
		out[q.key] = n
	}
	return out, nil
}

// normalize mirrors dataset.NormalizeTitle without importing it (keeps store
// free of builder deps); behavior must stay identical.
func normalize(s string) string {
	var b []rune
	prevSpace := true
	for _, r := range toLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b = append(b, r)
			prevSpace = false
		default:
			if !prevSpace {
				b = append(b, ' ')
				prevSpace = true
			}
		}
	}
	return trimSpace(string(b))
}

func toLower(s string) string {
	out := []rune(s)
	for i, r := range out {
		if r >= 'A' && r <= 'Z' {
			out[i] = r + ('a' - 'A')
		}
	}
	return string(out)
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n') {
		end--
	}
	return s[start:end]
}
