package server

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// A comic whose file is away for a scan gets back all it had.
func TestComicAwayForOneScan(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	for _, n := range []string{"1", "2", "3"} {
		addComic(t, root, "Saga/Saga 00"+n+".cbz", "saga"+n)
	}
	mustScan(t, srv, root)
	fillRows(t, srv.Store)
	want := dumpRows(t, srv.Store)

	move(t, root, "Saga/Saga 002.cbz", "../away.cbz")
	mustScan(t, srv, root)
	if issues, _ := srv.Store.ListIssues("saga"); len(issues) != 2 {
		t.Fatalf("%d issues with one away", len(issues))
	}
	mustScan(t, srv, root) // and one more
	move(t, root, "../away.cbz", "Saga/Saga 002.cbz")
	mustScan(t, srv, root)
	if got := dumpRows(t, srv.Store); got != want {
		t.Errorf("back:\n%s\nwant:\n%s", got, want)
	}
	if n := count(t, srv.Store, `SELECT COUNT(*) FROM removed_issues`); n != 0 {
		t.Errorf("%d still kept", n)
	}
	if n := count(t, srv.Store, `SELECT COUNT(*) FROM enrichment_state WHERE refresh_at > 0`); n != 0 {
		t.Error("looked up again though its match is back")
	}
}

func count(t *testing.T, st *store.Store, q string) (n int) {
	t.Helper()
	if err := st.DB().QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The whole folder goes after the comic did, and all of it comes back.
func TestComicThenSeriesAway(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	for _, f := range []string{"Saga/Saga 001.cbz", "Saga/Saga 002.cbz", "Bone/Bone 001.cbz"} {
		addComic(t, root, f, f)
	}
	mustScan(t, srv, root)
	fillRows(t, srv.Store)
	want := dumpRows(t, srv.Store)
	move(t, root, "Saga/Saga 002.cbz", "../2.cbz")
	mustScan(t, srv, root)
	move(t, root, "Saga", "../Saga")
	mustScan(t, srv, root)
	move(t, root, "../Saga", "Saga")
	move(t, root, "../2.cbz", "Saga/Saga 002.cbz")
	mustScan(t, srv, root)
	if got := dumpRows(t, srv.Store); got != want {
		t.Errorf("back:\n%s\nwant:\n%s", got, want)
	}
}

// The series got another match meanwhile: what the old one said stays away,
// what was typed comes back, and the comic is looked up.
func TestComicBackInARematchedSeries(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Saga/Saga 002.cbz", "b")
	mustScan(t, srv, root)
	fillRows(t, srv.Store)
	mustExec(t, srv.Store, `UPDATE enrichment_state SET status = 'enriched'`)
	id := pathToID("Saga/Saga 002.cbz")
	mustExec(t, srv.Store, `UPDATE issue_enrichment SET summary = 'of the match', cover_date = '1999-01-02'`)
	move(t, root, "Saga/Saga 002.cbz", "../away.cbz")
	mustScan(t, srv, root)
	mustExec(t, srv.Store, `UPDATE series_enrichment SET comicvine_volume_id = 10`)
	move(t, root, "../away.cbz", "Saga/Saga 002.cbz")
	mustScan(t, srv, root)
	e, err := srv.Store.GetIssueEnrichment(id)
	if err != nil || e.VineID != 0 || e.Summary != "" || e.CoverDate != "" || !strings.HasPrefix(e.Title, "T ") {
		t.Errorf("%+v, %v", e, err)
	}
	if n := count(t, srv.Store, `SELECT COUNT(*) FROM issue_match WHERE issue_id = '`+id+`'`); n != 0 {
		t.Error("the old match is back")
	}
	if n := count(t, srv.Store, `SELECT COUNT(*) FROM issues WHERE number = 'n1' AND format = 'hc'`); n != 1 {
		t.Error("typed number or format is gone")
	}
	if n := count(t, srv.Store, `SELECT COUNT(*) FROM enrichment_state WHERE refresh_at > 0`); n != 1 {
		t.Error("not looked up")
	}
}

func TestAwayComicIsForgottenAfterAMonth(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Saga/Saga 002.cbz", "b")
	mustScan(t, srv, root)
	move(t, root, "Saga/Saga 002.cbz", filepath.Join("..", "away.cbz"))
	mustScan(t, srv, root)
	for _, c := range []struct{ days, want int }{{29, 1}, {31, 0}} {
		if err := srv.Store.ForgetRemoved(time.Now().AddDate(0, 0, c.days)); err != nil {
			t.Fatal(err)
		}
		if n := count(t, srv.Store, `SELECT COUNT(*) FROM removed_issues`); n != c.want {
			t.Errorf("after %d days %d kept, want %d", c.days, n, c.want)
		}
	}
}
