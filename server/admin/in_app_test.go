package admin

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

func TestTheAppsServerHasNoConsole(t *testing.T) {
	for _, inApp := range []bool{true, false} {
		st, err := store.NewStore(filepath.Join(t.TempDir(), "gutter.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		a := newReviewTestAdmin(t, st)
		a.InApp = inApp
		mux := http.NewServeMux()
		a.Register(mux)
		a.RegisterAPI(mux)
		get := func(method, path string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			return w
		}
		for _, path := range []string{"/_admin/match/review", "/_admin/library"} {
			w := get("GET", path)
			if in := strings.Contains(w.Body.String(), "in the LCS app"); w.Code != 200 || in != inApp {
				t.Errorf("in the app %v: GET %s: %d, says so %v", inApp, path, w.Code, in)
			}
		}
		if !inApp {
			continue
		}
		if w := get("GET", "/_admin/"); !strings.Contains(w.Body.String(), "in the LCS app") {
			t.Errorf("GET /_admin/: %d", w.Code)
		}
		if w := get("GET", "/_admin/duplicates"); w.Code != 200 || !strings.Contains(w.Body.String(), "own twice") || strings.Contains(w.Body.String(), `href="/_admin/config"`) {
			t.Errorf("GET /_admin/duplicates: %d", w.Code)
		}
		if w := get("POST", "/_admin/scanner/schedule"); w.Code != http.StatusGone {
			t.Errorf("POST: %d", w.Code)
		}
		// What the app itself asks.
		if w := get("GET", "/admin/scan/schedule"); w.Code != 200 {
			t.Errorf("the API: %d", w.Code)
		}
	}
}
