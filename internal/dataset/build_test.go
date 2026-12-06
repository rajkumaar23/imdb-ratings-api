package dataset

import (
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/rajkumaar23/imdb-ratings-api/internal/store"
)

func writeTSV(t *testing.T, dir, name string, rows []string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	for _, r := range rows {
		gz.Write([]byte(r + "\n"))
	}
	gz.Close()
	f.Close()
	return path
}

func TestBuildAndQuery(t *testing.T) {
	dir := t.TempDir()
	ratings := writeTSV(t, dir, FileRatings, []string{
		"tconst\trating\tvotes",
		"tt17055444\t6.9\t1161",
		"tt22084616\t8.0\t327986",
	})
	basics := writeTSV(t, dir, FileBasics, []string{
		"tconst	titleType	primaryTitle	originalTitle	isAdult	startYear	endYear	runtimeMinutes	genres",
		"tt17055444	movie	Hershey	Hershey	0	2026	\\N	108	Drama",
		"tt22084616	movie	Spider-Man: Brand New Day	Spider-Man: Brand New Day	0	2026	\\N	130	Action",
		// Title with unbalanced double quotes: a csv.Reader would merge the
		// following row into this one; a TSV line-split cannot.
		"tt1111111	movie	\"Night\" at the Museum	\"Night\" at the Museum	0	2006	\\N	108	Comedy",
		"tt2222222	movie	Plain After Quote	Plain After Quote	0	2010	\\N	90	Drama",
		"tt0000001	short	Ignored Short	Ignored Short	0	1900	\\N	3	",
		"tt9999999	tvSeries	Some Show	Some Show	0	2020	\\N	45	",
	})

	dbPath := filepath.Join(dir, "imdb.db")
	if err := Build(ratings, basics, dbPath, []string{"movie", "tvSeries"}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("db not written: %v", err)
	}

	// Every kept row must survive intact — the csv.Reader bug silently
	// swallowed the row after a quoted title.
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, id := range []string{"tt17055444", "tt1111111", "tt2222222", "tt9999999"} {
		if _, err := st.RatingByIMDbID(context.Background(), id); err != nil && err != store.ErrNotFound {
			t.Fatalf("row %s missing/corrupt: %v", id, err)
		}
	}
	res, err := st.Search(context.Background(), "Plain After Quote", 0)
	if err != nil || len(res) != 1 {
		t.Fatalf("row after quoted title lost: results=%v err=%v", res, err)
	}
	if res[0].Year != 2010 {
		t.Errorf("startYear column wrong: got %d, want 2010", res[0].Year)
	}
}

func TestNormalizeTitle(t *testing.T) {
	cases := map[string]string{
		"Spider-Man: Brand New Day":  "spider man brand new day",
		"  Hershey  ":                "hershey",
		"Maatrubhumi: May War Rest in Peace": "maatrubhumi may war rest in peace",
		"Prince 3121 Las Vegas Live": "prince 3121 las vegas live",
		"!!!":                        "",
	}
	for in, want := range cases {
		if got := NormalizeTitle(in); got != want {
			t.Errorf("NormalizeTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseYear(t *testing.T) {
	cases := map[string]int{"2026": 2026, `”:`: 0, `\N`: 0, "1975": 1975, "": 0, "20x6": 0}
	for in, want := range cases {
		if got := parseYear(in); got != want {
			t.Errorf("parseYear(%q) = %d, want %d", in, got, want)
		}
	}
}
