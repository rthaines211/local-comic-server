package wholeserver

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A backup made while the server scans opens, is whole and holds all there was
// before the scan; restored, the next scan finds the rest.
func TestBackupDuringAScan(t *testing.T) {
	program, err := build()
	if err != nil {
		t.Fatal(err)
	}
	comics, data := t.TempDir(), t.TempDir()
	add := func(series string, n int) {
		dir := filepath.Join(comics, series)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range n {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s %03d.cbz", series, i+1)), zipped(t, three()...), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	const series, issues = 10, 20
	for i := range series {
		add(fmt.Sprintf("Before %c", 'A'+i), issues)
	}
	slow := map[string]any{"scan_file_delay_ms": 10}
	s := run(t, program, data, slow, comics)
	s.scan(t, time.Minute)
	for _, is := range s.library(t) {
		s.must(t, "PUT", "/reading/"+is.ID, map[string]any{"current_page": 1, "total_pages": 3})
	}

	for i := range series {
		add(fmt.Sprintf("New %c", 'A'+i), issues)
	}
	res, err := http.Post(s.url+"/library/refresh", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	count := func(db string, table string) (n int) {
		t.Helper()
		r := openRead(t, db)
		defer r.Close()
		if err := r.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	scanning := func() bool {
		var st scanStatus
		s.get(t, "/library/refresh/status", &st)
		return st.IsScanning
	}
	library := filepath.Join(data, "gutter.db")
	for end := time.Now().Add(20 * time.Second); count(library, "series") < series+2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the scan found nothing new")
		}
	}

	backup := filepath.Join(t.TempDir(), "library.db")
	made := 0
	for scanning() { // over and over, so that some are made in the middle of a write
		out, err := exec.Command(program, "-config", filepath.Join(data, "config.yaml"), "-backup", backup).CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if made == 0 && !scanning() {
			t.Fatal("the scan was over before the first backup")
		}
		made++
		r := openRead(t, backup)
		var fine string
		if err := r.QueryRow("PRAGMA integrity_check").Scan(&fine); err != nil || fine != "ok" {
			t.Fatalf("backup %d is damaged: %s %v", made, fine, err)
		}
		r.Close()
		if n := count(backup, "reading_progress"); n != series*issues {
			t.Errorf("backup %d has %d reading places, want %d", made, n, series*issues)
		}
		if n := count(backup, "series"); n < series+2 {
			t.Errorf("backup %d has %d series, want those from before and the new ones so far", made, n)
		}
		if n := count(backup, "issues WHERE series_id LIKE 'before%'"); n != series*issues {
			t.Errorf("backup %d has %d of the issues from before, want %d", made, n, series*issues)
		}
	}
	t.Logf("%d backups during the scan", made)

	// Into another data folder, as on a new computer.
	other := t.TempDir()
	config := filepath.Join(other, "config.yaml")
	if err := os.WriteFile(config, []byte("db_path: "+filepath.Join(other, "gutter.db")+"\nauth: \"off\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(program, "-config", config, "-restore", backup).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Restored from") {
		t.Fatalf("%v\n%s", err, out)
	}
	s.stop(t)
	s = run(t, program, other, nil, comics)
	s.scan(t, time.Minute)
	if n := len(s.library(t)); n != 2*series*issues {
		t.Errorf("%d issues after restoring and a scan, want %d", n, 2*series*issues)
	}
	if n := count(filepath.Join(other, "gutter.db"), "reading_progress"); n != series*issues {
		t.Errorf("%d reading places after restoring, want %d", n, series*issues)
	}
}
