package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rajkumaar23/imdb-ratings-api/internal/dataset"
	"github.com/rajkumaar23/imdb-ratings-api/internal/store"
)

// newTestServer builds a real database from fixtures and wires the handlers.
func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	ratings := writeFixture(t, dir, dataset.FileRatings, []string{
		"tconst	rating	votes",
		"tt17055444	6.9	1161",
		"tt22084616	8.0	327986",
		"tt33764258	8.3	613386",
		"tt40919730	7.3	517",
		"tt15310694	8.6	1052",
		"tt36578708	3.9	262",
		"tt18346530	8.2	13",
		"tt25405130	8.1	8694",
	})
	basics := writeFixture(t, dir, dataset.FileBasics, []string{
		"tconst	titleType	primaryTitle	originalTitle	isAdult	startYear	endYear	runtimeMinutes",
		"tt17055444	movie	Hershey	Hershey	0	2026	\\N	108",
		"tt22084616	movie	Spider-Man: Brand New Day	Spider-Man: Brand New Day	0	2026	\\N	130",
		"tt33764258	movie	The Odyssey	The Odyssey	0	2026	\\N	175",
		"tt9999001	movie	The Odyssey	The Odyssey	0	\\N	\\N	90",
		"tt40919730	movie	Mayan: Chapter 1	Mayan: Chapter 1	0	2026	\\N	120",
		"tt15310694	movie	Mayan	Mayan	0	2024	\\N	110",
		"tt36578708	movie	Dada	Dada	0	2026	\\N	105",
		"tt18346530	movie	Dada	Dada	0	2024	\\N	98",
		"tt25405130	movie	Dada	Dada	0	2023	\\N	101",
	})
	dbPath := dataset.DBPath(dir)
	if err := dataset.Build(ratings, basics, dbPath, []string{"movie"}); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv := New(st, testTime(), []string{"https://www.cinemark.com"}, 1000, 1000)
	return srv.Handler()
}

func TestRatingLookup(t *testing.T) {
	h := newTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/v1/rating?imdb_id=tt17055444", nil)
	req.Header.Set("Origin", "https://www.cinemark.com")
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://www.cinemark.com" {
		t.Errorf("CORS header = %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["rating"].(float64) != 6.9 {
		t.Errorf("rating = %v, want 6.9", body["rating"])
	}
}

func TestRatingBadID(t *testing.T) {
	h := newTestServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/rating?imdb_id=bogus", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestSearchExactTitle(t *testing.T) {
	h := newTestServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/search?q=HERSHEY!&y=2026", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) != 1 || body.Results[0]["imdbId"] != "tt17055444" {
		t.Fatalf("unexpected results: %v", body.Results)
	}
}

func TestSearchTokenFallback(t *testing.T) {
	// Cinema listings mangle titles ("Spider-Man: "Brand New" Brand New
	// Day"); the token-AND fallback must still find the real IMDb entry.
	h := newTestServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", `/v1/search?q=Spider-Man%3A%20%22Brand%20New%22%20Brand%20New%20Day&y=2026`, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) == 0 || body.Results[0]["imdbId"] != "tt22084616" {
		t.Fatalf("token-AND fallback failed: %v", body.Results)
	}
	if got := body.Results[0]["rating"].(float64); got != 8.0 {
		t.Errorf("rating = %v, want 8.0", got)
	}
}

func TestSearchYearUnknownPrefersProminence(t *testing.T) {
	// No y param (client's year feed missing): a same-name row with an
	// unknown year and no rating must NOT outrank the rated current film.
	h := newTestServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/search?q=The+Odyssey", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) == 0 || body.Results[0]["imdbId"] != "tt33764258" {
		t.Fatalf("prominence ordering failed: %v", body.Results)
	}
}

func TestSearchExactNameYearDriftFindsRenamedTitle(t *testing.T) {
	// Cinemark shows "Mayan" (2026); IMDb lists it as "Mayan: Chapter 1".
	// The bare-name exact match belongs to an unrelated 2024 film and must
	// NOT short-circuit the search out of finding the real 2026 title.
	h := newTestServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/search?q=Mayan&y=2026", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) == 0 || body.Results[0]["imdbId"] != "tt40919730" {
		t.Fatalf("year-aware fallback failed: %v", body.Results)
	}
	if got := body.Results[0]["rating"].(float64); got != 7.3 {
		t.Errorf("rating = %v, want 7.3", got)
	}
}

func TestSearchOutOfWindowExactStillReturned(t *testing.T) {
	// Expected year far from every candidate (e.g. Cinemark release date
	// skewed): the same-name exact match must still come back rather than
	// an empty result set.
	h := newTestServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/search?q=Mayan&y=2020", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) == 0 {
		t.Fatal("out-of-window exact match was dropped; want at least one result")
	}
	if body.Results[0]["imdbId"] != "tt15310694" {
		t.Errorf("first result = %v, want the nearest same-name title tt15310694", body.Results[0]["imdbId"])
	}
}

func TestSearchYearUnknownPrefersVotesNotRating(t *testing.T) {
	// "Dada" with no y: an obscure 2024 same-name title with 13 votes at
	// 8.2 must not outrank the widely-voted entry the cinema is showing.
	h := newTestServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/search?q=Dada", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) == 0 || body.Results[0]["imdbId"] != "tt25405130" {
		t.Fatalf("vote-count prominence ordering failed: %v", body.Results)
	}
}

func TestRateLimit(t *testing.T) {
	rl := newRateLimiter(1, 3) // 1 rps, burst 3
	for i := 0; i < 3; i++ {
		if !rl.allow("1.2.3.4") {
			t.Fatalf("request %d should pass burst", i)
		}
	}
	if rl.allow("1.2.3.4") {
		t.Fatal("4th immediate request must be limited")
	}
	if !rl.allow("5.6.7.8") {
		t.Fatal("different IP has its own bucket")
	}
}
