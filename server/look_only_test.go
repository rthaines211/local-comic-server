package server

import (
	"crypto/md5"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// everythingKept is every row of every table, every comic and the settings.
func everythingKept(t *testing.T, srv *Server) (out []string) {
	t.Helper()
	names, err := srv.Store.DB().Query(`SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer names.Close()
	var tables []string
	for names.Next() {
		var n string
		if err := names.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	for _, table := range tables {
		rows, err := srv.Store.DB().Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			for i := range vals {
				vals[i] = new(any)
			}
			if err := rows.Scan(vals...); err != nil {
				t.Fatal(err)
			}
			line := table + ":"
			for i, c := range cols {
				line += fmt.Sprintf(" %s=%#v", c, *(vals[i].(*any)))
			}
			out = append(out, line)
		}
		rows.Close()
	}
	if len(tables) < 30 || len(out) < 20 {
		t.Fatalf("%d tables with %d rows: the library to compare is too empty", len(tables), len(out))
	}
	files := []string{srv.Admin.Config.Path()}
	for _, dir := range srv.ComicDirs {
		if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			files = append(files, p)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		b, _ := os.ReadFile(f) // a folder has no bytes, but a name
		out = append(out, fmt.Sprintf("%s %x", f, sha256.Sum256(b)))
	}
	slices.Sort(out)
	return out
}

func TestLookOnlyRefusesEveryChangeFromEveryone(t *testing.T) {
	srv, comic := guestServer(t)
	fillRows(t, srv.Store)
	srv.APIKey, srv.PushSecret, srv.AppKey = "key", "push", "app"
	srv.Rescan = func() { t.Error("a scan was started") }
	srv.RescanSeries = func(string) bool { t.Error("a scan of a series was started"); return true }
	srv.UseFolders = func(FolderChange) error { t.Error("the folders were changed"); return nil }
	series, err := srv.Store.ListShownSeries()
	if err != nil || len(series) == 0 {
		t.Fatal(err)
	}
	before := everythingKept(t, srv)

	srv.LookOnly = true
	headers := map[string][]string{
		"the full password": nil,
		"the guest one":     nil,
		"the API key":       {"Authorization", "Bearer key"},
		"KOReader's login":  {"X-Auth-User", "me", "X-Auth-Key", fmt.Sprintf("%x", md5.Sum([]byte("full")))},
		"the Mac app's key": {"X-LCS-App", "app", "X-LCS-App-Key", "app"},
		"nothing":           nil,
	}
	tried := 0
	for who, h := range headers {
		srv.AuthOff = who == "nothing"
		router := srv.NewRouter()
		for _, ri := range RouteRegistry {
			if ri.Method == "GET" {
				continue
			}
			for _, id := range []string{comic, series[0].ID, "1", "q"} {
				path := strings.NewReplacer("{id}", id, "{num}", "0", "{token}", "x", "{seriesId}", series[0].ID).Replace(ri.Path)
				r := httptest.NewRequest(ri.Method, path, strings.NewReader(`{"current_page":1,"total_pages":5,"name":"x","document":"d","percentage":0.5,"progress":"3"}`))
				switch who {
				case "the full password", "the Mac app's key":
					r.SetBasicAuth("x", "full")
				case "the guest one":
					r.SetBasicAuth("x", "guest")
				}
				for i := 0; i < len(h); i += 2 {
					r.Header.Set(h[i], h[i+1])
				}
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				tried++
				// KOReader's login opens only KOReader's part, and that part no other.
				if w.Code == 401 && strings.HasPrefix(ri.Path, kosyncPrefix) != (who == "KOReader's login") {
					continue
				}
				if w.Code != 405 || !strings.Contains(w.Body.String(), "looking only") {
					t.Errorf("%s: %s %s: %d %s", who, ri.Method, path, w.Code, w.Body)
				}
			}
		}
	}
	if tried < 6*4*60 {
		t.Errorf("only %d changes tried", tried)
	}
	after := everythingKept(t, srv)
	for _, l := range before {
		if !slices.Contains(after, l) {
			t.Errorf("gone or changed: %.300s", l)
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d things kept before, %d after", len(before), len(after))
	}
}

func TestLookOnlyShowsComicsAndNothingOfTheOwner(t *testing.T) {
	srv, comic := guestServer(t)
	if err := srv.Store.UpsertProgress(store.Progress{ComicID: comic, CurrentPage: 1, TotalPages: 5}); err != nil {
		t.Fatal(err)
	}
	srv.LookOnly = true
	for _, noLogin := range []bool{false, true} {
		srv.AuthOff = noLogin
		for _, path := range []string{"/", "/library", "/sync", "/settings", "/reading", "/opds",
			"/comics/" + comic + "/pages/0", "/comics/" + comic + "/cover", "/comics/" + comic + "/download"} {
			if w := askAs(srv, "GET", path, "full", ""); w.Code != 200 {
				t.Errorf("GET %s: %d %s", path, w.Code, w.Body)
			}
		}
		for _, path := range []string{"/_admin/", "/_admin/config", "/admin/logs", "/review", "/stats/history", "/devices/seen", "/now"} {
			if w := askAs(srv, "GET", path, "full", ""); w.Code != 403 {
				t.Errorf("GET %s: %d, want 403", path, w.Code)
			}
		}
		if b := askAs(srv, "GET", "/library", "full", "").Body.String(); !strings.Contains(b, `"read_count":0`) {
			t.Errorf("the owner's places show: %s", b)
		}
		if b := askAs(srv, "GET", "/", "full", "").Body.String(); !strings.Contains(b, "looking only") {
			t.Error("the status page doesn't say that nothing can be changed")
		}
	}
	srv.AuthOff = false
	if w := askAs(srv, "GET", "/library", "other", ""); w.Code != 401 {
		t.Errorf("a wrong password: %d", w.Code)
	}
	if seen, err := srv.Store.ListSeenDevices(); err != nil || len(seen) != 0 {
		t.Errorf("visitors are kept: %+v %v", seen, err)
	}
}
