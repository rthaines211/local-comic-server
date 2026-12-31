package admin

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// With only a ComicVine key a match run used a matcher that isn't there, in a
// goroutine of its own, which ended the whole server.
func TestKeyAloneRefusesWhatNeedsADataFile(t *testing.T) {
	e := newKeyEnv(t)
	must(t, e.st.UpsertSeriesMatch(store.SeriesMatch{SeriesID: "nc", Source: store.SourceComicVine, VolumeID: "11",
		State: store.MatchStateHighConfidence, Candidates: "[]", Penalties: "{}"}))
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/admin/match/run", ""},
		{"POST", "/admin/match/confirm-all", ""},
		{"POST", "/admin/match/nc/volume", `{"volume_id":"12"}`},
		{"POST", "/admin/match/nc/repin", `{"issue_id":"nc-1","upstream_id":"111"}`},
		{"GET", "/admin/organize/plan", ""},
		{"POST", "/admin/organize/apply", `{"series_id":"nc"}`},
	} {
		w := e.do(c.method, c.path, c.body)
		if w.Code != http.StatusPreconditionFailed || !strings.Contains(w.Body.String(), "needs a matching data file") {
			t.Errorf("%s = %d %s, want 412", c.path, w.Code, w.Body)
		}
	}
	if e.a.startMatchRun() || e.a.matchRunning.Load() {
		t.Error("a run started, or holds the gate")
	}
	if m, err := e.st.GetSeriesMatch("nc"); err != nil || m.State != store.MatchStateHighConfidence {
		t.Errorf("match = %+v %v", m, err)
	}
	if m := e.match(t, "nc"); m.State != matchWaiting {
		t.Errorf("the key doesn't work any more: %+v", m)
	}
}

// A drive that goes away while LCS runs takes the matching data file with it.
func TestConfirmWithoutTheDataFileChangesNothing(t *testing.T) {
	for _, path := range []string{"/review/%/confirm", "/admin/match/confirm-all"} {
		e := newReviewEnv(t)
		id, _ := e.seed(t, "Saga", store.MatchStateHighConfidence, "49019", "317966")
		if err := os.Truncate(e.dumpPath, 0); err != nil {
			t.Fatal(err)
		}
		w := e.do("POST", strings.Replace(path, "%", id, 1), "")
		if strings.HasPrefix(path, "/review") {
			if w.Code != http.StatusPreconditionFailed || !strings.Contains(w.Body.String(), "matching data file") {
				t.Errorf("%s = %d %s, want 412", path, w.Code, w.Body)
			}
		} else if m := decodeMap(t, w.Body.Bytes()); m["confirmed"] != 0.0 || m["failed"] != 1.0 {
			t.Errorf("%s = %v", path, m)
		}
		if m, err := e.st.GetSeriesMatch(id); err != nil || m.State != store.MatchStateHighConfidence {
			t.Errorf("%s: match = %+v %v", path, m, err)
		}
	}
}
