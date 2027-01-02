package server

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func send(t *testing.T, srv *Server, method, path string, body []byte, to any) int {
	t.Helper()
	return call(t, srv, method, path, string(body), to)
}

// Tasks 965 and 981: what is brought in, what stays, and that undoing it gives
// back what there was.
func TestPlacesFromAnotherApp(t *testing.T) {
	root := t.TempDir()
	for i := 1; i <= 8; i++ {
		tagged(t, root, fmt.Sprintf("Saga/Saga %03d.cbz", i), "")
	}
	tagged(t, root, "Secret/Secret 001.cbz", "")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	if err := srv.Store.SetSeriesHidden([]string{"secret"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Store.DB().Exec(`UPDATE issue_file_dates SET pages = 20`); err != nil {
		t.Fatal(err)
	}
	saga := func(i int) string { return store.PathToID(fmt.Sprintf("Saga/Saga %03d.cbz", i)) }
	then := time.Date(2021, 3, 4, 20, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *int64 { ms := then.Add(d).UnixMilli(); return &ms }
	put := func(i, page, pages int, d time.Duration) {
		if err := srv.Store.UpsertProgress(store.Progress{ComicID: saga(i), CurrentPage: page, TotalPages: pages, ReadAt: at(d)}); err != nil {
			t.Fatal(err)
		}
	}
	put(2, 1, 20, -time.Hour)  // older, and not as far
	put(3, 5, 20, time.Hour)   // newer
	put(4, 20, 20, -time.Hour) // finished
	put(5, 9, 20, -time.Hour)  // further
	put(7, 3, 20, -time.Hour)  // theirs has no time
	put(8, 3, 20, -time.Hour)
	if err := srv.Store.BatchDeleteProgress([]string{saga(8)}, at(time.Hour)); err != nil { // marked unread since
		t.Fatal(err)
	}
	book := func(path string, page, last int, opened string) string {
		return fmt.Sprintf(`<Book File="D:\%s"><PageCount>20</PageCount><Opened>%s</Opened><CurrentPage>%d</CurrentPage><LastPageRead>%d</LastPageRead></Book>`, path, opened, page, last)
	}
	const when = "2021-03-04T20:00:00Z"
	db := `<ComicDatabase><Books>` + strings.Join([]string{
		book(`Saga\Saga 001.cbz`, 0, 19, when), book(`Saga\Saga 002.cbz`, 6, 6, when), book(`Saga\Saga 003.cbz`, 0, 19, when),
		book(`Saga\Saga 004.cbz`, 6, 6, when), book(`Saga\Saga 005.cbz`, 6, 6, when), book(`Saga\Saga 006.cbz`, 0, 19, "0001-01-01T00:00:00"),
		book(`Saga\Saga 007.cbz`, 0, 19, "0001-01-01T00:00:00"), book(`Saga\Saga 008.cbz`, 0, 19, when),
		book(`Secret\Secret 001.cbz`, 0, 19, when), book(`Bone\Bone 001.cbz`, 0, 19, when), book(`Bone\Bone 002.cbz`, 0, 0, when),
	}, "") + `</Books></ComicDatabase>`

	places := func() string { return dumpRows(t, srv.Store) }
	before := places()
	var p importPreview
	if code := send(t, srv, "POST", "/imports/places", []byte(db), &p); code != 200 {
		t.Fatal(code)
	}
	if places() != before {
		t.Fatal("looking changed something")
	}
	var bring []string
	for _, b := range p.Bring {
		bring = append(bring, fmt.Sprint(b.Number, b.Read, b.Page, b.Pages, b.WasPage != nil))
	}
	if p.App != "ComicRack" || p.All != 11 || p.Marked != 10 || p.Newer != 3 || p.Ahead != 2 || p.Hidden != 1 ||
		len(p.NotFound) != 1 || p.NotFound[0].File != "D:/Bone/Bone 001.cbz" || len(bring) != 3 {
		t.Errorf("%v %+v", bring, p)
	}

	// Someone reads one of them between looking and bringing in.
	put(1, 2, 20, 2*time.Hour)
	var did struct{ ID, Brought int }
	if code := send(t, srv, "POST", "/imports/places/"+p.ID, nil, &did); code != 200 || did.Brought != 3 {
		t.Fatalf("%d %+v", code, did)
	}
	if code := send(t, srv, "POST", "/imports/places/"+p.ID, nil, nil); code != 410 {
		t.Errorf("twice: %d", code)
	}
	is := func(i int) string {
		g, err := srv.Store.GetProgress(saga(i))
		if err != nil {
			return err.Error()
		}
		return fmt.Sprintf("%d/%d %s", g.CurrentPage, g.TotalPages, g.UpdatedAt.UTC().Format("2006-01-02"))
	}
	today := time.Now().UTC().Format("2006-01-02")
	for i, want := range map[int]string{1: "2/20 " + today, 2: "6/20 2021-03-04", 3: "5/20 " + today,
		4: "20/20 " + today, 5: "9/20 " + today, 6: "20/20 1970-01-01", 7: "3/20 " + today, 8: "not found"} {
		if got := is(i); got != want {
			t.Errorf("#%d: %s, want %s", i, got, want)
		}
	}
	// A device that synced a moment ago hears of it, old as it is.
	changed, err := srv.Store.ListProgressUpdatedSince(time.Now().Add(-time.Minute).Unix())
	if err != nil || len(changed) < 2 {
		t.Errorf("%+v %v", changed, err)
	}

	var list struct{ Imports []store.PlaceImport }
	send(t, srv, "GET", "/imports/places", nil, &list)
	if len(list.Imports) != 1 || list.Imports[0].Comics != 3 || list.Imports[0].Undone {
		t.Errorf("%+v", list)
	}
	put(6, 1, 20, 3*time.Hour) // read since: undoing leaves it
	var undone struct{ Back, Left int }
	if code := send(t, srv, "DELETE", fmt.Sprintf("/imports/places/%d", did.ID), nil, &undone); code != 200 || undone.Back != 2 || undone.Left != 1 {
		t.Errorf("%d %+v", code, undone)
	}
	if code := send(t, srv, "DELETE", fmt.Sprintf("/imports/places/%d", did.ID), nil, nil); code != 404 {
		t.Errorf("undone twice: %d", code)
	}
	if err := srv.Store.BatchDeleteProgress([]string{saga(6)}, nil); err != nil {
		t.Fatal(err)
	}
	for i, want := range map[int]string{1: "2/20 " + today, 2: "1/20 " + today, 7: "3/20 " + today} {
		if got := is(i); got != want {
			t.Errorf("#%d after undoing: %s, want %s", i, got, want)
		}
	}
	if code := send(t, srv, "POST", "/imports/places", []byte("no library"), nil); code != 422 {
		t.Errorf("%d", code)
	}
}

// A YACReader library in a comics folder is found and read where it is.
func TestYACReaderLibraryInAComicsFolder(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Saga/Saga 001.cbz", "")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	srv.ComicDirs = []string{root}
	file := filepath.Join(root, yacReaderFile)
	os.MkdirAll(filepath.Dir(file), 0o755)
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE comic_info (id INTEGER PRIMARY KEY, numPages INTEGER, read BOOLEAN, currentPage INTEGER);
		CREATE TABLE comic (id INTEGER PRIMARY KEY, comicInfoId INTEGER, path TEXT);
		INSERT INTO comic_info VALUES (1, 20, 1, 20); INSERT INTO comic VALUES (1, 1, '/Saga/Saga 001.cbz')`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	was, _ := os.ReadFile(file)
	var list struct {
		Folders []string `json:"yacreader_folders"`
	}
	send(t, srv, "GET", "/imports/places", nil, &list)
	if !reflect.DeepEqual(list.Folders, []string{root}) {
		t.Fatalf("%+v", list)
	}
	var p importPreview
	if code := send(t, srv, "POST", "/imports/places?folder="+root, nil, &p); code != 200 || len(p.Bring) != 1 {
		t.Errorf("%d %+v", code, p)
	}
	if code := send(t, srv, "POST", "/imports/places?folder=/etc", nil, nil); code != 404 {
		t.Errorf("any folder: %d", code)
	}
	if is, _ := os.ReadFile(file); !bytes.Equal(is, was) {
		t.Error("YACReader's library changed")
	}
	if more, _ := os.ReadDir(filepath.Dir(file)); len(more) != 1 {
		t.Errorf("files beside it: %v", more)
	}
}

// Task 983.
func TestWhichComicsOfAListAreHere(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Saga (2012)/Saga 001.cbz", "")
	tagged(t, root, "Saga (2012)/Saga 002.cbz", "")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	var l struct {
		Name                   string
		Have, Missing, Unclear int
		Books                  []ListedBook
	}
	body := `<ReadingList><Books><Book Series="Saga" Number="2" Volume="2012" Year="2012"/><Book Series="Bone" Number="1"/></Books></ReadingList>`
	if code := send(t, srv, "POST", "/lists/read?name=My+Order.cbl", []byte(body), &l); code != 200 {
		t.Fatal(code)
	}
	if l.Name != "My Order" || l.Have != 1 || l.Missing != 1 || l.Books[0].ComicID != store.PathToID("Saga (2012)/Saga 002.cbz") || l.Books[1].State != "missing" {
		t.Errorf("%+v", l)
	}
}
