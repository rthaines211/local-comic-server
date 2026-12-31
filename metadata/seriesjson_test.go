package metadata

import "testing"

func TestParseSeriesJSON(t *testing.T) {
	aquaman := SeriesInfo{Name: "Aquaman", Publisher: "DC Comics", Year: 2011, Description: "A \"New 52\" title."}
	for name, c := range map[string]struct {
		in   string
		want SeriesInfo
	}{
		"1.0.2": {`{"version": "1.0.2", "metadata": {"type": "comicSeries", "publisher": "DC Comics", "imprint": null, "name": "Aquaman",
			"comicid": 43022, "year": 2011, "description_text": "A \"New 52\" title.", "description_formatted": null, "volume": 5,
			"booktype": "Print", "age_rating": null, "collects": [{"series": "x", "comicid": "4050-1"}], "total_issues": 55, "status": "Ended"}}`, aquaman},
		"1.0, a list of text": {`{"metadata": [{"publisher": "DC", "name": "Aquaman", "comicid": "43022", "year": "2011", "description": "A \"New 52\" title."}]}`, aquaman},
		"byte order mark":     {"\xef\xbb\xbf" + `{"metadata": {"name": " Saga ", "year": null}}`, SeriesInfo{Name: "Saga"}},
		"lines": {`{"metadata": {"name": "Saga", "description_text": "One.Two.", "description_formatted": "One.\nTwo."}}`,
			SeriesInfo{Name: "Saga", Description: "One.\nTwo."}},
		"odd values": {`{"metadata": {"name": "Saga", "year": {}, "publisher": 7}}`, SeriesInfo{Name: "Saga"}},
		"no year":    {`{"metadata": {"name": "Saga", "year": 0}}`, SeriesInfo{Name: "Saga"}},
	} {
		got, err := ParseSeriesJSON([]byte(c.in))
		if err != nil || *got != c.want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for _, bad := range []string{``, `{"metadata": {"name": "Sa`, `{}`, `[]`, `{"metadata": []}`, `{"metadata": "x"}`, `{"title": "a game's file"}`} {
		if got, err := ParseSeriesJSON([]byte(bad)); err == nil {
			t.Errorf("%q: %+v, want an error", bad, got)
		}
	}
}

func TestPublisherFolder(t *testing.T) {
	for in, want := range map[string]string{
		"Marvel": "Marvel", "marvel_comics": "Marvel", "DC": "DC Comics", "Image Comics": "Image Comics", "Gle\u0301nat": "Glénat",
		"Batman": "", "Comics": "", "Marvel Zombies": "", "Vault": "", "Vault Comics": "Vault Comics", "": "",
	} {
		if got := PublisherFolder(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	for name, p := range folderPublishers { // else a shelf of tagged comics and one of untagged ones differ
		if CanonicalPublisher(p) != p {
			t.Errorf("%s: %s is spelled %s elsewhere", name, p, CanonicalPublisher(p))
		}
	}
}
