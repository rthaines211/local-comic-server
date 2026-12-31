package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// fileArcs is every arc as "name (publisher, years) source: file, file".
func fileArcs(t *testing.T, st *store.Store) []string {
	t.Helper()
	arcs, err := st.ListArcsUpdatedSince(0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range arcs {
		ids, err := st.ListArcIssueIDs(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		var files []string
		for _, id := range ids {
			var f string
			st.DB().QueryRow(`SELECT filename FROM issues WHERE id = ?`, id).Scan(&f)
			files = append(files, strings.TrimSuffix(f, ".cbz"))
		}
		out = append(out, fmt.Sprintf("%s (%s, %d-%d) %s: %s", a.Name, a.Publisher, a.StartYear, a.EndYear, a.Source, strings.Join(files, ", ")))
	}
	slices.Sort(out)
	return out
}

func TestArcsNamedInComics(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	dc, marvel := "<Publisher>DC Comics</Publisher>", "<Publisher>Marvel</Publisher>"
	tagged(t, root, "Batman/Batman 491.cbz", dc+"<Year>1993</Year><StoryArc>Knightfall</StoryArc><StoryArcNumber>1</StoryArcNumber>")
	tagged(t, root, "Batman/Batman 492.cbz", dc+"<Year>1993</Year><StoryArc>knightfall, Origin</StoryArc><StoryArcNumber>3, 1</StoryArcNumber>")
	tagged(t, root, "Batman/Batman 10.cbz", dc+"<Year>1990</Year><StoryArc>Origin</StoryArc>")
	tagged(t, root, "Detective Comics/Detective Comics 659.cbz", dc+"<Year>1994</Year><StoryArc>Knightfall</StoryArc><StoryArcNumber>2</StoryArcNumber>")
	tagged(t, root, "Hulk/Hulk 1.cbz", marvel+"<Year>2002</Year><StoryArc>Origin</StoryArc>")
	tagged(t, root, "Hulk/Hulk 2.cbz", marvel+"<Year>2001</Year><StoryArc>Origin</StoryArc>")
	tagged(t, root, "Hulk/Hulk 3.cbz", marvel+"<Year>2001</Year><StoryArc>Alone</StoryArc>")
	mustScan(t, srv, root)
	read := func() int {
		t.Helper()
		if err := ReadFileDetails(srv.Store, func() bool { return false }); err != nil {
			t.Fatal(err)
		}
		n, err := srv.Store.RebuildFileArcs()
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	want := func(what string, list ...string) {
		t.Helper()
		if got := fileArcs(t, srv.Store); !slices.Equal(got, list) {
			t.Errorf("%s:\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(list, "\n"))
		}
	}
	read()
	originDC, originMarvel := "Origin (DC Comics, 1990-1993) file: Batman 492, Batman 10", "Origin (Marvel, 2001-2002) file: Hulk 2, Hulk 1"
	want("at first", "Knightfall (DC Comics, 1993-1994) file: Batman 491, Detective Comics 659, Batman 492", originDC, originMarvel)
	if n := read(); n != 0 {
		t.Errorf("%d arcs changed without a reason", n)
	}

	// Someone's own arc of that name takes its place, and it comes back after.
	ids := []string{pathToID("Batman/Batman 10.cbz")}
	if err := srv.Store.UpsertUserArc("mine", "KNIGHTFALL", ids); err != nil {
		t.Fatal(err)
	}
	read()
	want("beside mine", "KNIGHTFALL (, 0-0) user: Batman 10", originDC, originMarvel)
	if err := srv.Store.DeleteUserArc("mine"); err != nil {
		t.Fatal(err)
	}

	// A comic whose details changed, by way of the background reader.
	tagged(t, root, "Hulk/Hulk 2.cbz", marvel+"<Year>2001</Year><StoryArc>Alone</StoryArc><StoryArcNumber>1</StoryArcNumber><Notes>x</Notes>")
	mustScan(t, srv, root)
	done := make(chan struct{}, 9)
	StartDetailsReader(srv.Store, func() bool { return false }, nil, func() { done <- struct{}{} })
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the reader never finished")
	}
	want("retagged", "Alone (Marvel, 2001-2001) file: Hulk 2, Hulk 3", "Knightfall (DC Comics, 1993-1994) file: Batman 491, Detective Comics 659, Batman 492", originDC)
}

// A comic with only a MetronInfo.xml shows its details, and its arcs count.
func TestMetronInfoIsShown(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	for i, date := range []string{"2015-03-01", "2015-04-01"} {
		writeZipOf(t, fmt.Sprintf("%s/Saga/Saga %d.cbz", root, i+1), "1.jpg", picture(t, 40, 60, red), "MetronInfo.xml", []byte(fmt.Sprintf(
			`<MetronInfo><Publisher><Name>Image Comics</Name></Publisher><Series><Name>Saga</Name></Series><Stories><Story>Part %d</Story></Stories><Summary>War.</Summary><CoverDate>%s</CoverDate>
<Arcs><Arc><Name>The War</Name><Number>%d</Number></Arc></Arcs><Credits><Credit><Creator>Brian K. Vaughan</Creator><Roles><Role>Writer</Role></Roles></Credit></Credits></MetronInfo>`, i+1, date, 2-i)))
	}
	mustScan(t, srv, root)
	if err := ReadFileDetails(srv.Store, func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Store.RebuildFileArcs(); err != nil {
		t.Fatal(err)
	}
	if got := shown(t, srv, 0); got["Saga 1.cbz"] != "Part 1 | War. | 2015-03-01" {
		t.Errorf("%q", got)
	}
	info, err := srv.readComicInfo(pathToID("Saga/Saga 1.cbz"))
	if err != nil || info.Writer != "Brian K. Vaughan" || info.Publisher != "Image Comics" {
		t.Errorf("%+v, %v", info, err)
	}
	all, _ := srv.Store.ListSeries()
	if len(all) != 1 || all[0].Writer != "Brian K. Vaughan" {
		t.Errorf("series %+v", all)
	}
	if got := fileArcs(t, srv.Store); !slices.Equal(got, []string{"The War (Image Comics, 2015-2015) file: Saga 2, Saga 1"}) {
		t.Errorf("arcs %q", got)
	}
}
