package admin

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/store"
)

func batmanFolder(t *testing.T, st *store.Store) {
	t.Helper()
	must(t, st.UpsertSeries(store.Series{ID: "ab", Name: "Absolute Batman (2024)", FolderPath: t.TempDir(), IssueCount: 28}))
}

func order(hits []VolumeHit) string {
	var out []string
	for _, h := range hits {
		s := h.VolumeID
		if h.Likely {
			s += "*"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

// What an earlier version looked up and stored, in the order it was wrong in,
// is put right without asking ComicVine again.
func TestInboxPutsTheLikeliestFirst(t *testing.T) {
	e := newKeyEnv(t)
	batmanFolder(t, e.st)
	var cands []enrichment.Candidate
	for i, v := range []struct{ year, n int }{{2025, 3}, {2025, 2}, {2025, 3}, {2024, 25}} {
		cands = append(cands, enrichment.NewCandidate(comicvine.Volume{ID: i + 1, Name: "Absolute Batman", StartYear: v.year, CountOfIssues: v.n}))
	}
	b, _ := json.Marshal(cands)
	must(t, e.st.SetEnrichmentState("ab", "queued", 0))
	must(t, e.st.SetEnrichmentCandidates("ab", string(b)))

	var list struct{ Items []ReviewItem }
	must(t, json.Unmarshal(e.do("GET", "/review", "").Body.Bytes(), &list))
	if len(list.Items) != 1 {
		t.Fatalf("items = %+v", list.Items)
	}
	it := list.Items[0]
	if got := order(it.Candidates); got != "4* 1 3 2" {
		t.Errorf("order = %s", got)
	}
	if it.GuessVolumeID != "4" || it.GuessYear != "2024" {
		t.Errorf("guess = %s (%s)", it.GuessVolumeID, it.GuessYear)
	}
	if len(e.site.asked()) != 0 {
		t.Errorf("asked ComicVine for %v", e.site.asked())
	}
}

// The matching data's search kept the newest 25 and left them newest first, so
// an older series of a common name wasn't among them at all.
func TestDataSearchPutsTheLikeliestFirst(t *testing.T) {
	e := newReviewEnv(t)
	batmanFolder(t, e.st)
	db, err := sql.Open("sqlite3", e.dumpPath)
	must(t, err)
	for i := range 30 {
		_, err := db.Exec(`INSERT INTO cv_volume(id, name, start_year, publisher_id, count_of_issues) VALUES (?, 'Absolute Batman', '2025', 10, 3)`, 100+i)
		must(t, err)
	}
	_, err = db.Exec(`INSERT INTO cv_volume(id, name, start_year, publisher_id, count_of_issues) VALUES (4, 'Absolute Batman', '2024', 10, 25)`)
	must(t, err)
	db.Close()

	search := func(url string) []VolumeHit {
		w := e.do("GET", url, "")
		var hits []VolumeHit
		if err := json.Unmarshal(w.Body.Bytes(), &hits); err != nil {
			t.Fatalf("%s = %d %s", url, w.Code, w.Body)
		}
		return hits
	}
	hits := search("/review/search?q=absolute+batman&series=ab")
	if len(hits) != 25 || !strings.HasPrefix(order(hits), "4* 1") {
		t.Errorf("order = %s", order(hits))
	}
	// Without a series there's nothing to weigh them by.
	if hits := search("/review/search?q=absolute+batman"); strings.Contains(order(hits), "*") || hits[0].Year != "2025" {
		t.Errorf("without a series: %s", order(hits))
	}
	if hits := search("/review/search?q=absolute+batman&series=gone"); len(hits) != 25 {
		t.Errorf("with a series that's gone: %s", order(hits))
	}
}

// The same series in both databases is one answer twice, not a close call.
func TestTheOtherDatabasesCopyIsNoRival(t *testing.T) {
	want := []enrichment.Wanted{{Name: "Absolute Batman", Year: 2024, Issues: 28}}
	hit := func(source, id string, n int) VolumeHit {
		return VolumeHit{Source: source, VolumeID: id, Name: "Absolute Batman", Year: "2024", IssueCount: n}
	}
	hits := []VolumeHit{hit(store.SourceComicVine, "4", 25), hit(store.SourceGCD, "9", 25)}
	likeliestFirst(want, hits)
	if got := order(hits); got != "4* 9" {
		t.Errorf("order = %s", got)
	}
	hits = []VolumeHit{hit(store.SourceComicVine, "4", 25), hit(store.SourceComicVine, "5", 24)}
	likeliestFirst(want, hits)
	if got := order(hits); got != "4 5" {
		t.Errorf("two alike = %s", got)
	}
}
