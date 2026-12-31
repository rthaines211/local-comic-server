package organize

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/moves"
	"github.com/rthaines211/gutter-server/store"
)

func TestApplyInPublisherFoldersAndUndo(t *testing.T) {
	st, m := newTestFixture(t)
	root := t.TempDir()
	store.SetLibraryRoots([]string{root})
	defer store.SetLibraryRoots(nil)
	saveDefaultTemplate(t, st, "{series} #{number:03} ({year})")

	// Two publishers with a "saga v1" each, and a series inside one of them.
	for rel, c := range map[string]struct{ volume, issue, number string }{
		"Image/saga v1":       {"49019", "317966", "1"},
		"Marvel/saga v1":      {"49019", "317967", "2"},
		"Image/saga v1/other": {"51234", "400001", "3"},
	} {
		file := "old " + c.number + ".cbz"
		mustWriteFile(t, filepath.Join(root, rel, file))
		id := store.FolderSeriesID(rel)
		comic := store.PathToID(filepath.Join(rel, file))
		seed(t, st, store.Series{ID: id, Name: "x", FolderPath: filepath.Join(root, rel), IssueCount: 1},
			[]store.Issue{{ID: comic, SeriesID: id, Filename: file, Number: c.number}}, c.volume, map[string]string{comic: c.issue})
		if err := st.UpsertProgress(store.Progress{ComicID: comic, CurrentPage: 3, TotalPages: 10}); err != nil {
			t.Fatal(err)
		}
	}
	report, err := New(st, m, []string{root}, "").Apply("")
	if err != nil || report.Applied != 6 || report.Skipped != 0 {
		t.Fatalf("%+v %v", report, err)
	}
	for _, rel := range []string{
		"Image/Saga (2012)/Saga #001 (2012).cbz",
		"Marvel/Saga (2012)/Saga #002 (2012).cbz",
		"Image/Saga (2012)/Other Book (2012)/Other Book #003 (2012).cbz",
	} {
		mustExist(t, filepath.Join(root, rel))
		if p, err := st.GetProgress(store.PathToID(rel)); err != nil || p.CurrentPage != 3 {
			t.Errorf("%s: %+v %v", rel, p, err)
		}
	}

	last, err := st.LastRenameBatch()
	if err != nil || last == nil || last.Count != 6 || last.What != "Organize: all series" {
		t.Fatalf("%+v %v", last, err)
	}
	if rep, err := moves.UndoLast(st, "", last.ID); err != nil || rep.Undone != 6 {
		t.Fatalf("%+v %v", rep, err)
	}
	for _, rel := range []string{"Image/saga v1/old 1.cbz", "Marvel/saga v1/old 2.cbz", "Image/saga v1/other/old 3.cbz"} {
		mustExist(t, filepath.Join(root, rel))
		if p, err := st.GetProgress(store.PathToID(rel)); err != nil || p.CurrentPage != 3 {
			t.Errorf("%s: %+v %v", rel, p, err)
		}
	}
	if left, _ := os.ReadDir(root); len(left) != 2 {
		t.Errorf("%v", left)
	}
}
