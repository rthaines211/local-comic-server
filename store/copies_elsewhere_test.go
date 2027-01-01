package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func elsewhereNotice1(t *testing.T, s *Store, now time.Time) string {
	t.Helper()
	all := s.elsewhereNotices(now)
	if len(all) == 0 {
		return ""
	}
	return all[0].Text
}

func filesIn(t *testing.T, dir string) (names []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestNightlyCopiesGoToAnotherDisk(t *testing.T) {
	s, dbPath := usedLibrary(t)
	disk := t.TempDir()
	s.KeepCopiesIn(disk)
	night := func(day int) {
		if _, err := s.copyTonight(dbPath, time.Date(2027, 2, day, 3, 10, 0, 0, time.Local)); err != nil {
			t.Fatal(err)
		}
		s.copyElsewhere(dbPath)
	}
	for d := 1; d <= 10; d++ {
		night(d)
	}
	folder := filepath.Join(disk, s.elsewhereFolder())
	os.WriteFile(filepath.Join(folder, "gutter-nightly-mine.db"), nil, 0o644) // someone's own
	night(11)
	got := filesIn(t, folder)
	want := []string{"gutter-nightly-2027-02-05.db", "gutter-nightly-2027-02-06.db", "gutter-nightly-2027-02-07.db", "gutter-nightly-2027-02-08.db",
		"gutter-nightly-2027-02-09.db", "gutter-nightly-2027-02-10.db", "gutter-nightly-2027-02-11.db", "gutter-nightly-mine.db"}
	if !slices.Equal(got, want) {
		t.Fatalf("there are %v", got)
	}
	// It is a whole library: LCS starts from it.
	c, err := NewStore(filepath.Join(folder, "gutter-nightly-2027-02-11.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if p, err := c.GetProgress("saga"); err != nil || p.CurrentPage != 7 {
		t.Fatalf("the place in the copy is %+v, %v", p, err)
	}
	if st := s.CopiesElsewhere(); st.Problem != "" || st.Last.IsZero() || st.Dir != disk {
		t.Errorf("%+v", st)
	}
}

func TestAMissingDiskOnlyWarns(t *testing.T) {
	s, dbPath := usedLibrary(t)
	disks := t.TempDir()
	disk := filepath.Join(disks, "Backup")
	os.Mkdir(disk, 0o755)
	s.KeepCopiesIn(disk)
	now := time.Now()
	night := func(day int) {
		t.Helper()
		if path, err := s.copyTonight(dbPath, time.Date(2027, 2, day, 3, 10, 0, 0, time.Local)); err != nil || path == "" {
			t.Fatalf("the copy on this disk: %q, %v", path, err)
		}
		s.copyElsewhere(dbPath)
	}
	night(1)
	if said := elsewhereNotice1(t, s, now); said != "" {
		t.Fatalf("said %q", said)
	}

	// The disk is taken out.
	os.Rename(disk, disk+" away")
	night(2)
	if said := elsewhereNotice1(t, s, now); !strings.Contains(said, "isn't there") || !strings.Contains(said, "The last one that got there") {
		t.Errorf("said %q", said)
	}
	if _, err := os.Stat(disk); err == nil {
		t.Error("LCS made a folder in place of the disk")
	}
	all, err := s.Notices()
	if err != nil || len(all) != 1 || all[0].Kind != NoticeElsewhere {
		t.Errorf("notices: %+v, %v", all, err)
	}
	if err := s.ForgetNotice(all[0].ID); err != nil || elsewhereNotice1(t, s, time.Now()) != "" {
		t.Errorf("OK doesn't hide it: %v", err)
	}
	if elsewhereNotice1(t, s, time.Now().Add(8*24*time.Hour)) == "" {
		t.Error("it doesn't come back after a week")
	}

	// With Docker an empty folder is left where it was.
	os.Mkdir(disk, 0o755)
	s.copyElsewhere(dbPath)
	if left := filesIn(t, disk); len(left) != 0 {
		t.Errorf("the empty folder got %v", left)
	}
	if st := s.CopiesElsewhere(); !strings.Contains(st.Problem, "right disk") {
		t.Errorf("said %q", st.Problem)
	}

	// LCS starts again, and the disk is back.
	s.elsewhere = elsewhere{}
	s.KeepCopiesIn(disk)
	s.copyElsewhere(dbPath)
	if left := filesIn(t, disk); len(left) != 0 {
		t.Errorf("after a restart the empty folder got %v", left)
	}
	os.Remove(disk)
	os.Rename(disk+" away", disk)
	s.copyElsewhere(dbPath)
	if got := filesIn(t, filepath.Join(disk, s.elsewhereFolder())); len(got) != 2 {
		t.Errorf("there are %v", got)
	}
	if st := s.CopiesElsewhere(); st.Problem != "" {
		t.Errorf("still says %q", st.Problem)
	}
}

func TestACutCopyIsntKept(t *testing.T) {
	s, dbPath := usedLibrary(t)
	disk := t.TempDir()
	dir := filepath.Join(filepath.Dir(dbPath), updateBackupDir)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "gutter-nightly-2027-02-01.db"), []byte("half a library"), 0o644)
	s.KeepCopiesIn(disk)
	s.copyElsewhere(dbPath)
	if got := filesIn(t, filepath.Join(disk, s.elsewhereFolder())); len(got) != 0 {
		t.Errorf("there are %v", got)
	}
	if s.CopiesElsewhere().Problem == "" {
		t.Error("nothing is said")
	}
}

func TestAChosenDiskGetsACopyAtOnce(t *testing.T) {
	s, dbPath := usedLibrary(t)
	go s.KeepNightlyCopies(dbPath) // it waits an hour between looks
	time.Sleep(100 * time.Millisecond)
	disk := t.TempDir()
	select {
	case <-s.ChangeCopiesDir(disk):
	case <-time.After(20 * time.Second):
		t.Fatal("it takes too long")
	}
	if st := s.CopiesElsewhere(); st.Problem != "" || st.Last.IsZero() {
		t.Fatalf("%+v", st)
	}
	if got := filesIn(t, filepath.Join(disk, s.elsewhereFolder())); len(got) != 1 {
		t.Errorf("there are %v", got)
	}
	<-s.ChangeCopiesDir("")
	if st := s.CopiesElsewhere(); st.Dir != "" || !st.Last.IsZero() {
		t.Errorf("off: %+v", st)
	}
}
