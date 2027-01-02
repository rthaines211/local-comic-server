package server

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// readXLSX gives the cells of each sheet, by its name.
func readXLSX(t *testing.T, b []byte) map[string][][]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string, v any) {
		f, err := z.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := xml.NewDecoder(f).Decode(v); err != nil {
			t.Fatal(name, err)
		}
	}
	var book struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
		} `xml:"sheets>sheet"`
	}
	var shared struct {
		SI []struct {
			T string `xml:"t"`
		} `xml:"si"`
	}
	read("xl/workbook.xml", &book)
	read("xl/sharedStrings.xml", &shared)
	out := map[string][][]string{}
	for i, s := range book.Sheets {
		var page struct {
			Rows []struct {
				C []struct {
					R string `xml:"r,attr"`
					T string `xml:"t,attr"`
					V string `xml:"v"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		read(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), &page)
		for _, r := range page.Rows {
			var row []string
			for _, c := range r.C {
				for len(row) < int(c.R[0]-'A') {
					row = append(row, "")
				}
				if c.T == "s" {
					var n int
					fmt.Sscan(c.V, &n)
					c.V = shared.SI[n].T
				}
				row = append(row, c.V)
			}
			out[s.Name] = append(out[s.Name], row)
		}
	}
	return out
}

// Task 999.
func TestTheReadingHistoryAsATable(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Æon Flux/Æon Flux 001.cbz", "<Title>The &amp; Visitor</Title>")
	tagged(t, root, "Æon Flux/Æon Flux 002.cbz", "")
	tagged(t, root, "Æon Flux/Æon Flux 003.cbz", "")
	tagged(t, root, "Secret/Secret 001.cbz", "")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	at := time.Date(2026, 5, 2, 21, 30, 0, 0, time.Local)
	id := func(path string) string { return store.PathToID(path) }
	one, two, secret, sold := id("Æon Flux/Æon Flux 001.cbz"), id("Æon Flux/Æon Flux 002.cbz"), id("Secret/Secret 001.cbz"), id("Sold/Sold 009.cbz")
	for _, s := range []store.ReadingSession{
		{ComicID: one, StartedAt: at, EndedAt: at.Add(20 * time.Minute), PagesRead: 22, DurationS: 1200},
		{ComicID: one, StartedAt: at.Add(-48 * time.Hour), EndedAt: at.Add(-47 * time.Hour), PagesRead: 3, DurationS: 10},
		{ComicID: secret, StartedAt: at, EndedAt: at, PagesRead: 5, DurationS: 100},
		{ComicID: sold, StartedAt: at.Add(-time.Hour), EndedAt: at.Add(-time.Hour), PagesRead: 7, DurationS: 300},
	} {
		if _, err := srv.Store.CreateSession(s); err != nil {
			t.Fatal(err)
		}
	}
	when := at.Add(24 * time.Hour).UnixMilli()
	for _, p := range []store.Progress{
		{ComicID: one, CurrentPage: 22, TotalPages: 22, ReadAt: &when},
		{ComicID: two, CurrentPage: 4, TotalPages: 20, ReadAt: &when},
	} {
		if err := srv.Store.UpsertProgress(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := srv.Store.SetSeriesHidden([]string{"secret"}, true); err != nil {
		t.Fatal(err)
	}
	srv.AuthOff = true
	rec := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stats/table", nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "Reading") || rec.Header().Get("X-Left-Out") != "1" {
		t.Fatalf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if to := os.Getenv("TABLE_OUT"); to != "" { // to open it in another program
		_ = os.WriteFile(to, rec.Body.Bytes(), 0o644)
	}
	got := readXLSX(t, rec.Body.Bytes())
	want := map[string][][]string{
		"Reading": {
			{"Date", "Time", "Series", "Issue", "Title", "Pages", "Minutes", "File"},
			{"2026-05-02", "21:30", "Æon Flux", "1", "The & Visitor", "22", "20", "Æon Flux 001.cbz"},
			{"2026-05-02", "20:30", "Sold", "", "", "7", "5", "Sold 009.cbz"},
			{"2026-04-30", "21:30", "Æon Flux", "1", "The & Visitor", "3", "1", "Æon Flux 001.cbz"},
		},
		"Comics": {
			{"Series", "Issue", "Title", "Read", "Last Read", "Times Opened", "Pages", "Minutes", "File"},
			{"Sold", "", "", "", "2026-05-02", "1", "7", "5", "Sold 009.cbz"},
			{"Æon Flux", "1", "The & Visitor", "Yes", "2026-05-03", "2", "25", "20", "Æon Flux 001.cbz"},
			{"Æon Flux", "2", "", "Page 5 of 20", "2026-05-03", "", "", "", "Æon Flux 002.cbz"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
