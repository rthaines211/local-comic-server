package writeback

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// batman is a series of 2016 whose first comic is by Tom King, with comics that
// say info, in order, starting with number 1.
func batman(t *testing.T, info ...string) (*store.Store, func(n int) string, func()) {
	t.Helper()
	st, root := setupTestStore(t)
	name := func(n int) string { return fmt.Sprintf("Batman %03d.cbz", n) }
	for i, x := range info {
		comicWith(t, filepath.Join(root, "Batman (2016)", name(i+1)), "ComicInfo.xml", "<ComicInfo>"+x+"</ComicInfo>")
		seedIssue(t, st, root, "Batman (2016)", name(i+1), store.IssueMetadataPatch{Number: sp(fmt.Sprint(i + 1))})
	}
	exec(t, st, `UPDATE series SET writer = 'Tom King', penciller = 'David Finch', publisher = 'DC Comics', year = 2016`)
	exec(t, st, `INSERT INTO series_genres(series_id, genre) SELECT id, 'Horror' FROM series`)
	says := func(n int) string {
		t.Helper()
		x, err := archive.ReadDetails(filepath.Join(root, "Batman (2016)", name(n)))
		if err != nil {
			t.Fatal(err)
		}
		return string(x)
	}
	return st, says, func() {
		t.Helper()
		w := New(st, []string{root}, "", time.Millisecond, nil)
		w.OnResult = func(id string, err error) {
			if err != nil {
				t.Errorf("%s: %v", id, err)
			}
		}
		for w.ProcessOne() {
		}
	}
}

func exec(t *testing.T, st *store.Store, q string, args ...any) {
	t.Helper()
	if _, err := st.DB().Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func comicID(n int) string { return store.PathToID(fmt.Sprintf("Batman (2016)/Batman %03d.cbz", n)) }

func has(t *testing.T, about, xml string, want ...string) {
	t.Helper()
	for _, w := range want {
		if not, ok := strings.CutPrefix(w, "no "); ok && strings.Contains(xml, not) {
			t.Errorf("%s: has %s in\n%s", about, not, xml)
		} else if !ok && !strings.Contains(xml, w) {
			t.Errorf("%s: no %s in\n%s", about, w, xml)
		}
	}
}

// Task 383: what LCS has from the first comic, or from the list of everyone who
// ever worked on the series, isn't said of the others.
func TestEachIssueKeepsItsOwnPeople(t *testing.T) {
	st, says, write := batman(t, "<Writer>Tom King</Writer>", "<Writer>Guest Writer</Writer><Genre>Comedy</Genre>", "", "<Writer>Old</Writer>")
	exec(t, st, `INSERT INTO series_enrichment(series_id, comicvine_volume_id, creators, status, enriched_at)
		SELECT id, 7, '[{"name":"Tom King","role":"writer"},{"name":"Everyone Else","role":"writer, inker"}]', 'auto', 0 FROM series`)
	exec(t, st, `INSERT INTO issue_enrichment(issue_id, comicvine_issue_id, creators, enriched_at) VALUES(?, 0, '[{"name":"Its Own","role":"writer"}]', 0)`, comicID(4))
	write()
	has(t, "2, names its own", says(2), "<Writer>Guest Writer</Writer>", "<Genre>Comedy</Genre>", "no <Penciller>", "no <Inker>")
	has(t, "3, names nobody", says(3), "no <Writer>", "no <Penciller>", "no <Inker>", "no <Genre>", "<Publisher>DC Comics</Publisher>")
	has(t, "4, named by its match", says(4), "<Writer>Its Own</Writer>")
}

// Task 384.
func TestSomeoneWithTwoJobsIsInBothFields(t *testing.T) {
	st, says, write := batman(t, "")
	exec(t, st, `INSERT INTO issue_enrichment(issue_id, comicvine_issue_id, creators, enriched_at)
		VALUES(?, 0, '[{"name":"Ann","role":"penciler, inker"},{"name":"Bo","role":"artist, penciler, cover"},{"name":"Cy","role":"script"},{"name":"Cy","role":"plot"}]', 0)`, comicID(1))
	write()
	has(t, "it", says(1), "<Penciller>Ann, Bo</Penciller>", "<Inker>Ann</Inker>", "<CoverArtist>Bo</CoverArtist>", "<Writer>Cy</Writer>")
}

// Tasks 385 and 424.
func TestTheSeriesYearIsTheVolume(t *testing.T) {
	st, says, write := batman(t, "<Year>2020</Year>", "", "<Volume>3</Volume><Year>2020</Year><Month>5</Month><Day>6</Day>", "")
	exec(t, st, `INSERT INTO series_enrichment(series_id, comicvine_volume_id, start_year, status, enriched_at) SELECT id, 7, 2016, 'auto', 0 FROM series`)
	exec(t, st, `INSERT INTO issue_enrichment(issue_id, comicvine_issue_id, cover_date, enriched_at) VALUES(?, 1, '2021', 0), (?, 2, '2021-02', 0)`, comicID(3), comicID(4))
	write()
	has(t, "says its year", says(1), "<Year>2020</Year>", "<Volume>2016</Volume>")
	has(t, "says none", says(2), "no <Year>", "<Volume>2016</Volume>")
	has(t, "has a volume and a whole date", says(3), "<Volume>3</Volume>", "<Year>2020</Year>", "<Month>5</Month>", "<Day>6</Day>")
	has(t, "gets a date", says(4), "<Year>2021</Year>", "<Month>2</Month>", "no <Day>")

	// The match is corrected.
	exec(t, st, `UPDATE series_enrichment SET start_year = 2011`)
	if err := st.EnqueueWriteback(comicID(1), comicID(3)); err != nil {
		t.Fatal(err)
	}
	write()
	has(t, "had the wrong one from LCS", says(1), "<Volume>2011</Volume>")
	has(t, "has its own", says(3), "<Volume>3</Volume>")
}

// A first comic's year isn't when its series began.
func TestAComicsYearIsNotTheVolume(t *testing.T) {
	st, root := setupTestStore(t)
	path := filepath.Join(root, "Batman", "Batman 020.cbz")
	comicWith(t, path)
	seedIssue(t, st, root, "Batman", "Batman 020.cbz", store.IssueMetadataPatch{Title: sp("New")})
	exec(t, st, `UPDATE series SET year = 2018`)
	New(st, []string{root}, "", time.Millisecond, nil).ProcessOne()
	x, err := archive.ReadDetails(path)
	if err != nil {
		t.Fatal(err)
	}
	has(t, "it", string(x), "<Title>New</Title>", "no <Volume>", "no <Year>")
}

// Task 386, and what is typed for the whole series.
func TestTypedPeopleGoWhereTheyWereTyped(t *testing.T) {
	st, says, write := batman(t, "<Writer>Tom King</Writer><Penciller>Hers</Penciller>", "", "<Writer>Guest Writer</Writer>")
	exec(t, st, `INSERT INTO issue_enrichment(issue_id, comicvine_issue_id, creators, enriched_at) VALUES(?, 0, '[{"name":"The Match","role":"writer, inker"}]', 0)`, comicID(2))
	if err := st.UpdateIssueMetadata(comicID(1), store.IssueMetadataPatch{Writer: sp("Typed For One")}); err != nil {
		t.Fatal(err)
	}
	series := func(writer string) {
		t.Helper()
		if err := st.UpdateSeriesMetadata(store.PathToID("Batman (2016)"), store.SeriesMetadataPatch{Writer: &writer}); err != nil {
			t.Fatal(err)
		}
		if err := st.EnqueueWriteback(comicID(1), comicID(2), comicID(3)); err != nil {
			t.Fatal(err)
		}
		write()
	}
	series("Typed For Al")
	has(t, "typed for this one", says(1), "<Writer>Typed For One</Writer>", "<Penciller>Hers</Penciller>")
	has(t, "typed for the series", says(2), "<Writer>Typed For Al</Writer>", "<Inker>The Match</Inker>")
	has(t, "names its own", says(3), "<Writer>Guest Writer</Writer>")
	series("Typed For All")
	has(t, "corrected", says(2), "<Writer>Typed For All</Writer>")
	has(t, "names its own", says(3), "<Writer>Guest Writer</Writer>")
}

// What LCS guessed from a name doesn't replace what the comic says.
func TestGuessesDontReplaceWhatTheComicSays(t *testing.T) {
	own := "<Series>Batman: The Bat</Series><Number>001</Number><Publisher>DC</Publisher><Format>Annual</Format>"
	st, says, write := batman(t, own)
	exec(t, st, `UPDATE issues SET format = 'single'`)
	exec(t, st, `INSERT INTO issue_enrichment(issue_id, comicvine_issue_id, title, enriched_at) VALUES(?, 0, 'New', 0)`, comicID(1))
	write()
	has(t, "it", says(1), own, "<Title>New</Title>")
}

// A comic that says it all already isn't touched, and a CBR isn't converted.
func TestNothingNewLeavesTheFileAlone(t *testing.T) {
	st, root := setupTestStore(t)
	for _, name := range []string{"a.cbz", "b.cbr"} {
		path := filepath.Join(root, "Saga", name)
		comicWith(t, path, "ComicInfo.xml", "<ComicInfo><Series>Saga</Series><Number>1</Number><Title>Same</Title><PageCount>1</PageCount></ComicInfo>")
		old := time.Now().Add(-time.Hour)
		os.Chtimes(path, old, old)
		before, _ := os.ReadFile(path)
		seedIssue(t, st, root, "Saga", name, store.IssueMetadataPatch{Title: sp("Same")})
		New(st, []string{root}, "", time.Millisecond, nil).ProcessOne()
		after, err := os.ReadFile(path)
		fi, serr := os.Stat(path)
		if err != nil || serr != nil || !bytes.Equal(before, after) || fi.ModTime().Unix() != old.Unix() {
			t.Errorf("%s changed: %v, %v", name, err, serr)
		}
	}
	if c, err := st.CountWritebackByStatus(); err != nil || c["done"] != 2 {
		t.Errorf("%v, %v", c, err)
	}
}

// Task 393: the preview says what the write then does.
func TestThePlanIsWhatIsWritten(t *testing.T) {
	st, root := setupTestStore(t)
	path := filepath.Join(root, "Saga (2012)", "a.cbr")
	before := comicWith(t, path, "ComicInfo.xml", "<ComicInfo><Title>Old</Title><Writer>Hers</Writer></ComicInfo>")
	id := seedIssue(t, st, root, "Saga (2012)", "a.cbr", store.IssueMetadataPatch{Title: sp("New")})
	p, err := PlanFor(st, id)
	if err != nil {
		t.Fatal(err)
	}
	want := "[{Title Old New} {Series  Saga} {Number  1} {Volume  2012} {PageCount  1}]"
	if fmt.Sprint(p.Changes) != want || p.NewFilename != "a.cbz" || p.Kept != "" {
		t.Errorf("%v\n%+v", p.Changes, p)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("looking changed the comic")
	}
	New(st, []string{root}, "", time.Millisecond, nil).ProcessOne()
	id = store.PathToID("Saga (2012)/a.cbz")
	if p, err = PlanFor(st, id); err != nil || len(p.Changes) != 0 || p.NewFilename != "" {
		t.Errorf("afterwards: %+v, %v", p, err)
	}
	x, _ := archive.ReadDetails(filepath.Join(root, "Saga (2012)", "a.cbz"))
	has(t, "written", string(x), "<Title>New</Title>", "<Writer>Hers</Writer>", "<Volume>2012</Volume>", "<PageCount>1</PageCount>")
}

func TestThePlanSaysWhyAComicStays(t *testing.T) {
	st, root := setupTestStore(t)
	p, err := PlanFor(st, seedIssue(t, st, root, "Saga", "a.pdf", store.IssueMetadataPatch{Title: sp("New")}))
	if err != nil || p.Kept == "" || len(p.Changes) != 0 {
		t.Errorf("%+v, %v", p, err)
	}
	comicWith(t, filepath.Join(root, "Saga", "b.cbz"), "ComicInfo.xml", "<ComicInfo><Title>Cut")
	if _, err := PlanFor(st, seedIssue(t, st, root, "Saga", "b.cbz", store.IssueMetadataPatch{})); err == nil || !strings.Contains(Reason(err), "in full") {
		t.Error(err)
	}
	if _, err := PlanFor(st, seedIssue(t, st, root, "Saga", "gone.cbz", store.IssueMetadataPatch{})); err == nil || !strings.Contains(Reason(err), "isn't there") {
		t.Error(err)
	}
}
