package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"

	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

func askCheck(t *testing.T, srv *Server, method string) (s PageCheckStatus) {
	t.Helper()
	w := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(w, httptest.NewRequest(method, "/library/check", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || w.Code >= 300 {
		t.Fatalf("%s: %d %s", method, w.Code, w.Body)
	}
	return s
}

func checkUntil(t *testing.T, srv *Server, state string) PageCheckStatus {
	t.Helper()
	for range 500 {
		if s := askCheck(t, srv, "GET"); s.State == state {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never %s: %+v", state, askCheck(t, srv, "GET"))
	return PageCheckStatus{}
}

func scanInto(t *testing.T, srv *Server, dirs ...string) {
	t.Helper()
	if err := ScanLibrary(dirs, srv.Store, srv.CoverDir, srv.Admin.ScanState); err != nil {
		t.Fatal(err)
	}
}

func TestCheckEveryPage(t *testing.T) {
	was := pageCheckPause
	pageCheckPause = 10 * time.Millisecond
	t.Cleanup(func() { pageCheckPause = was })
	srv, root := newTestServer(t), t.TempDir()
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	good := filepath.Join(root, "Saga", "Saga 001.cbz")
	bad := filepath.Join(root, "Saga", "Saga 002.cbz")
	realPages(t, good, 6)
	realPages(t, bad, 6)
	realPages(t, filepath.Join(root, "Bone", "Bone 001.cbz"), 6)
	spoilPage(t, bad, 4)
	spoilPage(t, bad, 5)
	scanInto(t, srv, root)
	if s := scanStatus(t, srv); s.UnreadableComicCount != 0 {
		t.Fatalf("the scan found it already: %+v", s.UnreadableComics)
	}
	if s := askCheck(t, srv, "GET"); s.State != "never" || s.StartedAt != "" {
		t.Errorf("%+v", s)
	}
	before := treeOf(t, root)

	// It waits for who reads, and stops at once.
	srv.notePageServed()
	askCheck(t, srv, "POST")
	if s := checkUntil(t, srv, "waiting"); s.WaitingFor != "reading" || s.Total != 3 || s.Checked != 0 {
		t.Errorf("%+v", s)
	}
	askCheck(t, srv, "POST") // twice is once
	if s := askCheck(t, srv, "DELETE"); s.State != "stopped" {
		t.Errorf("%+v", s)
	}
	srv.lastPageServed.Store(0)
	srv.Admin.ScanState.StartScan()
	askCheck(t, srv, "POST")
	if s := checkUntil(t, srv, "waiting"); s.WaitingFor != "scan" {
		t.Errorf("%+v", s)
	}
	srv.Admin.ScanState.FinishScan(admin.ScanResult{})
	if s := checkUntil(t, srv, "done"); s.Checked != 3 || s.Total != 3 || s.Skipped != 0 || s.FinishedAt == "" {
		t.Errorf("%+v", s)
	}
	if !slices.Equal(treeOf(t, root), before) {
		t.Error("a check changed something")
	}
	s := scanStatus(t, srv)
	if s.UnreadableComicCount != 1 || s.UnreadableComics[0].Path != bad || s.UnreadableComics[0].Code != damagedPages ||
		!slices.Equal(s.UnreadableComics[0].DamagedPages, []int{4, 5}) ||
		s.UnreadableComics[0].Text != "Pages 4 and 5 of 6 are damaged. Replace this comic with a good copy." {
		t.Errorf("%+v", s.UnreadableComics)
	}

	// A good copy takes it off the list, and only that one is new to a check.
	realPages(t, bad, 7)
	scanInto(t, srv, root)
	if s := scanStatus(t, srv); s.UnreadableComicCount != 0 {
		t.Errorf("%+v", s.UnreadableComics)
	}
	if s := askCheck(t, srv, "GET"); s.State != "done" || s.Checked != 2 || s.Skipped != 1 {
		t.Errorf("%+v", s)
	}
	// The next check reads everything again.
	time.Sleep(5 * time.Millisecond)
	spoilPage(t, good, 1)
	scanInto(t, srv, root)
	askCheck(t, srv, "POST")
	checkUntil(t, srv, "done")
	if s := scanStatus(t, srv); s.UnreadableComicCount != 1 || s.UnreadableComics[0].Path != good || s.UnreadableComics[0].Text == "" {
		t.Errorf("%+v", s.UnreadableComics)
	}
}

// A check that was stopped goes on with what is left, also in a new server.
func TestPageCheckGoesOn(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	for _, n := range []string{"1", "2", "3"} {
		realPages(t, filepath.Join(root, "Saga", "Saga 00"+n+".cbz"), 2)
	}
	scanInto(t, srv, root)
	if err := srv.Store.StartPageCheck(); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, srv, "saga", "Saga 001.cbz")
	marked := store.PageCheck{FileStamp: statStamp(filepath.Join(root, "Saga", "Saga 001.cbz")), Pages: 99}
	if err := srv.Store.SavePageCheck(id, marked); err != nil {
		t.Fatal(err)
	}
	os.Rename(filepath.Join(root, "Saga", "Saga 003.cbz"), filepath.Join(t.TempDir(), "x")) // gone since the scan
	if s := askCheck(t, srv, "GET"); s.State != "stopped" || s.Checked != 1 {
		t.Errorf("%+v", s)
	}
	askCheck(t, srv, "POST")
	if s := checkUntil(t, srv, "done"); s.Checked != 2 || s.Skipped != 1 {
		t.Errorf("%+v", s)
	}
	if got := one(t, srv.Store, `SELECT pages FROM page_checks WHERE issue_id = '`+id+`'`); got != "99" {
		t.Errorf("read again: %s", got)
	}
}

func TestPageList(t *testing.T) {
	for want, pages := range map[string][]int{
		"Page 3 of 90 is damaged.":                                      {2},
		"Pages 3 and 4 of 90 are damaged.":                              {2, 3},
		"Pages 3 to 6 of 90 are damaged.":                               {2, 3, 4, 5},
		"Pages 1, 3 to 5 and 8 of 90 are damaged.":                      {0, 2, 3, 4, 7},
		"Pages 1, 3, 5, 7, 9, 11, 13, 15 and 2 more of 90 are damaged.": {0, 2, 4, 6, 8, 10, 12, 14, 16, 18},
	} {
		if got := pageList(pages, 90); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

// realPages makes a CBZ of JPEGs, stored as they are.
func realPages(t *testing.T, path string, n int) {
	t.Helper()
	var page, b bytes.Buffer
	if err := jpeg.Encode(&page, image.NewRGBA(image.Rect(0, 0, 200, 300)), nil); err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(&b)
	for i := range n {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%03d.jpg", i), Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(page.Bytes())
	}
	zw.Close()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// spoilPage changes a byte of page n, from 1, as a bad disk does.
func spoilPage(t *testing.T, path string, n int) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	at := -1
	for range n {
		at += bytes.Index(b[at+1:], []byte("PK\x03\x04")) + 1
	}
	b[at+1000] ^= 0xff
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func treeOf(t *testing.T, root string) (out []string) {
	t.Helper()
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if fi, err := d.Info(); err == nil {
			out = append(out, strings.Join([]string{p, fi.ModTime().String()}, " "))
		}
		if !d.IsDir() {
			b, _ := os.ReadFile(p)
			out = append(out, string(b))
		}
		return nil
	})
	return out
}
