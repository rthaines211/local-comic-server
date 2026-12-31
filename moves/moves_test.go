package moves

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// lib is a library of real files with everything someone can lose on each comic.
type lib struct {
	t      *testing.T
	st     *store.Store
	root   string
	covers string
}

func newLib(t *testing.T, comics ...string) *lib {
	t.Helper()
	st, err := store.NewStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	l := &lib{t: t, st: st, root: t.TempDir(), covers: t.TempDir()}
	store.SetLibraryRoots([]string{l.root})
	t.Cleanup(func() {
		osRename = os.Rename
		store.SetLibraryRoots(nil)
		st.Close()
	})
	in := map[string][]store.Issue{}
	var dirs []string
	for _, c := range comics {
		dir := filepath.Dir(c)
		if in[dir] == nil {
			dirs = append(dirs, dir)
		}
		if err := os.MkdirAll(filepath.Join(l.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(l.root, c), []byte("comic "+c), 0o644); err != nil {
			t.Fatal(err)
		}
		in[dir] = append(in[dir], store.Issue{ID: store.PathToID(c), SeriesID: store.FolderSeriesID(dir), Filename: filepath.Base(c), Position: len(in[dir])})
	}
	for _, dir := range dirs {
		id := store.FolderSeriesID(dir)
		must(t, st.UpsertSeries(store.Series{ID: id, Name: store.SeriesName(filepath.Base(dir)), FolderPath: filepath.Join(l.root, dir),
			IssueCount: len(in[dir]), CoverPath: filepath.Join(dir, in[dir][0].Filename)}))
		must(t, st.ReplaceIssues(id, in[dir]))
		must(t, st.UpsertSeriesMatch(store.SeriesMatch{SeriesID: id, Source: "comicvine", VolumeID: "v-" + dir, State: store.MatchStateConfirmed, Method: "manual"}))
		must(t, os.WriteFile(filepath.Join(l.covers, "series_"+id+".jpg"), []byte("cover "+dir), 0o644))
		for _, iss := range in[dir] {
			page := len(iss.ID) // different for most
			must(t, st.UpsertProgress(store.Progress{ComicID: iss.ID, CurrentPage: page, TotalPages: 900}))
			must(t, st.UpsertIssueMatch(store.IssueMatch{IssueID: iss.ID, Source: "comicvine", UpstreamID: "i-" + iss.Filename, State: store.MatchStateConfirmed, Method: "manual"}))
			l.exec(`INSERT INTO bookmarks (comic_id, page_num) VALUES (?, 4)`, iss.ID)
			l.exec(`INSERT INTO reading_sessions (comic_id, series_id, started_at, ended_at, pages_read, duration_s) VALUES (?, ?, 1, 61, 5, 60)`, iss.ID, id)
		}
	}
	return l
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (l *lib) exec(q string, args ...any) {
	l.t.Helper()
	if _, err := l.st.DB().Exec(q, args...); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lib) start(what string) *Batch { return Start(l.st, []string{l.root}, l.covers, what) }

// state is everything there is, on disk and in the library, to compare. Times
// and row numbers aren't in it.
func (l *lib) state() string {
	l.t.Helper()
	var out []string
	filepath.WalkDir(l.root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(l.root, p)
			out = append(out, fmt.Sprintf("disk %s = %s", rel, b))
		}
		return nil
	})
	covers, _ := os.ReadDir(l.covers)
	for _, c := range covers {
		if strings.HasPrefix(c.Name(), "series_") {
			b, _ := os.ReadFile(filepath.Join(l.covers, c.Name()))
			out = append(out, fmt.Sprintf("picture %s = %s", c.Name(), b))
		}
	}
	for _, q := range []string{
		`SELECT 'series', id, name, folder_path, cover_path, issue_count FROM series`,
		`SELECT 'issue', id, series_id, filename, position, '' FROM issues`,
		`SELECT 'match', series_id, volume_id, state, '', '' FROM series_match`,
		`SELECT 'imatch', issue_id, upstream_id, state, '', '' FROM issue_match`,
		`SELECT 'progress', comic_id, current_page, total_pages, '', '' FROM reading_progress`,
		`SELECT 'bookmark', comic_id, page_num, '', '', '' FROM bookmarks`,
		`SELECT 'session', comic_id, series_id, pages_read, '', '' FROM reading_sessions`,
	} {
		rows, err := l.st.DB().Query(q)
		if err != nil {
			l.t.Fatal(err)
		}
		for rows.Next() {
			v := make([]string, 6)
			if err := rows.Scan(&v[0], &v[1], &v[2], &v[3], &v[4], &v[5]); err != nil {
				l.t.Fatal(err)
			}
			out = append(out, strings.Join(v, " | "))
		}
		rows.Close()
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

func (l *lib) want(before, when string) {
	l.t.Helper()
	if after := l.state(); after != before {
		a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
		for _, x := range a {
			if !slices.Contains(b, x) {
				l.t.Errorf("%s: gone: %s", when, x)
			}
		}
		for _, x := range b {
			if !slices.Contains(a, x) {
				l.t.Errorf("%s: new:  %s", when, x)
			}
		}
	}
}

// kept checks that a comic is on disk and in the library under rel with all of
// its rows, and that the file is the one that was called was.
func (l *lib) kept(was, rel string) {
	l.t.Helper()
	if b, err := os.ReadFile(filepath.Join(l.root, rel)); err != nil || string(b) != "comic "+was {
		l.t.Errorf("%s on disk: %q %v", rel, b, err)
	}
	id := store.PathToID(rel)
	for _, q := range []string{
		`SELECT COUNT(*) FROM issues WHERE id = ?`, `SELECT COUNT(*) FROM reading_progress WHERE comic_id = ?`,
		`SELECT COUNT(*) FROM issue_match WHERE issue_id = ?`, `SELECT COUNT(*) FROM bookmarks WHERE comic_id = ?`,
		`SELECT COUNT(*) FROM reading_sessions s JOIN issues i ON i.id = s.comic_id AND i.series_id = s.series_id WHERE s.comic_id = ?`,
	} {
		var n int
		if err := l.st.DB().QueryRow(q, id).Scan(&n); err != nil || n != 1 {
			l.t.Errorf("%s: %d rows (%v): %s", rel, n, err, q)
		}
	}
	var up string
	l.st.DB().QueryRow(`SELECT upstream_id FROM issue_match WHERE issue_id = ?`, id).Scan(&up)
	if up != "i-"+filepath.Base(was) {
		l.t.Errorf("%s has the match of %s", rel, up)
	}
}

func (l *lib) undoAll() Report {
	l.t.Helper()
	last, err := l.st.LastRenameBatch()
	must(l.t, err)
	if last == nil {
		l.t.Fatal("nothing to undo")
	}
	rep, err := UndoLast(l.st, l.covers, last.ID)
	must(l.t, err)
	return rep
}

func (l *lib) nothingLeft() {
	l.t.Helper()
	last, err := l.st.LastRenameBatch()
	cut, _ := l.st.InterruptedRenames()
	if err != nil || last != nil || len(cut) > 0 {
		l.t.Errorf("left to undo: %+v, cut off: %+v (%v)", last, cut, err)
	}
}

func TestFolderInAPublisherFolderAndUndo(t *testing.T) {
	l := newLib(t, "Marvel/Saga/Saga 001.cbz", "Marvel/Saga/Saga 002.cbz", "Marvel/Saga/Specials/Special 001.cbz", "DC/Saga/Saga 001.cbz")
	l.exec(`UPDATE series SET name = 'Typed special' WHERE id = 'marvel--saga--specials'`)
	before := l.state()
	id, name, err := l.start("x").Folder("marvel--saga", "Saga (2012)")
	if err != nil || id != "marvel--saga-2012" || name != store.SeriesName("Saga (2012)") {
		t.Fatalf("%q %q %v", id, name, err)
	}
	l.kept("Marvel/Saga/Saga 001.cbz", "Marvel/Saga (2012)/Saga 001.cbz")
	l.kept("Marvel/Saga/Saga 002.cbz", "Marvel/Saga (2012)/Saga 002.cbz")
	l.kept("Marvel/Saga/Specials/Special 001.cbz", "Marvel/Saga (2012)/Specials/Special 001.cbz")
	l.kept("DC/Saga/Saga 001.cbz", "DC/Saga/Saga 001.cbz")
	if s, err := l.st.GetSeries("marvel--saga-2012--specials"); err != nil || s.Name != "Typed special" {
		t.Errorf("series inside: %+v %v", s, err)
	}
	if rep := l.undoAll(); rep.Undone != 1 || len(rep.Errors) > 0 {
		t.Errorf("%+v", rep)
	}
	l.want(before, "after undo")
	l.nothingLeft()
}

func TestTypedNamesStayThroughRenameAndUndo(t *testing.T) {
	l := newLib(t, "Marvel/Saga/Saga 001.cbz")
	l.exec(`UPDATE series SET name = 'My Saga'`)
	if _, name, err := l.start("x").Folder("marvel--saga", "Saga 2"); err != nil || name != "My Saga" {
		t.Fatal(name, err)
	}
	l.undoAll()
	if s, _ := l.st.GetSeries("marvel--saga"); s == nil || s.Name != "My Saga" {
		t.Errorf("%+v", s)
	}
	// Typed after the rename: the undo leaves that too.
	if _, _, err := l.start("x").Folder("marvel--saga", "Saga 2"); err != nil {
		t.Fatal(err)
	}
	l.exec(`UPDATE series SET name = 'Later'`)
	l.undoAll()
	if s, _ := l.st.GetSeries("marvel--saga"); s == nil || s.Name != "Later" {
		t.Errorf("%+v", s)
	}
}

// A name from a series.json isn't the folder's, and a drive on a folder inside is
// known by its path.
func TestWhatIsKeptWithAFolderFollows(t *testing.T) {
	l := newLib(t, "Marvel/Saga/Saga 001.cbz")
	l.exec(`UPDATE series SET name = 'Saga!', folder_name = 'Saga!'`)
	must(t, l.st.AddInnerMount(filepath.Join(l.root, "Marvel/Saga/Drive"), true))
	mounts := func(want string) {
		t.Helper()
		if m, err := l.st.InnerMounts(); err != nil || len(m) != 1 || m[0] != filepath.Join(l.root, want) {
			t.Errorf("%v %v", m, err)
		}
	}
	if _, name, err := l.start("x").Folder("marvel--saga", "Saga 2"); err != nil || name != "Saga!" {
		t.Fatal(name, err)
	}
	mounts("Marvel/Saga 2/Drive")
	l.undoAll()
	mounts("Marvel/Saga/Drive")
}

// "Batman/TPB" takes its name from the folder above.
func TestPlainFolderInsideIsNamedAgain(t *testing.T) {
	l := newLib(t, "DC/Batman/Batman 001.cbz", "DC/Batman/TPB/Batman v01.cbz")
	l.exec(`UPDATE series SET name = 'Batman (TPB)' WHERE id = 'dc--batman--tpb'`)
	before := l.state()
	if _, _, err := l.start("x").Folder("dc--batman", "Dark Knight"); err != nil {
		t.Fatal(err)
	}
	if s, err := l.st.GetSeries("dc--dark-knight--tpb"); err != nil || s.Name != "Dark Knight (TPB)" {
		t.Errorf("%+v %v", s, err)
	}
	if id, name, err := l.start("x").Folder("dc--dark-knight--tpb", "Trades and more"); err != nil || name != "Trades and more" {
		t.Errorf("%s %s %v", id, name, err)
	}
	l.undoAll()
	l.undoAll()
	l.want(before, "undone")
}

// A run that renames a folder, moves a comic into it and renames that one.
func bigBatch(t *testing.T, l *lib) {
	t.Helper()
	b := l.start("Organize")
	id, _, err := b.Folder("marvel--saga", "Saga (2012)")
	must(t, err)
	moved, err := b.ToSeries(store.PathToID("Dump/Saga 002.cbz"), id)
	must(t, err)
	_, err = b.Comic(moved, "Saga #002.cbz")
	must(t, err)
	_, err = b.Comic(store.PathToID("Marvel/Saga (2012)/Saga 001.cbz"), "Saga #001.cbz")
	must(t, err)
}

// The comic that moves isn't the cover of its series: the next scan picks that
// again.
func bigLib(t *testing.T) *lib {
	return newLib(t, "Marvel/Saga/Saga 001.cbz", "Dump/Other 001.cbz", "Dump/Saga 002.cbz")
}

func TestWholeBatchIsUndone(t *testing.T) {
	l := bigLib(t)
	before := l.state()
	bigBatch(t, l)
	l.kept("Dump/Saga 002.cbz", "Marvel/Saga (2012)/Saga #002.cbz")
	l.kept("Marvel/Saga/Saga 001.cbz", "Marvel/Saga (2012)/Saga #001.cbz")
	if last, _ := l.st.LastRenameBatch(); last.Count != 4 || last.What != "Organize" {
		t.Errorf("%+v", last)
	}
	if rep := l.undoAll(); rep.Undone != 4 || len(rep.Errors) > 0 {
		t.Errorf("%+v", rep)
	}
	l.want(before, "after undo")
	l.nothingLeft()
}

func TestUndoPutsASeriesBackThatWasEmptied(t *testing.T) {
	l := newLib(t, "Marvel/Saga/Saga 001.cbz", "Dump/Saga 002.cbz")
	if _, err := l.start("x").ToSeries(store.PathToID("Dump/Saga 002.cbz"), "marvel--saga"); err != nil {
		t.Fatal(err)
	}
	l.exec(`DELETE FROM series WHERE id = 'dump'`) // as a scan does
	must(t, os.Remove(filepath.Join(l.root, "Dump")))
	if rep := l.undoAll(); rep.Undone != 1 {
		t.Fatalf("%+v", rep)
	}
	l.kept("Dump/Saga 002.cbz", "Dump/Saga 002.cbz")
	if s, err := l.st.GetSeries("dump"); err != nil || s.IssueCount != 1 {
		t.Errorf("%+v %v", s, err)
	}
}

// --- Names that are taken.

func TestTakenNamesAreRefusedAndNothingChanges(t *testing.T) {
	l := newLib(t, "A/One.cbz", "A/Two.cbz", "B/One.cbz", "B/Deep/One.cbz")
	must(t, os.Mkdir(filepath.Join(l.root, "Empty"), 0o755))
	must(t, os.WriteFile(filepath.Join(l.root, "A/Unlisted.cbz"), []byte("mine"), 0o644))
	must(t, os.Symlink("/nowhere", filepath.Join(l.root, "A/Link.cbz")))
	before := l.state()
	one := store.PathToID("A/One.cbz")
	for name, c := range map[string]struct {
		do   func(b *Batch) error
		want error
	}{
		"a comic":            {func(b *Batch) error { _, err := b.Comic(one, "Two.cbz"); return err }, fileTaken},
		"a file":             {func(b *Batch) error { _, err := b.Comic(one, "Unlisted.cbz"); return err }, fileTaken},
		"a link to nowhere":  {func(b *Batch) error { _, err := b.Comic(one, "Link.cbz"); return err }, fileTaken},
		"moved onto another": {func(b *Batch) error { _, err := b.ToSeries(one, "b"); return err }, fileTaken},
		"a series":           {func(b *Batch) error { _, _, err := b.Folder("a", "B"); return err }, folderTaken},
		"an empty folder":    {func(b *Batch) error { _, _, err := b.Folder("a", "Empty"); return err }, folderTaken},
	} {
		if err := c.do(l.start("x")); err != c.want {
			t.Errorf("%s: %v", name, err)
		}
		l.want(before, name)
	}
	l.nothingLeft()
}

// The file under the new name is gone from the disk, but its place is kept in
// the library until a scan, and it could come back.
func TestNameTheLibraryStillListsIsRefused(t *testing.T) {
	l := newLib(t, "A/One.cbz", "A/Two.cbz", "B/One.cbz")
	must(t, os.Remove(filepath.Join(l.root, "A/Two.cbz")))
	must(t, os.RemoveAll(filepath.Join(l.root, "B")))
	before := l.state()
	if _, err := l.start("x").Comic(store.PathToID("A/One.cbz"), "Two.cbz"); err != listed {
		t.Errorf("comic: %v", err)
	}
	if _, _, err := l.start("x").Folder("a", "B"); err != seriesTaken {
		t.Errorf("folder: %v", err)
	}
	l.want(before, "refused")
}

func TestComicDoesNotGetThePlaceOfADeletedOne(t *testing.T) {
	l := newLib(t, "A/One.cbz")
	gone := store.PathToID("A/Two.cbz")
	must(t, l.st.UpsertProgress(store.Progress{ComicID: gone, CurrentPage: 77, TotalPages: 80}))
	id, err := l.start("x").Comic(store.PathToID("A/One.cbz"), "Two.cbz")
	if err != nil || id != gone {
		t.Fatal(id, err)
	}
	if p, err := l.st.GetProgress(id); err != nil || p.CurrentPage == 77 {
		t.Errorf("%+v %v", p, err)
	}
	l.kept("A/One.cbz", "A/Two.cbz")
}

func TestAddedFolderInsideIsNotRenamed(t *testing.T) {
	l := newLib(t, "Marvel/Saga/Saga 001.cbz")
	for _, added := range []string{"Marvel/Saga", "Marvel/Saga/Specials"} {
		b := Start(l.st, []string{l.root, filepath.Join(l.root, added)}, "", "x")
		if _, _, err := b.Folder("marvel--saga", "Saga 2"); err != addedFolder {
			t.Errorf("%s: %v", added, err)
		}
	}
	if _, _, err := Start(l.st, []string{l.root, filepath.Join(l.root, "Marvel/Saga Extra")}, "", "x").Folder("marvel--saga", "Saga 2"); err != nil {
		t.Errorf("a folder with a longer name: %v", err)
	}
}

func TestUndoWithTheOldNameTakenKeepsBothAndCanBeTriedAgain(t *testing.T) {
	l := bigLib(t)
	before := l.state()
	bigBatch(t, l)
	mine := filepath.Join(l.root, "Dump/Saga 002.cbz")
	must(t, os.WriteFile(mine, []byte("a new download"), 0o644))
	rep := l.undoAll()
	if rep.Undone != 3 || len(rep.Errors) != 1 || !strings.Contains(rep.Errors[0], "something else is called Saga 002.cbz now") {
		t.Fatalf("%+v", rep)
	}
	if b, _ := os.ReadFile(mine); string(b) != "a new download" {
		t.Fatalf("overwritten: %s", b)
	}
	// The folder it is in got its old name back, and it is still known there.
	l.kept("Dump/Saga 002.cbz", "Marvel/Saga/Saga 002.cbz")
	must(t, os.Remove(mine))
	if rep := l.undoAll(); rep.Undone != 1 || len(rep.Errors) > 0 {
		t.Fatalf("again: %+v", rep)
	}
	l.want(before, "after the second try")
	l.nothingLeft()
}

func TestUndoOnlyTakesBackTheBatchThatWasShown(t *testing.T) {
	l := newLib(t, "A/One.cbz", "B/One.cbz")
	_, err := l.start("first").Comic(store.PathToID("A/One.cbz"), "1.cbz")
	must(t, err)
	first, _ := l.st.LastRenameBatch()
	_, err = l.start("second").Comic(store.PathToID("B/One.cbz"), "1.cbz")
	must(t, err)
	state := l.state()
	var no Refusal
	if _, err := UndoLast(l.st, "", first.ID); !errors.As(err, &no) {
		t.Errorf("an old one: %v", err)
	}
	l.want(state, "refused")
	second, _ := l.st.LastRenameBatch()
	_, err = UndoLast(l.st, "", second.ID)
	must(t, err)
	if _, err := UndoLast(l.st, "", second.ID); !errors.As(err, &no) { // a double click
		t.Errorf("twice: %v", err)
	}
	l.kept("A/One.cbz", "A/1.cbz")
	l.undoAll() // the one before is next
	l.kept("A/One.cbz", "A/One.cbz")
}

func TestUndoDropsWhatIsGoneAndDoesTheRest(t *testing.T) {
	l := newLib(t, "A/One.cbz", "A/Two.cbz")
	b := l.start("x")
	for _, n := range []string{"One", "Two"} {
		_, err := b.Comic(store.PathToID("A/"+n+".cbz"), n+" b.cbz")
		must(t, err)
	}
	must(t, os.Remove(filepath.Join(l.root, "A/Two b.cbz")))
	if rep := l.undoAll(); rep.Undone != 1 || len(rep.Errors) != 1 {
		t.Errorf("%+v", rep)
	}
	l.kept("A/One.cbz", "A/One.cbz")
	l.nothingLeft()
}

func TestUndoOfAComicThatBecameACBZSince(t *testing.T) {
	l := newLib(t, "A/One.cbr")
	id, err := l.start("x").Comic(store.PathToID("A/One.cbr"), "1.cbr")
	must(t, err)
	must(t, os.Rename(filepath.Join(l.root, "A/1.cbr"), filepath.Join(l.root, "A/1.cbz")))
	must(t, l.st.MigrateComicIDFull(id, store.PathToID("A/1.cbz"), "1.cbz"))
	if rep := l.undoAll(); rep.Undone != 1 {
		t.Errorf("%+v", rep)
	}
	l.kept("A/One.cbr", "A/One.cbz")
}

func TestUndoWaitsForADiskThatIsAway(t *testing.T) {
	l := newLib(t, "A/One.cbz")
	_, err := l.start("x").Comic(store.PathToID("A/One.cbz"), "1.cbz")
	must(t, err)
	must(t, os.Rename(l.root, l.root+"-away"))
	last, _ := l.st.LastRenameBatch()
	var no Refusal
	if _, err := UndoLast(l.st, "", last.ID); !errors.As(err, &no) {
		t.Errorf("%v", err)
	}
	must(t, os.Rename(l.root+"-away", l.root))
	l.undoAll()
	l.kept("A/One.cbz", "A/One.cbz")
}

func TestOldBatchesAreForgotten(t *testing.T) {
	l := newLib(t, "A/One.cbz")
	id := store.PathToID("A/One.cbz")
	for i := range 30 {
		var err error
		id, err = l.start("x").Comic(id, fmt.Sprintf("%d.cbz", i))
		must(t, err)
	}
	var n int
	l.st.DB().QueryRow(`SELECT COUNT(*) FROM renames`).Scan(&n)
	if n != 20 {
		t.Errorf("%d kept", n)
	}
	for range 20 {
		l.undoAll()
	}
	l.kept("A/One.cbz", "A/9.cbz")
	l.nothingLeft()
}

// --- Interruptions.

type step struct {
	name string
	do   func(l *lib)
}

var steps = []step{
	{"folder", func(l *lib) { l.start("x").Folder("marvel--saga", "Saga (2012)") }},
	{"comic", func(l *lib) { l.start("x").Comic(store.PathToID("Marvel/Saga/Saga 001.cbz"), "1.cbz") }},
	{"move", func(l *lib) { l.start("x").ToSeries(store.PathToID("Dump/Saga 002.cbz"), "marvel--saga") }},
}

type crash struct{}

// cutOff runs f and stops it dead at the first rename on disk: before or after.
func cutOff(after bool, f func()) {
	osRename = func(a, b string) error {
		osRename = os.Rename
		if after {
			if err := os.Rename(a, b); err != nil {
				return err
			}
		}
		panic(crash{})
	}
	defer func() {
		osRename = os.Rename
		if r := recover(); r != nil && r != (crash{}) {
			panic(r)
		}
	}()
	f()
}

func TestCrashDuringARenameIsMadeGood(t *testing.T) {
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			whole := bigLib(t)
			s.do(whole)
			l := bigLib(t)
			before := l.state()
			if before == strings.ReplaceAll(whole.state(), whole.root, l.root) {
				t.Fatal("nothing renamed")
			}
			cutOff(false, func() { s.do(l) })
			Recover(l.st, l.covers)
			l.want(before, "cut off before the disk")
			l.nothingLeft()

			cutOff(true, func() { s.do(l) })
			Recover(l.st, l.covers)
			l.want(strings.ReplaceAll(whole.state(), whole.root, l.root), "cut off after the disk")

			// And the same twice for its undo.
			done := l.state()
			cutOff(false, func() { l.undoAll() })
			Recover(l.st, l.covers)
			l.want(done, "undo cut off before the disk")
			cutOff(true, func() { l.undoAll() })
			Recover(l.st, l.covers)
			l.want(before, "undo cut off after the disk")
			l.nothingLeft()
		})
	}
}

func TestFullDiskChangesNothing(t *testing.T) {
	for _, s := range steps {
		l := bigLib(t)
		before := l.state()
		osRename = func(a, b string) error { return &os.LinkError{Op: "rename", Old: a, New: b, Err: syscall.ENOSPC} }
		s.do(l)
		osRename = os.Rename
		l.want(before, s.name)
		l.nothingLeft()
		s.do(l)
		done := l.state()
		osRename = func(a, b string) error { return syscall.ENOSPC }
		if rep := l.undoAll(); rep.Undone != 0 || len(rep.Errors) != 1 || !strings.Contains(rep.Errors[0], "disk is full") {
			t.Errorf("%s: %+v", s.name, rep)
		}
		osRename = os.Rename
		l.want(done, s.name+", undo")
		l.undoAll()
		l.want(before, s.name+", undo again")
	}
}

// The library file can't be written: the disk gets its old name back. When even
// that fails, the next look makes it good.
func TestLibraryThatCannotBeWritten(t *testing.T) {
	const broken = `CREATE TRIGGER broken BEFORE UPDATE OF id ON issues BEGIN SELECT RAISE(FAIL, 'disk full'); END`
	for _, s := range steps {
		l := bigLib(t)
		before := l.state()
		l.exec(broken)
		s.do(l)
		l.want(before, s.name)
		l.nothingLeft()

		n := 0
		osRename = func(a, b string) error {
			if n++; n > 1 {
				return errors.New("gone")
			}
			return os.Rename(a, b)
		}
		s.do(l)
		osRename = os.Rename
		l.exec(`DROP TRIGGER broken`)
		Recover(l.st, l.covers)
		whole := bigLib(t)
		s.do(whole)
		store.SetLibraryRoots([]string{l.root})
		l.want(strings.ReplaceAll(whole.state(), whole.root, l.root), s.name+", not put back")
		l.undoAll()
		l.want(before, s.name+", undone")
	}
}

func TestErrorsAPersonCanDoSomethingAbout(t *testing.T) {
	l := newLib(t, "A/One.cbz")
	for _, c := range []struct{ err, want error }{{syscall.ENOSPC, diskFull}, {syscall.EACCES, notAllowed}, {syscall.EROFS, notAllowed}} {
		osRename = func(a, b string) error { return &os.LinkError{Op: "rename", Old: a, New: b, Err: c.err} }
		if _, err := l.start("x").Comic(store.PathToID("A/One.cbz"), "1.cbz"); err != c.want {
			t.Errorf("comic, %v: %v", c.err, err)
		}
		if _, _, err := l.start("x").Folder("a", "B"); err != c.want {
			t.Errorf("folder, %v: %v", c.err, err)
		}
	}
}

func TestComicTheLibraryDoesNotListYet(t *testing.T) {
	l := newLib(t, "A/One.cbz")
	p := filepath.Join(l.root, "A/New.cbz")
	must(t, os.WriteFile(p, []byte("new"), 0o644))
	before := l.state()
	id, err := l.start("x").Unlisted(l.root, p, "Newer.cbz")
	if err != nil || id != store.PathToID("A/Newer.cbz") {
		t.Fatal(id, err)
	}
	l.undoAll()
	l.want(before, "undone")
}
