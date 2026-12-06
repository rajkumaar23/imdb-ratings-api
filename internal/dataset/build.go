package dataset

import (
	"bufio"
	"compress/gzip"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // pure-Go driver, no cgo: trivial cross-arch builds
)

// Build parses the two gzipped TSV dumps into a fresh SQLite database at
// dbPath. It builds to a temp file and renames atomically, so readers on a
// live database are never exposed to a half-built index.
func Build(ratingsPath, basicsPath, dbPath string, includeTypes []string) error {
	tmp := dbPath + ".building"
	_ = os.Remove(tmp)

	db, err := sql.Open("sqlite", tmp)
	if err != nil {
		return fmt.Errorf("open temp db: %w", err)
	}
	defer db.Close()

	if _, err := db.Exec(`
		PRAGMA journal_mode = WAL;
		PRAGMA synchronous = NORMAL;
		CREATE TABLE ratings (
			imdb_id TEXT PRIMARY KEY,
			rating  REAL NOT NULL,
			votes   INTEGER NOT NULL
		) WITHOUT ROWID;
		CREATE TABLE basics (
			imdb_id   TEXT PRIMARY KEY,
			title     TEXT NOT NULL,
			norm      TEXT NOT NULL,
			year      INTEGER NOT NULL DEFAULT 0,
			type      TEXT NOT NULL
		) WITHOUT ROWID;
		CREATE INDEX basics_norm ON basics(norm);
	`); err != nil {
		return fmt.Errorf("schema: %w", err)
	}

	if err := loadRatings(db, ratingsPath); err != nil {
		return err
	}
	if err := loadBasics(db, basicsPath, includeTypes); err != nil {
		return err
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("close temp db: %w", err)
	}
	return os.Rename(tmp, dbPath)
}

func loadRatings(db *sql.DB, path string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO ratings VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	err = eachLine(path, func(f []string) error {
		if len(f) < 3 || f[0] == "tconst" {
			return nil
		}
		_, err := stmt.Exec(f[0], f[1], f[2])
		if err != nil {
			return fmt.Errorf("insert rating %s: %w", f[0], err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}

func loadBasics(db *sql.DB, path string, includeTypes []string) error {
	keep := make(map[string]bool, len(includeTypes))
	for _, t := range includeTypes {
		keep[t] = true
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO basics VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	err = eachLine(path, func(f []string) error {
		// Columns: 0 tconst, 1 titleType, 2 primaryTitle, 3 originalTitle,
		// 4 isAdult, 5 startYear, 6 endYear, 7 runtimeMinutes, 8 genres.
		if len(f) < 8 || f[0] == "tconst" || !keep[f[1]] {
			return nil
		}
		title := f[2]
		if title == nullToken || title == "" {
			title = f[3]
		}
		if title == nullToken {
			return nil
		}
		year := parseYear(f[5])
		if _, err := stmt.Exec(f[0], title, NormalizeTitle(title), year, f[1]); err != nil {
			return fmt.Errorf("insert basic %s: %w", f[0], err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}

const nullToken = `\N`

// eachLine streams a gzip TSV, splitting on tabs. IMDb's dumps have no
// quoting or escaping, so a plain line split is both faster and more
// correct than encoding/csv (unbalanced quotes in titles make csv.Reader
// swallow newlines and silently merge rows).
func eachLine(path string, fn func(fields []string) error) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gunzip %s: %w", path, err)
	}
	defer gz.Close()

	sc := bufio.NewScanner(gz)
	sc.Buffer(make([]byte, 1<<20), 1<<20) // titles can be long; 1 MB is ample
	for sc.Scan() {
		if err := fn(strings.Split(sc.Text(), "\t")); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("scan %s: %w", path, err)
	}
	return nil
}

// NormalizeTitle lower-cases and collapses all non-alphanumeric runs to
// single spaces, so "Spider-Man: Brand New Day" and "spider man brand new
// day!" compare equal. Shared by the builder and the query side.
func NormalizeTitle(s string) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevSpace = false
		default:
			if !prevSpace {
				b.WriteRune(' ')
				prevSpace = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// parseYear reads the 4-digit start year; "\N" or junk becomes 0 (unknown).
func parseYear(s string) int {
	if len(s) < 4 || s == nullToken {
		return 0
	}
	y := 0
	for _, r := range s[:4] {
		if r < '0' || r > '9' {
			return 0
		}
		y = y*10 + int(r-'0')
	}
	return y
}

// DBPath is the canonical location of the built database inside dir.
func DBPath(dir string) string { return filepath.Join(dir, "imdb.db") }
