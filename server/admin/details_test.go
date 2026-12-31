package admin

import (
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// Task 346, with a matching data file.
func TestDetailsAgainFromADataFile(t *testing.T) {
	e := newReviewEnv(t)
	id, _ := e.seed(t, "Saga", store.MatchStateHighConfidence, "49019", "317966")
	must(t, e.a.confirm(id))
	was, err := e.st.GetSeriesEnrichment(id)
	must(t, err)
	if info, err := e.a.MatchInfo(id); err != nil || info.URL != "https://comicvine.gamespot.com/volume/4050-49019/" || info.Missing != nil {
		t.Errorf("%+v, %v", info, err)
	}
	mine := "mine"
	must(t, e.st.UpdateSeriesMetadata(id, store.SeriesMetadataPatch{Publisher: &mine, Writer: &mine}))
	apply, err := e.a.DetailsAgain(id)
	must(t, err)
	if now, _ := e.st.GetSeriesEnrichment(id); now.Publisher != "mine" {
		t.Errorf("getting them took away what was typed: %+v", now)
	}
	must(t, e.st.UntypeSeries(id, []string{"publisher", "writer"}))
	must(t, apply())
	now, err := e.st.GetSeriesEnrichment(id)
	must(t, err)
	if now.Publisher != was.Publisher || now.Creators != was.Creators || now.Publisher == "" {
		t.Errorf("%+v, was %+v", now, was)
	}
}

func TestDetailsAgainWithoutAMatch(t *testing.T) {
	e := newReviewEnv(t)
	id, _ := e.seed(t, "Odd", store.MatchStateNoMatch, "", "")
	if apply, err := e.a.DetailsAgain(id); err != nil || apply() != nil {
		t.Errorf("%v", err)
	}
	if info, err := e.a.MatchInfo(id); err != nil || info.URL != "" {
		t.Errorf("%+v, %v", info, err)
	}
}
