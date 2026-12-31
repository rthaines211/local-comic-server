package metadata

import "testing"

func TestVineNumbers(t *testing.T) {
	for _, c := range []struct {
		xml           string
		issue, volume int
	}{
		{`<Notes>Tagged with ComicTagger 1.3.2a5 using info from Comic Vine on 2022-04-16 15:52:26. [Issue ID 140529]</Notes>`, 140529, 0},
		{`<Notes>Tagged with the ninjas.walk.alone fork of ComicTagger 1.3.5 using info from Comic Vine on 2021-01-01.  [CVDB77]</Notes>`, 77, 0},
		{`<Notes>Scraped metadata from ComicVine [CVDB289239].</Notes><Web>https://www.comicvine.com/saga-1/4000-289239/</Web>`, 289239, 0},
		{`<Web>https://comicvine.gamespot.com/saga-1/4000-12/ https://metron.cloud/issue/4000-99</Web>`, 12, 0},
		{`<Web>https://comicvine.gamespot.com/saga/4050-49019/</Web>`, 0, 49019},
		{`<Notes>Tagged with ComicTagger 1.6 using info from Metron on 2024-01-01. [Issue ID 555]</Notes>`, 0, 0},
		{`<Notes>using info from Comic Vine on 2020. [Issue ID 5]
Tagged with ComicTagger using info from Metron on 2024. [Issue ID 555]</Notes>`, 5, 0},
		{`<Notes>from Comic Vine, lost.
Tagged using info from Metron. [Issue ID 555]</Notes>`, 0, 0},
		{`<Notes>[CVDB5]</Notes><Web>https://comicvine.gamespot.com/x/4000-6/</Web>`, 0, 0}, // which?
		{`<Notes>[CVDBSKIP] issue 4000-12</Notes><Web>https://example.com/4000-7/</Web>`, 0, 0},
		{`<Title>None</Title>`, 0, 0},
	} {
		info, err := ParseComicInfo([]byte("<ComicInfo>" + c.xml + "</ComicInfo>"))
		if err != nil {
			t.Fatal(err)
		}
		if info.VineIssue != c.issue || info.VineVolume != c.volume {
			t.Errorf("%s: issue %d, volume %d", c.xml, info.VineIssue, info.VineVolume)
		}
	}
}
