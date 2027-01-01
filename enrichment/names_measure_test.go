package enrichment_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/store"
)

func table(t *testing.T, file string) (rows [][]string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if !strings.HasPrefix(line, "#") {
			rows = append(rows, strings.Split(line, "\t"))
		}
	}
	return rows
}

var numberRe = regexp.MustCompile(`\{i(?::0(\d))?\}`)

// Task 354. How well LCS matches with only a ComicVine key, on 200 names people
// give their folders and files:
//
//	go test ./enrichment -run TestTwoHundredNames -v
//
// It prints how many match the right series by themselves, how many wait in the
// Inbox and how many match a wrong one. Only the last is bad: a person hears of the
// others. The site is a stand-in, and the real one may answer a search otherwise.
func TestTwoHundredNames(t *testing.T) {
	// Change these when the score changes, and only the first one down for a reason.
	const wantRight, wantWrong = 173, 0

	names := table(t, "names.tsv")
	if len(names) != 200 {
		t.Fatalf("%d names", len(names))
	}
	type result struct{ line, got string }
	results := make([][]result, 3) // apart, because ComicVine answers 180 searches an hour
	for part := range results {
		t.Run(strconv.Itoa(part), func(t *testing.T) {
			site := &testvine.Site{}
			called := map[int]string{}
			for _, v := range table(t, "volumes.tsv") {
				year, _ := strconv.Atoi(v[1])
				issues, _ := strconv.Atoi(v[2])
				id := site.Add(v[0], year, issues, v[3])
				called[id] = fmt.Sprintf("%s (%d) %s", v[0], year, v[3])
				if len(v) > 5 {
					site.Vols[id-1].Aliases = strings.Split(v[5], "|")
				}
				if len(v) > 4 && v[4] != "" {
					site.Vols[id-1].Description = "Trade paperbacks collecting " + v[0] + "."
					called[id] += " books"
				}
			}
			root := t.TempDir()
			lines := map[string][]string{}
			for i := part; i < len(names); i += len(results) {
				n := names[i]
				dir := filepath.Join(root, filepath.FromSlash(n[0]))
				lines[dir] = n
				from, to, _ := strings.Cut(n[2], "-")
				first, _ := strconv.Atoi(from)
				last, _ := strconv.Atoi(to)
				for k := first; k <= last; k++ {
					comic(t, "", dir, numberRe.ReplaceAllStringFunc(n[1], func(m string) string {
						width, _ := strconv.Atoi(numberRe.FindStringSubmatch(m)[1])
						return fmt.Sprintf("%0*d", width, k)
					}))
				}
			}
			st, err := store.NewStore(filepath.Join(t.TempDir(), "t.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if err := server.ScanLibrary([]string{root}, st, t.TempDir(), nil); err != nil {
				t.Fatal(err)
			}
			w := enrichment.NewWorker(st, site.Client(t))
			w.Pages = func(s *store.Series, _ store.Issue) int {
				if strings.Contains(s.FolderPath, "TPB") {
					return 130
				}
				return 24
			}
			w.Start()
			defer w.Stop()
			// A minute without one more looked up: a slow computer is no fault.
			left := -1
			for deadline := time.Now(); ; time.Sleep(20 * time.Millisecond) {
				if n, err := st.CountSeriesNotLookedUp(); err != nil {
					t.Fatal(err)
				} else if n == 0 {
					break
				} else if n != left {
					left, deadline = n, time.Now().Add(time.Minute)
				} else if time.Now().After(deadline) {
					t.Fatalf("%d series still to look up", n)
				}
			}
			all, err := st.ListSeries()
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range all {
				n, ok := lines[s.FolderPath]
				if !ok {
					t.Errorf("a series of its own: %s", s.FolderPath)
					continue
				}
				delete(lines, s.FolderPath)
				r := result{line: n[0] + " | " + n[1] + " | " + n[3]}
				if e, err := st.GetSeriesEnrichment(s.ID); err == nil && e.VolumeID != 0 {
					r.got = called[e.VolumeID]
					if strings.TrimSuffix(r.got, " books") == n[3] {
						r.got = "right"
					}
				}
				results[part] = append(results[part], r)
			}
			for dir := range lines {
				t.Errorf("no series: %s", dir)
			}
		})
	}
	var asks, wrong []string
	right := 0
	for _, r := range slices.Concat(results...) {
		switch r.got {
		case "right":
			right++
		case "":
			asks = append(asks, r.line)
		default:
			wrong = append(wrong, r.line+" | matched "+r.got)
		}
	}
	slices.Sort(asks)
	t.Logf("asks:\n%s", strings.Join(asks, "\n"))
	t.Logf("wrong:\n%s", strings.Join(wrong, "\n"))
	t.Logf("of %d names: %d matched, %d asked about, %d wrong", len(names), right, len(asks), len(wrong))
	if right < wantRight || len(wrong) > wantWrong {
		t.Errorf("worse than before: %d matched (was %d), %d wrong (was %d)", right, wantRight, len(wrong), wantWrong)
	}
}
