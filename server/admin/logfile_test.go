package admin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A month of a family that reads a lot: 1,500 pages a day, each with its place
// saved and a small picture, and covers. In a process of its own, whose standard
// error is the file, as the LCS app does it.
func TestAMonthOfReadingKeepsTheLogSmall(t *testing.T) {
	if path := os.Getenv("LOG_FOR_A_MONTH"); path != "" {
		Stderr.KeepSmall(path)
		h := NewRequestLog(200).Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		id := "U2FnYSAoMjAxMikvU2FnYSAwMDEgKDIwMTIpLmNieg"
		for day := range 30 {
			for n := range 1500 {
				for _, r := range []struct{ method, path string }{
					{"GET", fmt.Sprintf("/comics/%s/pages/%d", id, n)},
					{"GET", fmt.Sprintf("/comics/%s/pages/%d/thumbnail", id, n)},
					{"PUT", "/reading/" + id},
					{"GET", "/comics/" + id + "/cover"},
				} {
					h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(r.method, r.path, nil))
				}
			}
			reqLogger.Printf("the end of day %d", day+1)
		}
		return
	}
	for _, how := range []struct {
		name  string
		flags int
		small bool
	}{
		{"as the app opens it", os.O_APPEND, true},
		{"not at its end", 0, false}, // would leave a hole, so it is left alone
	} {
		t.Run(how.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "helper.log")
			f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|how.flags, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			cmd := exec.Command(os.Args[0], "-test.run=^TestAMonthOfReadingKeepsTheLogSmall$")
			cmd.Env = append(os.Environ(), "LOG_FOR_A_MONTH="+path)
			cmd.Stderr = f
			if out, err := cmd.Output(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			var total int
			var files []string
			for _, p := range []string{path + ".1", path} {
				if b, err := os.ReadFile(p); err == nil {
					total += len(b)
					files = append(files, string(b))
				}
			}
			if !how.small {
				if total < 15<<20 || strings.Contains(files[0], "\x00") {
					t.Errorf("%d bytes", total)
				}
				return
			}
			if total > 10_000_000 {
				t.Errorf("the logs take %d bytes", total)
			}
			if len(files) != 2 || !strings.Contains(files[1], "the end of day 30") || strings.Contains(files[1], "\x00") {
				t.Errorf("%d files, or the newest lines are gone", len(files))
			}
			// Where one ends the other goes on.
			if last := strings.TrimSpace(files[0]); !strings.HasSuffix(last, "s") || !strings.HasPrefix(files[1], "20") {
				t.Errorf("a line was cut: %q, %q", last[len(last)-60:], files[1][:60])
			}
			if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 2 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}
