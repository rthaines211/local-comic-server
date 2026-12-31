package admin

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// Picking an issue, and what the choices say, from a matching data file alone.
func TestPickAnIssueFromTheDataFile(t *testing.T) {
	e := newReviewEnv(t)
	db, err := sql.Open("sqlite3", e.dumpPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE cv_volume SET description = '<p>Two soldiers fall in love.</p>' WHERE id = 49019;
		UPDATE cv_issue SET person_credits = '[{"id":1,"name":"Fiona Staples","role":"artist"}]' WHERE id = 317967`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	id, comic := e.seed(t, "Saga", store.MatchStateHighConfidence, "49019", "317966")
	if hits := e.search(t, "Saga", "&series="+id); len(hits) != 1 || hits[0].Fits != 1 || hits[0].Of != 1 || hits[0].Description != "Two soldiers fall in love." {
		t.Errorf("%+v", hits)
	}
	if w := e.do("POST", "/review/"+id+"/confirm", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	at := "/comics/" + comic + "/match"
	var c IssueChoices
	if w := e.do("GET", at, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &c) != nil || c.IssueID != 317966 || len(c.Issues) != 2 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := e.do("PUT", at, `{"volume_id":49019,"issue_id":317967}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	title := func() string {
		d, err := e.st.GetIssueEnrichment(comic)
		if err != nil {
			t.Fatal(err)
		}
		return d.Title + " " + d.Creators
	}
	if got := title(); !strings.HasPrefix(got, "Chapter Two") || !strings.Contains(got, "Staples") {
		t.Error(got)
	}
	if err := e.a.Match.Apply(id); err != nil || !strings.HasPrefix(title(), "Chapter Two") {
		t.Errorf("after its series' details were written again: %s %v", title(), err)
	}
	if w := e.do("DELETE", at, ""); w.Code != 204 || !strings.HasPrefix(title(), "Chapter One") {
		t.Errorf("%d %s, then %s", w.Code, w.Body, title())
	}
}

// Two runs in a folder, with a matching data file.
func TestTwoRunsWithADataFile(t *testing.T) {
	e := newReviewEnv(t)
	db, err := sql.Open("sqlite3", e.dumpPath)
	if err != nil {
		t.Fatal(err)
	}
	for v, year := range map[int]int{1998: 1998, 2011: 2011} {
		if _, err := db.Exec(`INSERT INTO cv_volume(id, name, start_year, publisher_id, count_of_issues) VALUES (?, 'Daredevil', ?, 10, 12)`, v, fmt.Sprint(year)); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 12; i++ {
			if _, err := db.Exec(`INSERT INTO cv_issue(id, volume_id, name, issue_number, cover_date, image_url, description, person_credits, character_credits)
				VALUES (?, ?, ?, ?, ?, '', '', '[]', '[]')`, v*100+i, v, fmt.Sprintf("%d part %d", year, i), fmt.Sprint(i), fmt.Sprintf("%d-%02d-01", year, i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	db.Close()
	dir := filepath.Join(e.a.ComicDirs[0], "Daredevil")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var issues []store.Issue
	for _, year := range []string{"1998", "2011"} {
		for i := 1; i <= 2; i++ {
			name := fmt.Sprintf("Daredevil %03d (%s).cbz", i, year)
			writeTestCBZ(t, filepath.Join(dir, name), name)
			issues = append(issues, store.Issue{ID: store.PathToID("Daredevil/" + name), SeriesID: "dd", Filename: name, Number: fmt.Sprint(i), Position: len(issues)})
		}
	}
	if err := e.st.UpsertSeries(store.Series{ID: "dd", Name: "Daredevil", FolderPath: dir, IssueCount: 4, Year: 2011}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReplaceIssues("dd", issues); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Match.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	m, err := e.st.GetSeriesMatch("dd")
	if err != nil {
		t.Fatal(err)
	}
	if m.State == store.MatchStateConfirmed || m.VolumeID != "" {
		t.Errorf("%+v", m)
	}
	l := e.list(t)
	if len(l.Items) != 1 || !strings.Contains(fmt.Sprint(l.Items[0]["reason"]), "two number 1s") {
		t.Errorf("%+v", l.Items)
	}
	// Whichever someone picks, the comics of the other one don't get its titles.
	if w := e.do("POST", "/review/dd/volume", `{"source":"comicvine","volume_id":"2011"}`); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	have, err := e.st.ListIssueEnrichmentForSeries("dd")
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range issues {
		want := ""
		if strings.Contains(i.Filename, "2011") {
			want = "2011 part " + i.Number
		}
		if got := have[i.ID].Title; got != want {
			t.Errorf("%s: %q", i.Filename, got)
		}
	}
}

func writeTestCBZ(t *testing.T, path, page string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := zip.NewWriter(f)
	w, err := z.Create("001.jpg")
	if err == nil {
		_, err = w.Write([]byte(page))
	}
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
}
