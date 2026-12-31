package admin

import (
	"strings"
	"testing"
)

func TestInboxSaysWhyASeriesCouldNotBeLookedUp(t *testing.T) {
	e := newKeyEnv(t)
	_, err := e.st.EnqueueMissingEnrichment()
	must(t, err)
	all, err := e.st.ListSeries()
	must(t, err)
	id := all[0].ID
	must(t, e.st.SetEnrichmentState(id, "queued", 0))
	for range 5 {
		must(t, e.st.RecordEnrichmentAttempt(id, 1))
	}
	must(t, e.st.GiveUpEnrichment(id, "comicvine: HTTP 404 for /search/"))
	for _, i := range e.queue(t).Items {
		if i.SeriesID == id {
			if !strings.Contains(i.Reason, "five times") || !strings.Contains(i.Reason, "HTTP 404") {
				t.Errorf("reason %q", i.Reason)
			}
			return
		}
	}
	t.Error("not in the Inbox")
}
