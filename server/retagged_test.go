package server

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// info writes a comic with these details, of one page unless more are given.
func info(t *testing.T, root, rel, details string, pages ...int) {
	t.Helper()
	path := filepath.Join(root, rel)
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, _ := zw.CreateHeader(&zip.FileHeader{Name: "ComicInfo.xml"}) // stored, so sizes are plain
	fmt.Fprintf(w, "<ComicInfo>%s</ComicInfo>", details)
	for n := range append(pages, 1)[0] {
		p, _ := zw.Create(fmt.Sprintf("%d.jpg", n+1))
		p.Write([]byte("not a picture"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

// says is what the library shows of a series: "writer | artist | publisher | year | genres | numbers".
func says(t *testing.T, srv *Server, id string) string {
	t.Helper()
	var d SeriesDetailResponse
	call(t, srv, "GET", "/library/"+id, "", &d)
	var nums []string
	for _, i := range d.Issues {
		nums = append(nums, i.Number)
	}
	return fmt.Sprintf("%s | %s | %s | %d | %s | %s", d.Writer, d.Penciller, d.Publisher, d.Year, strings.Join(d.Genres, "+"), strings.Join(nums, ","))
}

func wantSays(t *testing.T, srv *Server, id, want string) {
	t.Helper()
	if got := says(t, srv, id); got != want {
		t.Errorf("shows %s\nwant  %s", got, want)
	}
}

const wrong = "<Writer>Wrong Writer</Writer><Penciller>A</Penciller><Publisher>Marvel</Publisher><Year>1999</Year><Genre>Crime</Genre><Number>4</Number>"
const right = "<Writer>Right Writer</Writer><Penciller>B</Penciller><Publisher>Image</Publisher><Year>2012</Year><Genre>War, Space</Genre><Number>5</Number>"

func TestRetaggedFileIsReadAgain(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	info(t, root, "Saga/The Start.cbz", wrong)
	info(t, root, "Saga/Ways 007.cbz", wrong)
	mustScan(t, srv, root)
	wantSays(t, srv, "saga", "Wrong Writer | A | Marvel | 1999 | Crime | 4,7")

	info(t, root, "Saga/The Start.cbz", right)
	info(t, root, "Saga/Ways 007.cbz", right)
	mustExec(t, srv.Store, `UPDATE series SET updated_at = '2001-01-01 00:00:00'`)
	mustScan(t, srv, root)
	wantSays(t, srv, "saga", "Right Writer | B | Image Comics | 2012 | Space+War | 5,7") // two comics with one number: the one in a name wins
	if got := shown(t, srv, 1000000000000); len(got) != 2 {
		t.Errorf("devices got %v", got)
	}

	// Details that are gone from the file stay in the library.
	info(t, root, "Saga/The Start.cbz", "<Title>T</Title>")
	mustScan(t, srv, root)
	wantSays(t, srv, "saga", "Right Writer | B | Image Comics | 2012 | Space+War | 5,7")
}

// The size can stay the same to the byte.
func TestRetaggedToTheSameSize(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	path := filepath.Join(root, "Saga/Saga 001.cbz")
	info(t, root, "Saga/Saga 001.cbz", "<Writer>Ann</Writer>")
	was := time.Now().Add(-time.Hour)
	os.Chtimes(path, was, was)
	before, _ := os.Stat(path)
	mustScan(t, srv, root)
	info(t, root, "Saga/Saga 001.cbz", "<Writer>Bob</Writer>")
	after, _ := os.Stat(path)
	if before.Size() != after.Size() {
		t.Fatalf("sizes %d and %d", before.Size(), after.Size())
	}
	mustScan(t, srv, root)
	wantSays(t, srv, "saga", "Bob |  |  | 0 |  | 1")
}

func TestTypedDetailsStayWhenTheFileIsRetagged(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	for _, s := range []string{"Typed", "Same", "Genres"} {
		info(t, root, s+"/One.cbz", wrong)
	}
	mustScan(t, srv, root)
	str := func(s string) *string { return &s }
	year := func(n int) *int { return &n }
	set := func(id, folder string, p store.SeriesMetadataPatch, number *string) {
		t.Helper()
		if err := srv.Store.UpdateSeriesMetadata(id, p); err != nil {
			t.Fatal(err)
		}
		if number != nil {
			if err := srv.Store.UpdateIssueMetadata(pathToID(folder+"/One.cbz"), store.IssueMetadataPatch{Number: number}); err != nil {
				t.Fatal(err)
			}
		}
	}
	set("typed", "Typed", store.SeriesMetadataPatch{Writer: str("Me"), Penciller: str("Me too"), Publisher: str("Mine"), Year: year(1980), Genres: &[]string{"Mine"}}, str("77"))
	// Typed the very thing the file said.
	set("same", "Same", store.SeriesMetadataPatch{Writer: str("Wrong Writer"), Penciller: str("A"), Publisher: str("Marvel"), Year: year(1999), Genres: &[]string{"Crime"}}, str("4"))
	set("genres", "Genres", store.SeriesMetadataPatch{Genres: &[]string{"Mine"}}, nil)
	for _, s := range []string{"Typed", "Same", "Genres"} {
		info(t, root, s+"/One.cbz", right)
	}
	mustScan(t, srv, root)
	wantSays(t, srv, "typed", "Me | Me too | Mine | 1980 | Mine | 77")
	wantSays(t, srv, "same", "Wrong Writer | A | Marvel | 1999 | Crime | 4")
	wantSays(t, srv, "genres", "Right Writer | B | Image Comics | 2012 | Mine | 5")

	// A new comic doesn't take typed genres away either.
	info(t, root, "Genres/Two.cbz", right)
	mustScan(t, srv, root)
	wantSays(t, srv, "genres", "Right Writer | B | Image Comics | 2012 | Mine | 5,5")
}

// A library from before: files tagged after they were first seen show the new
// details once they are read, and what can have been typed stays.
func TestFilesTaggedBeforeTheUpdate(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	info(t, root, "Saga/One.cbz", wrong)
	info(t, root, "Old/One.cbz", wrong)
	mustScan(t, srv, root)
	info(t, root, "Saga/One.cbz", right)
	info(t, root, "Old/One.cbz", right)
	mustExec(t, srv.Store, `DELETE FROM issue_file_dates`)
	mustExec(t, srv.Store, `UPDATE issues SET mtime = 0, size = 0`)
	mustExec(t, srv.Store, `INSERT INTO series_enrichment (series_id, comicvine_volume_id, status, enriched_at) VALUES ('old', 0, 'manual', 1)`)
	mustScan(t, srv, root)
	wantSays(t, srv, "saga", "Right Writer | B | Image Comics | 2012 | Crime | 4")
	wantSays(t, srv, "old", "Wrong Writer | A | Marvel | 1999 | Crime | 4")
}

func TestTypedGenresSurviveNewAndRemovedComics(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	info(t, root, "Saga/Saga 002.cbz", wrong)
	mustScan(t, srv, root)
	if err := srv.Store.UpdateSeriesMetadata("saga", store.SeriesMetadataPatch{Genres: &[]string{"Mine", "Space opera"}}); err != nil {
		t.Fatal(err)
	}
	genres := func(when string) {
		t.Helper()
		mustScan(t, srv, root)
		if got := strings.Split(says(t, srv, "saga"), " | ")[4]; got != "Mine+Space opera" {
			t.Errorf("%s: %s", when, got)
		}
	}
	info(t, root, "Saga/Saga 003.cbz", right)
	genres("a new comic")
	info(t, root, "Saga/Saga 001.cbz", right)
	genres("a new first comic")
	os.Remove(filepath.Join(root, "Saga/Saga 001.cbz"))
	os.Remove(filepath.Join(root, "Saga/Saga 002.cbz"))
	genres("the first ones gone")

	// GCD's genre is shown beside the file's, not beside typed ones.
	if err := srv.Store.UpsertSeriesEnrichment(store.SeriesEnrichment{SeriesID: "saga", GCDSeriesID: 4, Genre: "humor", Creators: "[]", Status: "confirmed"}); err != nil {
		t.Fatal(err)
	}
	genres("a match")

	if err := srv.Store.UpdateSeriesMetadata("saga", store.SeriesMetadataPatch{Genres: &[]string{}}); err != nil {
		t.Fatal(err)
	}
	info(t, root, "Saga/Saga 004.cbz", right)
	mustScan(t, srv, root)
	if got := says(t, srv, "saga"); !strings.Contains(got, "|  |") {
		t.Errorf("typed as none: %s", got)
	}
}
