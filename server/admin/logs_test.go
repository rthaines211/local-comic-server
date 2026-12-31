package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLogsPageShowsServerMessages(t *testing.T) {
	e := newReviewEnv(t)
	e.a.ServerLog = NewLineRing(1000)
	e.a.RequestLog = NewRequestLog(10)
	e.a.ServerLog.Write([]byte("2026/12/31 10:00:00 serving 12 series from database\n" +
		"2026/12/31 10:00:01 scheduled scan failed: open /comics: permission denied\n"))
	e.a.RequestLog.Add(LogEntry{Timestamp: time.Now(), Method: "GET", Path: "/some/page", StatusCode: 200})
	mux := newTestMux(e.a)
	page := func(q string) string {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/_admin/logs"+q, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "</html>") {
			t.Fatalf("%s: %d", q, rec.Code)
		}
		return rec.Body.String()
	}
	all := page("")
	failed := strings.Index(all, "scheduled scan failed: open /comics: permission denied")
	served := strings.Index(all, "serving 12 series")
	if failed < 0 || served < failed || !strings.Contains(all, "GET /some/page 200") {
		t.Errorf("all: failed at %d, served at %d", failed, served)
	}
	if strings.Contains(all, "2026/12/31") {
		t.Error("the time is there twice")
	}
	if bad := page("?level=ERROR"); !strings.Contains(bad, "scheduled scan failed") || strings.Contains(bad, "serving 12") || strings.Contains(bad, "/some/page") {
		t.Error("ERROR doesn't show the errors alone")
	}
}

func TestMessageLevel(t *testing.T) {
	for msg, want := range map[string]string{
		"scheduled scan complete":                           levelInfo,
		"pipeline: 0 errors, 3 matched":                     levelInfo,
		"WARNING: auth is OFF":                              levelWarn,
		"scheduled scan failed: /comics: no such file":      levelError,
		"can't open /comics/a.cbz: damaged: unexpected EOF": levelError,
		"scanner: error reading x":                          levelError,
	} {
		if got := messageLevel(msg); got != want {
			t.Errorf("%q: %s, want %s", msg, got, want)
		}
	}
}
