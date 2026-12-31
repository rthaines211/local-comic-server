package writeback

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// comicWith writes a comic of one page with files in it, given as name, content.
func comicWith(t *testing.T, path string, files ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for i := 0; i < len(files); i += 2 {
		w, _ := zw.Create(files[i])
		io.WriteString(w, files[i+1])
	}
	w, _ := zw.Create("001.jpg")
	io.WriteString(w, "page")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestProcessRefusesDetailsItCantRead(t *testing.T) {
	good := comicWith(t, filepath.Join(t.TempDir(), "a.cbz"), "ComicInfo.xml", "<ComicInfo><Title>Fine here</Title></ComicInfo>")
	for name, c := range map[string]struct{ file, info string }{
		"cut short":    {"a.cbz", "<ComicInfo><Title>Mine</Title><Notes>Cut o"},
		"in a cbr":     {"a.cbr", "<ComicInfo><Title>Mine</Title><Notes>Cut o"},
		"bad checksum": {"a.cbz", ""},
	} {
		st, root := setupTestStore(t)
		path := filepath.Join(root, "Saga", c.file)
		before := comicWith(t, path, "ComicInfo.xml", c.info)
		if c.info == "" {
			// The checksum in the list of files at the end no longer fits.
			before = bytes.Clone(good)
			i := bytes.Index(before, []byte("PK\x01\x02"))
			before[i+16] ^= 0xFF
			if err := os.WriteFile(path, before, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		id := seedIssue(t, st, root, "Saga", c.file, store.IssueMetadataPatch{Title: sp("New")})
		w := New(st, []string{root}, "", time.Millisecond, nil)
		for w.ProcessOne() {
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
			t.Errorf("%s: the comic changed (%v)", name, err)
		}
		var status, msg string
		st.DB().QueryRow(`SELECT status, error FROM metadata_writeback WHERE comic_id=?`, id).Scan(&status, &msg)
		if status != "error" || !strings.HasPrefix(msg, "not written") {
			t.Errorf("%s: %q, %q", name, status, msg)
		}
	}
}

func TestProcessKeepsWhatTheFileSaysItself(t *testing.T) {
	st, root := setupTestStore(t)
	path := filepath.Join(root, "Saga", "a.cbz")
	const pages = `<Pages>
    <Page Image="0" Type="FrontCover" ImageSize="4" ImageWidth="1988" ImageHeight="3056" Bookmark="Start" />
  </Pages>`
	comicWith(t, path, "Saga 1/ComicInfo.xml", "<ComicInfo><Title>Packed in</Title></ComicInfo>",
		"ComicInfo.xml", "<ComicInfo>\n  <Title>Old</Title>\n  <Writer>Hers</Writer>\n  <Penciller>His</Penciller>\n  <Year>2015</Year>\n  "+pages+"\n</ComicInfo>")
	seedIssue(t, st, root, "Saga", "a.cbz", store.IssueMetadataPatch{Title: sp("New")})
	// Those of the first comic of the series.
	if _, err := st.DB().Exec(`UPDATE series SET writer = 'First', year = 1986`); err != nil {
		t.Fatal(err)
	}
	if !New(st, []string{root}, "", time.Millisecond, nil).ProcessOne() {
		t.Fatal("nothing done")
	}
	got, err := archive.ReadDetails(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{pages, "<Title>New</Title>", "<Writer>Hers</Writer>", "<Penciller>His</Penciller>", "<Year>2015</Year>"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if len(zr.File) != 3 || zr.File[0].Name != "Saga 1/ComicInfo.xml" {
		t.Errorf("%d files, first %s", len(zr.File), zr.File[0].Name)
	}
}

// A comic with only a MetronInfo.xml gets a ComicInfo.xml that says as much.
func TestProcessKeepsWhatMetronInfoSays(t *testing.T) {
	st, root := setupTestStore(t)
	path := filepath.Join(root, "Saga", "a.cbz")
	const metron = `<MetronInfo><Number>1</Number><Stories><Story>Old</Story></Stories><CoverDate>2015-03-01</CoverDate><Arcs><Arc><Name>War</Name><Number>2</Number></Arc></Arcs>
<Credits><Credit><Creator>Hers</Creator><Roles><Role>Writer</Role></Roles></Credit><Credit><Creator>Theirs</Creator><Roles><Role>Letterer</Role></Roles></Credit></Credits></MetronInfo>`
	comicWith(t, path, "MetronInfo.xml", metron)
	seedIssue(t, st, root, "Saga", "a.cbz", store.IssueMetadataPatch{Title: sp("New")})
	if !New(st, []string{root}, "", time.Millisecond, nil).ProcessOne() {
		t.Fatal("nothing done")
	}
	got, kept, err := archive.ReadBothDetails(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(kept) != metron {
		t.Errorf("MetronInfo.xml is now %q", kept)
	}
	for _, want := range []string{"<Title>New</Title>", "<Writer>Hers</Writer>", "<Letterer>Theirs</Letterer>", "<Year>2015</Year>", "<StoryArc>War</StoryArc>", "<StoryArcNumber>2</StoryArcNumber>"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
}
