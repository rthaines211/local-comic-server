package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// makeComics writes one comic at each root-relative path.
func makeComics(t *testing.T, root string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		createTestCBZWithPublisher(t, p, "W", "P")
	}
}

// seriesByName maps each listed series' name to its row; it fails on two rows
// with one name.
func seriesByName(t *testing.T, st *store.Store) map[string]store.Series {
	t.Helper()
	all, err := st.ListSeries()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]store.Series{}
	for _, s := range all {
		if _, dup := out[s.Name]; dup {
			t.Fatalf("two series called %q", s.Name)
		}
		out[s.Name] = s
	}
	return out
}

// Folders named in another script are series of their own, at any depth, and
// their volume folders join them.
func TestScanFoldersInOtherScripts(t *testing.T) {
	root := t.TempDir()
	makeComics(t, root,
		"ナルト/1.cbz", "ナルト/2.cbz", "ワンピース/1.cbz",
		"ナルト (2002)/1.cbz", "ワンピース (2002)/1.cbz",
		"Наруто/1.cbz", "Тинтин/1.cbz", "나루토/1.cbz", "三国/1.cbz",
		"漫画/진격/1.cbz", "漫画/Блич/1.cbz",
		"ベルセルク/Volume 1/1.cbz", "ベルセルク/Volume 2/1.cbz",
		"ドラえもん/Volume 1/1.cbz",
	)
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	for i := 0; i < 2; i++ {
		scan(t, srv, root)
		got := seriesByName(t, srv.Store)
		want := map[string]int{
			"ナルト": 2, "ワンピース": 1, "ナルト (2002)": 1, "ワンピース (2002)": 1,
			"Наруто": 1, "Тинтин": 1, "나루토": 1, "三国": 1, "진격": 1, "Блич": 1,
			"ベルセルク": 2, "ドラえもん": 1,
		}
		if len(got) != len(want) {
			t.Fatalf("scan %d: %d series, want %d: %v", i+1, len(got), len(want), got)
		}
		for name, n := range want {
			s := got[name]
			issues, _ := srv.Store.ListIssues(s.ID)
			if s.ID == "" || len(issues) != n || s.IssueCount != n {
				t.Errorf("scan %d: %s is %q with %d issues, want %d", i+1, name, s.ID, len(issues), n)
			}
			if _, err := os.Stat(filepath.Join(srv.CoverDir, "series_"+s.ID+".jpg")); err != nil {
				t.Errorf("scan %d: %s has no cover: %v", i+1, name, err)
			}
		}
	}
}

// A library an older server scanned: series it told apart keep their id and
// everything held by it; the ones it threw together come apart. Reading progress
// stays with its comic, and a comic that leaves loses the match it had as part of
// the wrong series.
func TestScanSplitsOldMergedSeries(t *testing.T) {
	root := t.TempDir()
	makeComics(t, root, "ナルト (2002)/1.cbz", "ワンピース (2002)/1.cbz", "ブリーチ (2004)/1.cbz", "進撃/1.cbz", "東京/1.cbz")
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	st := srv.Store
	// The rows as the old scanner wrote them.
	old := func(id, folder string, rels ...string) {
		if err := st.UpsertSeries(store.Series{ID: id, Name: folder, FolderPath: filepath.Join(root, folder), IssueCount: len(rels), Publisher: "P"}); err != nil {
			t.Fatal(err)
		}
		var issues []store.Issue
		for i, rel := range rels {
			issues = append(issues, store.Issue{ID: store.PathToID(rel), SeriesID: id, Filename: filepath.Base(rel), Number: "1", Position: i})
		}
		if err := st.ReplaceIssues(id, issues); err != nil {
			t.Fatal(err)
		}
		for _, iss := range issues {
			if err := st.UpsertIssueMatch(store.IssueMatch{IssueID: iss.ID, Source: store.SourceComicVine, UpstreamID: "1", State: "high_confidence"}); err != nil {
				t.Fatal(err)
			}
			if err := st.UpsertProgress(store.Progress{ComicID: iss.ID, CurrentPage: 3, TotalPages: 9}); err != nil {
				t.Fatal(err)
			}
		}
	}
	old("2002", "ナルト (2002)", "ナルト (2002)/1.cbz", "ワンピース (2002)/1.cbz")
	old("2004", "ブリーチ (2004)", "ブリーチ (2004)/1.cbz")
	old("", "東京", "東京/1.cbz", "進撃/1.cbz")

	for i := 0; i < 3; i++ {
		scan(t, srv, root)
		got := seriesByName(t, st)
		if len(got) != 5 {
			t.Fatalf("scan %d: %d series: %v", i+1, len(got), got)
		}
		if got["ナルト (2002)"].ID != "2002" || got["ブリーチ (2004)"].ID != "2004" {
			t.Errorf("scan %d: a series that had an id lost it: %q, %q", i+1, got["ナルト (2002)"].ID, got["ブリーチ (2004)"].ID)
		}
		for name, s := range got {
			issues, _ := st.ListIssues(s.ID)
			if s.ID == "" || len(issues) != 1 || issues[0].ID != store.PathToID(name+"/1.cbz") {
				t.Fatalf("scan %d: %s is %q with %v", i+1, name, s.ID, issues)
			}
			if p, err := st.GetProgress(issues[0].ID); err != nil || p.CurrentPage != 3 {
				t.Errorf("scan %d: %s lost its page: %v %v", i+1, name, p, err)
			}
			want := 1
			if name == "ワンピース (2002)" || name == "進撃" {
				want = 0
			}
			if m, _ := st.ListIssueMatchesForSeries(s.ID); len(m) != want {
				t.Errorf("scan %d: %s has %d matches, want %d", i+1, name, len(m), want)
			}
		}
	}
}
