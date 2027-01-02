package admin

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestReadingLanguage(t *testing.T) {
	e, _, _ := wbEnv(t)
	if got := decodeMap(t, e.do("GET", "/admin/language", "").Body.Bytes()); got["language"] != "" || len(got["languages"].([]any)) != 8 {
		t.Fatalf("at first = %v", got)
	}
	if w := e.do("PUT", "/admin/language", `{"language":"xx"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("an unknown one = %d", w.Code)
	}
	if w := e.do("PUT", "/admin/language", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("none = %d", w.Code)
	}
	if got := decodeMap(t, e.do("PUT", "/admin/language", `{"language":"de"}`).Body.Bytes()); got["language"] != "de" || e.a.Store.Reads() != "de" {
		t.Fatalf("set = %v", got)
	}
	if b, err := os.ReadFile(e.a.Config.Path()); err != nil || !strings.Contains(string(b), "reading_language: de") {
		t.Fatalf("saved = %s, %v", b, err)
	}
	if got := decodeMap(t, e.do("PUT", "/admin/language", `{"language":""}`).Body.Bytes()); got["language"] != "" {
		t.Fatalf("back = %v", got)
	}
}
