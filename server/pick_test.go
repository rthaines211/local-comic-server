package server

import (
	"archive/zip"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/internal/testpdf"
	"github.com/rthaines211/gutter-server/store"
)

var dotPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

// pack writes a zip, whatever its name says, of pages and these other files.
func pack(t *testing.T, path string, pages int, others ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for i := range pages {
		w, err := zw.Create(fmt.Sprintf("p%03d.png", i+1))
		if err != nil {
			t.Fatal(err)
		}
		w.Write(dotPNG)
	}
	for _, name := range others {
		if w, err := zw.Create(name); err != nil {
			t.Fatal(err)
		} else {
			w.Write([]byte("something"))
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func one(t *testing.T, st *store.Store, q string, args ...any) (out string) {
	t.Helper()
	if err := st.DB().QueryRow(q, args...).Scan(&out); err != nil {
		t.Errorf("%s: %v", q, err)
	}
	return out
}

func TestCBRBesideItsCBZIsListedOnce(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	at := func(name string) string { return filepath.Join(root, "Saga", name) }
	pack(t, at("Saga 001.cbr"), 20)
	pack(t, at("saga 001.CBZ"), 19) // without the scanner's page
	pack(t, at("Saga 002.cbr"), 20)
	pack(t, at("Saga 003.cbr"), 20)
	pack(t, at("Saga 003.cbz"), 12) // half of it
	pack(t, at("Saga 004.cbr"), 20)
	if err := os.WriteFile(at("Saga 004.cbz"), []byte("PK\x03\x04 cut off"), 0o644); err != nil {
		t.Fatal(err)
	}
	pack(t, at("Saga 005.zip"), 20)
	pack(t, at("Saga 005.cb7"), 20)
	for range 2 {
		mustScan(t, srv, root)
		wantLibrary(t, srv.Store, "saga: saga 001.CBZ, Saga 002.cbr, Saga 003.cbr, Saga 003.cbz, Saga 004.cbr, Saga 004.cbz, Saga 005.zip")
	}
}

// The CBZ comes later, or the CBR was listed beside it by an older version: what
// the reader did with the CBR moves on to the CBZ.
func TestCBZTakesOverFromTheCBR(t *testing.T) {
	for _, both := range []bool{false, true} {
		for _, converted := range []bool{false, true} { // by another tool, which deletes the CBR
			t.Run(fmt.Sprintf("both listed %v, converted %v", both, converted), func(t *testing.T) {
				srv, root := newTestServer(t), t.TempDir()
				st := srv.Store
				cbr, cbz := filepath.Join(root, "Saga", "Saga 001.cbr"), filepath.Join(root, "Saga", "Saga 001.cbz")
				old, now := pathToID("Saga/Saga 001.cbr"), pathToID("Saga/Saga 001.cbz")
				pack(t, cbr, 20)
				pack(t, filepath.Join(root, "Saga", "Saga 002.cbz"), 20)
				if both {
					os.WriteFile(cbz, []byte("still being copied"), 0o644)
				}
				mustScan(t, srv, root)
				if st.ComicExists(now) != both {
					t.Fatal("listed: ", library(t, st))
				}
				if both {
					exec(t, srv, `INSERT INTO reading_progress(comic_id, current_page, total_pages) VALUES (?, 2, 20)`, now)
				}
				exec(t, srv, `INSERT INTO reading_progress(comic_id, current_page, total_pages) VALUES (?, 7, 20)`, old)
				exec(t, srv, `INSERT INTO bookmarks(comic_id, page_num, note) VALUES (?, 4, 'here')`, old)
				exec(t, srv, `INSERT INTO reading_sessions(comic_id, series_id, started_at, ended_at) VALUES (?, 'saga', '2026-01-01', '2026-01-01')`, old)
				exec(t, srv, `INSERT OR REPLACE INTO issue_match(issue_id, source, upstream_id, state) VALUES (?, 'comicvine', '77', 'confirmed')`, old)
				exec(t, srv, `INSERT OR REPLACE INTO issue_enrichment(issue_id, comicvine_issue_id, title, enriched_at, manual_fields) VALUES (?, 77, 'Typed', 1, '["title"]')`, old)
				exec(t, srv, `UPDATE series SET name = 'My Saga' WHERE id = 'saga'`)
				exec(t, srv, `UPDATE series SET updated_at = '2020-01-01 00:00:00' WHERE id = 'saga'`)

				pack(t, cbz, 20)
				if converted {
					os.Remove(cbr)
				}
				for range 2 {
					mustScan(t, srv, root)
					wantLibrary(t, st, "saga: Saga 001.cbz, Saga 002.cbz")
					for q, want := range map[string]string{
						`SELECT current_page FROM reading_progress WHERE comic_id = ?`: "7",
						`SELECT note FROM bookmarks WHERE comic_id = ?`:                "here",
						`SELECT series_id FROM reading_sessions WHERE comic_id = ?`:    "saga",
						`SELECT upstream_id FROM issue_match WHERE issue_id = ?`:       "77",
						`SELECT title FROM issue_enrichment WHERE issue_id = ?`:        "Typed",
						`SELECT number FROM issues WHERE id = ?`:                       "1",
						`SELECT size > 0 FROM issues WHERE id = ?`:                     "1",
						`SELECT COUNT(*) FROM reading_progress WHERE comic_id <> ?`:    "0",
						`SELECT name FROM series WHERE id = 'saga' AND ? <> ''`:        "My Saga",
						`SELECT updated_at > '2021' FROM series WHERE ? <> ''`:         "1",
					} {
						if got := one(t, st, q, now); got != want {
							t.Errorf("%s: %s, want %s", q, got, want)
						}
					}
				}
				if converted {
					return
				}
				// And back, when the CBZ goes.
				os.Remove(cbz)
				mustScan(t, srv, root)
				wantLibrary(t, st, "saga: Saga 001.cbr, Saga 002.cbz")
				if got := one(t, st, `SELECT current_page FROM reading_progress WHERE comic_id = ?`, old); got != "7" {
					t.Errorf("page %s", got)
				}
			})
		}
	}
}

func TestZIPAndRARWithPages(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	rar, err := os.ReadFile("../archive/testdata/rar5.cbr")
	if err != nil {
		t.Fatal(err)
	}
	pack(t, filepath.Join(root, "Saga", "Saga 001.zip"), 20, "ComicInfo.txt")
	os.WriteFile(filepath.Join(root, "Saga", "Saga 002.RAR"), rar, 0o644)
	os.WriteFile(filepath.Join(root, "Saga", "Saga 003.part1.rar"), rar, 0o644)
	os.WriteFile(filepath.Join(root, "Saga", "Saga 004.zip"), []byte("broken"), 0o644)
	pack(t, filepath.Join(root, "Papers", "taxes.zip"), 2, "a.pdf", "b.docx")
	pack(t, filepath.Join(root, "Loose.zip"), 20)
	for range 2 {
		mustScan(t, srv, root)
		wantLibrary(t, srv.Store, "saga: Saga 001.zip, Saga 002.RAR", "loose: Loose.zip")
	}
	// They open.
	for _, p := range []string{"Saga/Saga 001.zip", "Saga/Saga 002.RAR"} {
		path, err := srv.resolveComicPath(pathToID(p))
		if err != nil {
			t.Fatal(err)
		}
		r, err := archive.Open(path)
		if err != nil || r.PageCount() < 4 {
			t.Fatalf("%s: %v", p, err)
		}
		r.Close()
	}
	// A listed one that gets damaged stays, with its place; one that turns into
	// something else goes, and comes back with its place.
	addUserRows(t, srv.Store)
	os.WriteFile(filepath.Join(root, "Saga", "Saga 001.zip"), []byte("damaged"), 0o644)
	mustScan(t, srv, root)
	wantRows(t, srv.Store, "saga", 2)
	pack(t, filepath.Join(root, "Loose.zip"), 0, "a.pdf")
	for range 2 {
		mustScan(t, srv, root)
		wantLibrary(t, srv.Store, "saga: Saga 001.zip, Saga 002.RAR")
	}
	pack(t, filepath.Join(root, "Loose.zip"), 21)
	mustScan(t, srv, root)
	wantRows(t, srv.Store, "loose", 1)
}

func TestDocumentsStayOut(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	at := func(name string) string { return filepath.Join(root, name) }
	addComics(t, root, "Saga/Saga 001.cbz")
	os.Mkdir(at("Bills"), 0o755)
	comic := []testpdf.Page{{W: 600, H: 900, R: 1}, {W: 600, H: 900, B: 1}}
	testpdf.Write(t, at("Saga/Saga 002.pdf"), comic...)

	// An older version listed them all.
	SetListAllPDFs(true)
	defer SetListAllPDFs(false)
	for _, name := range []string{"Saga/manual.pdf", "Bills/january.pdf", "Bills/february.pdf"} {
		testpdf.WriteText(t, at(name), 3, 30)
	}
	mustScan(t, srv, root)
	if got := strings.Join(library(t, srv.Store), "\n"); !strings.Contains(got, "manual.pdf") || !strings.Contains(got, "january.pdf") {
		t.Fatal(got)
	}
	exec(t, srv, `INSERT INTO reading_progress(comic_id, current_page, total_pages) VALUES (?, 1, 3)`, pathToID("Bills/february.pdf"))

	SetListAllPDFs(false)
	snap := mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz, Saga 002.pdf", "bills: february.pdf") // the one someone reads stays
	if got := fmt.Sprint(snap); strings.Contains(got, "february.pdf: it") || !strings.Contains(got, "january.pdf: it doesn't look like a comic") {
		t.Errorf("not said: %s", got)
	}
	exec(t, srv, `DELETE FROM reading_progress`)
	for range 2 { // it doesn't come and go
		mustScan(t, srv, root)
		wantLibrary(t, srv.Store, "saga: Saga 001.cbz, Saga 002.pdf")
		if err := restoreReturned(srv.Store, nil); err != nil {
			t.Fatal(err)
		}
		wantLibrary(t, srv.Store, "saga: Saga 001.cbz, Saga 002.pdf")
	}
	// A series someone named is theirs.
	SetListAllPDFs(true)
	mustScan(t, srv, root)
	exec(t, srv, `UPDATE series SET name = 'House' WHERE id = 'bills'`)
	SetListAllPDFs(false)
	if s, err := srv.Store.GetSeries("bills"); err != nil || !store.NameTyped(s) {
		t.Skipf("a typed name is kept another way: %+v, %v", s, err)
	}
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz, Saga 002.pdf", "bills: february.pdf, january.pdf")
}

func TestLooksOnceUntilTheFileChanges(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	bill, papers := filepath.Join(root, "bill.pdf"), filepath.Join(root, "papers.zip")
	addComics(t, root, "Saga/Saga 001.cbz")
	testpdf.WriteText(t, bill, 1, 20)
	pack(t, papers, 0, "a.docx")
	mustScan(t, srv, root)
	looks, err := srv.Store.FileLooks()
	if err != nil || len(looks) != 2 || !looks[bill].LeftOut || !looks[papers].LeftOut {
		t.Fatalf("%+v, %v", looks, err)
	}
	// Same size and time, so not looked into again; then it changes.
	fi, _ := os.Stat(bill)
	testpdf.Write(t, bill+".new", testpdf.Page{W: 600, H: 900, R: 1})
	b, _ := os.ReadFile(bill + ".new")
	os.Remove(bill + ".new")
	b = append(b, []byte(strings.Repeat(" ", int(fi.Size())-len(b)))...)
	os.WriteFile(bill, b, 0o644)
	os.Chtimes(bill, fi.ModTime(), fi.ModTime())
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz")
	os.Chtimes(bill, time.Now(), time.Now().Add(time.Minute))
	os.Remove(papers)
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz", "bill: bill.pdf")
	if looks, _ := srv.Store.FileLooks(); len(looks) != 1 || looks[bill].LeftOut {
		t.Errorf("%+v", looks)
	}
}
