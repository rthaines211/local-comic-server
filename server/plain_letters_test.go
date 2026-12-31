package server

import (
	"net/url"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// Task 85: every search finds a name with accents by either spelling.
func TestSearchIgnoresAccents(t *testing.T) {
	root := t.TempDir()
	// The accent of the second is a character of its own, as on old Mac disks.
	addComics(t, root, "Astérix/Astérix 001.cbz", "Le\u0301onard/Le\u0301onard 001.cbz", "Łódź/Łódź 001.cbz", "Batman/Batman 001.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	h := srv.NewRouter()
	for id, spellings := range map[string][]string{
		"ast-rix": {"asterix", "Astérix", "ASTÉRIX", "aste\u0301rix"},
		"l-onard": {"leonard", "Léonard"},
		"d":       {"lodz", "Łódź", "łodz"},
	} {
		for _, q := range spellings {
			for _, path := range []string{"/library?q=", "/search?q=", "/opds/search?q="} {
				body := get(h, path+url.QueryEscape(q)).Body.String()
				if !strings.Contains(body, "/library/"+id+"/cover") && !strings.Contains(body, "/opds/series/"+id) {
					t.Errorf("%s%s doesn't find %s: %.300s", path, q, id, body)
				}
				if strings.Contains(body, "atman") {
					t.Errorf("%s%s finds Batman", path, q)
				}
			}
			if hits, err := srv.Store.SearchIssues(q+" 001", 5); err != nil || len(hits) != 1 || hits[0].SeriesID != id {
				t.Errorf("issues for %s: %+v %v", q, hits, err)
			}
		}
	}
	if hits, err := srv.Store.SearchIssues("001", 2); err != nil || len(hits) != 2 {
		t.Errorf("limit: %+v %v", hits, err)
	}
}

// Task 129: a smart list saved with a spelling LCS has another one for now.
func TestSmartListWithAnOldPublisher(t *testing.T) {
	viz, dc := ruledSeries{libraryRow: libraryRow{Series: store.Series{Publisher: "Viz"}}}, ruledSeries{libraryRow: libraryRow{Series: store.Series{Publisher: "DC Comics"}}}
	for _, c := range []struct {
		op, value string
		viz, dc   bool
	}{{"eq", "VIZ Media", true, false}, {"eq", "Viz", true, false}, {"neq", "VIZ Media", false, true}, {"contains", "viz", true, false}, {"contains", "comics", false, true}} {
		f := smartFilterCondition{Field: "publisher", Op: c.op, Value: c.value}
		if a, b := matchCondition(viz, f), matchCondition(dc, f); a != c.viz || b != c.dc {
			t.Errorf("%s %s: Viz %v, DC %v", c.op, c.value, a, b)
		}
	}
}
