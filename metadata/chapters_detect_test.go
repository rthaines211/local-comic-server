// metadata/chapters_detect_test.go
package metadata

import (
	"slices"
	"testing"
)

func names(ns ...string) []string { return ns }

func TestHarvestFilenameDividers(t *testing.T) {
	// Superman-omnibus style: titled boundary pages among plain pages.
	in := names(
		"P00001 - Future State - Superman V.webp",
		"P00002.webp", "P00003.webp",
		"P00004 - Superman - Action Comics.webp",
		"P00005.webp",
	)
	got := HarvestStructural(in)
	if len(got) != 2 {
		t.Fatalf("want 2 candidates, got %d: %+v", len(got), got)
	}
	if got[0].Page != 0 || got[0].Title != "Future State - Superman V" {
		t.Errorf("c0 = %+v", got[0])
	}
	if got[1].Page != 3 || got[1].Source != "filename" {
		t.Errorf("c1 = %+v", got[1])
	}
}

func TestHarvestSingleTitledPageIsNoise(t *testing.T) {
	in := names("001.jpg", "002 - bonus.jpg", "003.jpg") // only 1 titled → below threshold
	if got := HarvestStructural(in); len(got) != 0 {
		t.Fatalf("want 0 (threshold), got %+v", got)
	}
}

func TestHarvestFolderPerIssue(t *testing.T) {
	in := names(
		"Issue 01/p01.jpg", "Issue 01/p02.jpg",
		"Issue 02/p01.jpg", "Issue 02/p02.jpg",
	)
	got := HarvestStructural(in)
	if len(got) != 2 || got[0].Page != 0 || got[1].Page != 2 {
		t.Fatalf("folder candidates wrong: %+v", got)
	}
	if got[0].Title != "Issue 01" || got[0].Source != "folder" {
		t.Errorf("c0 = %+v", got[0])
	}
}

func TestCleanChapterTitle(t *testing.T) {
	cases := map[string]string{
		"P00004 - Future State - Superman (": "Future State - Superman",
		"001_The_Beginning.jpg":              "The Beginning",
		"P01059 - z. P00001.webp":            "Chapter", // junk → caller defaults; cleaner returns ""
	}
	for in, want := range cases {
		got := CleanChapterTitle(in)
		if want == "Chapter" {
			if got != "" {
				t.Errorf("CleanChapterTitle(%q)=%q, want empty (junk)", in, got)
			}
			continue
		}
		if got != want {
			t.Errorf("CleanChapterTitle(%q)=%q want %q", in, got, want)
		}
	}
}

func TestFolderChapters(t *testing.T) {
	for name, c := range map[string]struct {
		pages []string
		want  []Chapter
	}{
		"plain": {names("Chapter 1/1.jpg", "Chapter 1/2.jpg", "Chapter 2/1.jpg", "Chapter 2/2.jpg"),
			[]Chapter{{0, "Chapter 1"}, {2, "Chapter 2"}}},
		"in one folder, with a cover beside": {names("Akira v1/cover.jpg", "Akira v1/01 - Tetsuo/1.jpg", "Akira v1/01 - Tetsuo/2.jpg", "Akira v1/02_Kaneda/1.jpg", "Akira v1/02_Kaneda/2.jpg"),
			[]Chapter{{1, "01 - Tetsuo"}, {3, "02 Kaneda"}}},
		"same names": {names("Volume 1/Chapter 1/1.jpg", "Volume 1/Chapter 1/2.jpg", "Volume 2/Chapter 1/1.jpg", "Volume 2/Chapter 1/2.jpg"),
			[]Chapter{{0, "Volume 1 - Chapter 1"}, {2, "Volume 2 - Chapter 1"}}},
		"a folder between a chapter's pages": {names("c1/1.jpg", "c1/map/1.jpg", "c1/z.jpg", "c2/1.jpg", "c2/2.jpg", "c2/3.jpg"),
			[]Chapter{{0, "c1"}, {1, "map"}, {3, "c2"}}},
		"backslashes": {names(`Ch 1\1.jpg`, `Ch 1\2.jpg`, `Ch 2\1.jpg`, `Ch 2\2.jpg`),
			[]Chapter{{0, "Ch 1"}, {2, "Ch 2"}}},
		"names that can't be read": {names("\x91\xe6/1.jpg", "\x91\xe6/2.jpg", "\x92\xe6/1.jpg", "\x92\xe6/2.jpg"),
			[]Chapter{{0, "Chapter 1"}, {2, "Chapter 2"}}},
		"no folders":        {names("1.jpg", "2.jpg", "3.jpg"), nil},
		"one folder":        {names("Saga 1/1.jpg", "Saga 1/2.jpg"), nil},
		"cover in a folder": {names("Cover/1.jpg", "Pages/1.jpg", "Pages/2.jpg", "Pages/3.jpg"), nil},
		"a folder a page":   {names("1/a.jpg", "2/a.jpg", "3/a.jpg", "4/a.jpg"), nil},
		"no pages":          {nil, nil},
	} {
		if got := FolderChapters(c.pages); !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
