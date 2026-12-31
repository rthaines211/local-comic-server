package store

import (
	"path/filepath"
	"strings"
	"testing"
)

// SlugifyName must produce exactly what the scanner's slugify produced —
// series IDs derived from it must not change across this refactor.
func TestSlugifyName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Astonishing X-Men (2004)", "astonishing-x-men-2004"},
		{"  Saga  ", "saga"},
		{"Batman: Year One!", "batman-year-one"},
		{"A--B", "a-b"},
	}
	for _, c := range cases {
		if got := SlugifyName(c.in); got != c.want {
			t.Errorf("SlugifyName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Names the slug says enough about keep the id they always had.
func TestSlugifyNameLatinUnchanged(t *testing.T) {
	for _, name := range []string{
		"", "  ", "Astérix (1961)", "Léo Loden", "Señor X – Vol. 2", "300", "2000 AD", "½ Prince",
		"Batman™ (2016)", "Dragon Ball Z", "50% Off", "Œuvre complète", "Wolverine & the X-Men",
	} {
		if got, want := SlugifyName(name), asciiSlug(name); got != want {
			t.Errorf("SlugifyName(%q) = %q, want the old %q", name, got, want)
		}
	}
}

func TestSlugifyNameOtherScripts(t *testing.T) {
	seen := map[string]string{}
	for _, name := range []string{
		"ナルト", "ワンピース", "ナルト (2002)", "ワンピース (2002)", "進撃の巨人", "三国演义", "三國演義",
		"나루토", "원피스", "Наруто", "Тинтин", "Наруто Vol 1", "Тинтин Vol 1", "Αστερίξ", "ＡＫＩＲＡ", "ＡＫＩＲＡ (1984)",
		"ベルセルク (Digital)", "ナルト (Digital)", "É (2002)", "È (2002)", "!!!", "???", "ناروتو", "नारुतो",
	} {
		id := SlugifyName(name)
		if other, ok := seen[id]; ok {
			t.Errorf("%q and %q share the id %q", name, other, id)
		}
		seen[id] = name
		if id == "" || strings.Contains(id, "--") || nonAlphanumeric.ReplaceAllString(id, "-") != id || strings.Trim(id, "-") != id {
			t.Errorf("SlugifyName(%q) = %q, not a plain slug", name, id)
		}
	}
	// Written down: these are in databases now, so they must never change.
	for name, want := range map[string]string{
		"ナルト":          "566b933e9c",
		"ワンピース (2002)": "2002-93ccac90b4",
	} {
		if got := SlugifyName(name); got != want {
			t.Errorf("SlugifyName(%q) = %q, want %q", name, got, want)
		}
	}
	for _, same := range [][2]string{
		{"ベルセルク", "\u30d8\u3099\u30eb\u30bb\u30eb\u30af"}, // one character or two, by disk
		{"Тинтин: Остров", "тинтин остров"},               // as a Latin slug
	} {
		if SlugifyName(same[0]) != SlugifyName(same[1]) {
			t.Errorf("%q and %q should share an id", same[0], same[1])
		}
	}
}

func TestOldSeriesIDs(t *testing.T) {
	st := newTestStore(t)
	root := t.TempDir()
	SetLibraryRoots([]string{root})
	t.Cleanup(func() { SetLibraryRoots(nil) })
	add := func(id string, parts ...string) string {
		rel := filepath.Join(parts...)
		if err := st.UpsertSeries(Series{ID: id, Name: parts[len(parts)-1], FolderPath: filepath.Join(root, rel), IssueCount: 1}); err != nil {
			t.Fatal(err)
		}
		return FolderSeriesID(rel)
	}
	naruto := add("2002", "ナルト (2002)")
	nested := add("manga--2010", "Manga", "進撃 (2010)")
	add("", "ワンピース")                    // no id at all: gets one
	add("--1", "漫画", "三国 1")            // an empty part
	add("batman-2016", "Batman (2016)") // not affected
	add("hand-made", "나루토")             // not what the old rule gave
	kept, err := st.OldSeriesIDs()
	if err != nil {
		t.Fatal(err)
	}
	old, unnamed := kept.ByID, kept.Unnamed
	if len(old) != 2 || old[naruto] != "2002" || old[nested] != "manga--2010" {
		t.Errorf("OldSeriesIDs = %v", old)
	}
	if len(unnamed) != 2 {
		t.Errorf("unnamed = %v", unnamed)
	}
	for _, u := range unnamed {
		rel, _ := filepath.Rel(root, u.Folder)
		if u.NewID != FolderSeriesID(rel) || (u.OldID != "" && u.OldID != "--1") {
			t.Errorf("unnamed = %+v", u)
		}
	}
}
