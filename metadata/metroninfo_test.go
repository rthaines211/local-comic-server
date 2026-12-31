package metadata

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// The sample of the format's own repository (Metron-Project/metroninfo, v1.0).
func TestMetronInfo(t *testing.T) {
	data, err := os.ReadFile("testdata/metroninfo.xml")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseComicInfo(data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.Summary, "In a universe") {
		t.Errorf("summary %q", got.Summary)
	}
	got.Summary = ""
	want := &ComicInfo{
		Title: "Justice League, Part One; Justice League, Part Two", Series: "Justice League", Number: "1", Volume: "2",
		Writer: "Geoff Johns", Penciller: "Jim Lee", Inker: "Scott Williams", Colorist: "Alex Sinclair", Letterer: "Pat Brosseau",
		CoverArtist: got.CoverArtist, Editor: got.Editor, Publisher: "DC Comics", Genre: "Super-Hero, Crime, Foo Bar",
		Characters: "Aquaman, Batman, Cyborg, Deadman, Barry Allen, Hal Jordan, Hawkman, Mera, Pandora, Ray Palmer, Superman, Wonder Woman",
		Teams:      "Justice League, Parademons",
		Year:       2011, Month: 10, Day: 1, PageCount: 32, VineIssue: 12345,
		Arcs: []Arc{{"Origin", "1"}, {"The New 52!", ""}},
	}
	if !strings.HasPrefix(got.CoverArtist, "David Finch, Richard Friend") {
		t.Errorf("cover by %q", got.CoverArtist)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	// As a ComicInfo.xml it says the same, to whoever reads that.
	again, err := MetronAsComicInfo(data)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseComicInfo(again)
	if err != nil {
		t.Fatal(err)
	}
	back.Summary, want.PageCount = "", 0                   // LCS counts the pages itself
	want.Arcs = []Arc{{"Origin", ""}, {"The New 52!", ""}} // both or neither can have a number
	if !reflect.DeepEqual(back, want) {
		t.Errorf("as ComicInfo.xml: got  %+v\nwant %+v\n%s", back, want, again)
	}
	if up, err := UpdateComicInfo(again, &ComicInfo{Title: "Typed"}); err != nil || !strings.Contains(string(up), "<Title>Typed</Title>") || !strings.Contains(string(up), "<Letterer>Pat Brosseau</Letterer>") {
		t.Errorf("updated: %v\n%s", err, up)
	}
}

func TestMetronInfoOddities(t *testing.T) {
	for in, want := range map[string]ComicInfo{
		`<MetronInfo/>`: {},
		"\ufeff<!-- x --><MetronInfo><Series><Name>Tom & Jerry</Name><Format>Trade Paperback</Format></Series><CollectionTitle>One</CollectionTitle><StoreDate>2020-02-03+01:00</StoreDate></MetronInfo>": {Series: "Tom & Jerry", Format: "TPB", Title: "One", Year: 2020, Month: 2, Day: 3},
		`<MetronInfo><IDS><ID source="ComicVine" primary="true">7</ID></IDS><Series id="9"/><MangaVolume>3</MangaVolume><CoverDate>soon</CoverDate></MetronInfo>`:                                         {VineIssue: 7, VineVolume: 9, Volume: "3"},
		`<MetronInfo><Credits><Credit><Creator>Downey, Jr.</Creator><Roles><Role>Writer</Role><Role>artist</Role><Role>Chef</Role></Roles></Credit></Credits></MetronInfo>`:                               {Writer: "Downey Jr.", Penciller: "Downey Jr."},
	} {
		if got, err := ParseComicInfo([]byte(in)); err != nil || !reflect.DeepEqual(*got, want) {
			t.Errorf("%s: %+v, %v", in, got, err)
		}
	}
	if _, err := ParseComicInfo([]byte(`<MetronInfo><Number>1`)); err == nil {
		t.Error("read half a file")
	}
}

func TestStoryArcsAndFrontCover(t *testing.T) {
	for in, want := range map[string][]Arc{
		"":                                {},
		"<StoryArc>Knightfall</StoryArc>": {{"Knightfall", ""}},
		"<StoryArc>Knightfall, Knightquest</StoryArc><StoryArcNumber>3,1</StoryArcNumber>": {{"Knightfall", "3"}, {"Knightquest", "1"}},
		"<StoryArc>Truth, Justice</StoryArc><StoryArcNumber>3</StoryArcNumber>":            {{"Truth, Justice", "3"}},
		"<StoryArc>A, B, C</StoryArc><StoryArcNumber>1, 2</StoryArcNumber>":                {{"A", ""}, {"B", ""}, {"C", ""}},
		"<StoryArc>A, B</StoryArc><StoryArcNumber>1,</StoryArcNumber>":                     {{"A", "1"}, {"B", ""}},
	} {
		got, err := ParseComicInfo([]byte("<ComicInfo>" + in + "</ComicInfo>"))
		if err != nil || len(got.Arcs) != len(want) || len(want) > 0 && !reflect.DeepEqual(got.Arcs, want) {
			t.Errorf("%s: %+v, %v", in, got.Arcs, err)
		}
	}
	for pages, want := range map[string]int{
		`<Page Image="0" Type="FrontCover"/>`:                                     0,
		`<Page Image="0"/><Page Image="3" Type="FrontCover"/>`:                    3,
		`<Page Image="3" Type="Story frontcover" Bookmark="x"/>`:                  3,
		`<Page Image="0" Type="FrontCover"/><Page Image="3" Type="FrontCover"/>`:  0,
		`<Page Image="-2" Type="FrontCover"/><Page Image="x" Type="FrontCover"/>`: 0,
		`<Page Image="2" Type="InnerCover"/><Page Image="9" Type="BackCover"/>`:   0,
	} {
		if got, err := ParseComicInfo([]byte("<ComicInfo><Pages>" + pages + "</Pages></ComicInfo>")); err != nil || got.FrontCover != want {
			t.Errorf("%s: page %d, %v", pages, got.FrontCover, err)
		}
	}
}
