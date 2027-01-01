package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChooseWhereCopiesGo(t *testing.T) {
	srv, _ := storageServer(t)
	h := srv.NewRouter()
	set := func(body string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("PUT", "/library/copies", strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	go srv.Store.KeepNightlyCopies(filepath.Join(t.TempDir(), "gutter.db")) // an empty library has no copies
	disk := t.TempDir()
	for body, want := range map[string]string{
		`{}`:                              "invalid json",
		`{"dir":"backup"}`:                "whole path",
		`{"dir":"` + disk + `/not here"}`: "There is no folder",
	} {
		if code, said := set(body); code != http.StatusBadRequest || !strings.Contains(said, want) {
			t.Errorf("%s: %d %s", body, code, said)
		}
	}
	if code, said := set(`{"dir":"` + disk + `/"}`); code != http.StatusOK || !strings.Contains(said, `"dir":"`+disk+`"`) {
		t.Errorf("%d %s", code, said)
	}
	saved, _ := os.ReadFile(srv.Admin.Config.Path())
	if !strings.Contains(string(saved), "backup_dir: "+disk) {
		t.Errorf("saved: %s", saved)
	}
	if code, said := set(`{"dir":""}`); code != http.StatusOK || !strings.Contains(said, `"dir":""`) {
		t.Errorf("off: %d %s", code, said)
	}
}
