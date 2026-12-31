package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// The report of comics someone owns twice, with the space they take. It only
// tells: LCS never deletes a comic. It is made when someone asks for it, because
// files of one size have to be read to the end to know that they are the same.

// How sure it is that the files of a group are one comic, surest first.
const (
	twiceExact = "exact"      // the same to the byte
	twicePages = "same_pages" // the same pages, with other details in the file
	twiceIssue = "same_issue" // the same issue, in another scan or kind of file
)

var twiceSure = []string{twiceExact, twicePages, twiceIssue}

// TwiceFile is one file of a comic that is there more than once.
type TwiceFile struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Listed   bool   `json:"listed"` // in the library; a copy beside its comic isn't
	ID       string `json:"id,omitempty"`
	SeriesID string `json:"series_id,omitempty"`
	Series   string `json:"series,omitempty"`

	name  string // for the same name in other folders
	match string // the issue it is matched to, "" for none
	pages int    // as counted for a file beside another of its name
}

// TwiceGroup is the files of one comic. Extra is the space all but the largest
// take.
type TwiceGroup struct {
	Kind  string      `json:"kind"`
	Extra int64       `json:"extra"`
	Files []TwiceFile `json:"files"`
}

// TwiceReport is what GET /library/duplicates answers.
type TwiceReport struct {
	State      string       `json:"state"` // "never", "running", "stopped" or "done"
	Compared   int          `json:"compared"`
	Total      int          `json:"total"`   // files that have to be read
	Unread     int          `json:"unread"`  // files that couldn't be
	Skipped    []string     `json:"skipped"` // folders that are away
	Extra      int64        `json:"extra"`
	FinishedAt string       `json:"finished_at,omitempty"`
	Groups     []TwiceGroup `json:"groups"`
}

// twiceCheck is the report that was made last, or is being made. It is made again
// after a restart: a file can have gone in the meantime.
type twiceCheck struct {
	mu     sync.Mutex
	report TwiceReport
	stop   context.CancelFunc // nil when none is being made
	ended  chan struct{}
}

func (s *Server) twiceReport() TwiceReport {
	s.twice.mu.Lock()
	defer s.twice.mu.Unlock()
	out := s.twice.report
	out.State = cmp.Or(out.State, "never")
	out.Groups = append([]TwiceGroup{}, out.Groups...)
	out.Skipped = append([]string{}, out.Skipped...)
	return out
}

func (s *Server) writeTwice(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(s.twiceReport())
}

// HandleTwice serves GET /library/duplicates.
func (s *Server) HandleTwice(w http.ResponseWriter, r *http.Request) {
	s.writeTwice(w, http.StatusOK)
}

// HandleStartTwice serves POST /library/duplicates: it makes a new report. Asking
// again while one is being made changes nothing.
func (s *Server) HandleStartTwice(w http.ResponseWriter, r *http.Request) {
	c := &s.twice
	c.mu.Lock()
	if c.stop == nil {
		ctx, stop := context.WithCancel(context.Background())
		c.stop, c.ended, c.report = stop, make(chan struct{}), TwiceReport{State: "running"}
		go s.lookForTwice(ctx)
	}
	c.mu.Unlock()
	s.writeTwice(w, http.StatusAccepted)
}

// HandleStopTwice serves DELETE /library/duplicates. Like a stopped check of every
// page it answers once no file is read any more.
func (s *Server) HandleStopTwice(w http.ResponseWriter, r *http.Request) {
	c := &s.twice
	c.mu.Lock()
	stop, ended := c.stop, c.ended
	c.mu.Unlock()
	if stop != nil {
		stop()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
		case <-r.Context().Done():
		}
	}
	s.writeTwice(w, http.StatusOK)
}

func (s *Server) lookForTwice(ctx context.Context) {
	c := &s.twice
	groups, err := s.findTwice(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case err != nil:
		if ctx.Err() == nil {
			log.Printf("comics owned twice: %v", err)
		}
		c.report.State = "stopped"
	default:
		c.report.State, c.report.Groups = "done", groups
		c.report.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		for _, g := range groups {
			c.report.Extra += g.Extra
		}
		log.Printf("comics owned twice: %d, taking %d MB more than once", len(groups), c.report.Extra>>20)
	}
	c.stop()
	c.stop = nil
	close(c.ended)
}

// findTwice puts the files of each comic that is there more than once together.
func (s *Server) findTwice(ctx context.Context) ([]TwiceGroup, error) {
	if !s.waitForQuiet(ctx) {
		return nil, ctx.Err()
	}
	files, err := s.everyComicFile(ctx)
	if err != nil {
		return nil, err
	}
	// Each file starts as a group of its own; link joins two. How sure a group
	// is that of its weakest link.
	group, sure := make([]int, len(files)), make([]int, len(files))
	for i := range group {
		group[i] = i
	}
	var top func(i int) int
	top = func(i int) int {
		if group[i] != i {
			group[i] = top(group[i])
		}
		return group[i]
	}
	link := func(a, b, kind int) {
		if a, b = top(a), top(b); a != b {
			group[b] = a
			sure[a] = max(sure[a], sure[b], kind)
		}
	}
	sets := func(key func(TwiceFile) string) [][]int {
		m := map[string][]int{}
		for i, f := range files {
			if k := key(f); k != "" {
				m[k] = append(m[k], i)
			}
		}
		var out [][]int
		for _, set := range m {
			if len(set) > 1 {
				out = append(out, set)
			}
		}
		slices.SortFunc(out, func(a, b []int) int { return a[0] - b[0] })
		return out
	}

	// The same to the byte: only files of one size can be.
	bySize := sets(func(f TwiceFile) string { return fmt.Sprint(f.Size) })
	total := 0
	for _, set := range bySize {
		total += len(set)
	}
	s.twice.note(func(r *TwiceReport) { r.Total = total })
	for _, set := range bySize {
		var kinds [][]int // files with the same start and end
		ends := map[string]int{}
		for _, i := range set {
			if !s.waitForQuiet(ctx) {
				return nil, ctx.Err()
			}
			sum, err := startAndEnd(files[i].Path)
			s.twice.note(func(r *TwiceReport) {
				r.Compared++
				if err != nil {
					r.Unread++
				}
			})
			if err != nil {
				continue
			}
			at, ok := ends[sum]
			if !ok {
				at = len(kinds)
				ends[sum] = at
				kinds = append(kinds, nil)
			}
			kinds[at] = append(kinds[at], i)
		}
		for _, alike := range kinds {
			for n, i := range alike {
				for _, was := range alike[:n] {
					if !s.waitForQuiet(ctx) {
						return nil, ctx.Err()
					}
					if same, err := sameBytes(files[was].Path, files[i].Path); err != nil {
						log.Printf("comics owned twice: %s: %v", files[i].Path, err)
					} else if same {
						link(was, i, 0)
						break
					}
				}
			}
		}
	}

	// The same pages. To look into every file would take as long as a scan, so
	// it goes by the name.
	for _, set := range sets(func(f TwiceFile) string { return f.name }) {
		for n, i := range set {
			for _, was := range set[:n] {
				if top(was) == top(i) {
					continue
				}
				if !s.waitForQuiet(ctx) {
					return nil, ctx.Err()
				}
				a, b := &files[was], &files[i]
				if isZipName(a.Path) && isZipName(b.Path) && samePages(a.Path, b.Path) {
					link(was, i, 1)
				} else if filepath.Dir(a.Path) == filepath.Dir(b.Path) && comicStem(filepath.Base(a.Path)) == comicStem(filepath.Base(b.Path)) &&
					pagesOf(a) > 0 && pagesOf(b) > 0 && max(a.pages, b.pages)-min(a.pages, b.pages) <= 2 { // as a scan has it: comicPicker
					link(was, i, 2)
				}
			}
		}
	}
	for _, set := range sets(func(f TwiceFile) string { return f.match }) {
		for _, i := range set[1:] {
			link(set[0], i, 2)
		}
	}

	byTop := map[int]*TwiceGroup{}
	for i, f := range files {
		g := byTop[top(i)]
		if g == nil {
			g = &TwiceGroup{Kind: twiceSure[sure[top(i)]]}
			byTop[top(i)] = g
		}
		g.Files = append(g.Files, f)
	}
	var out []TwiceGroup
	for _, g := range byTop {
		if len(g.Files) < 2 {
			continue
		}
		largest := int64(0)
		for _, f := range g.Files {
			g.Extra += f.Size
			largest = max(largest, f.Size)
		}
		g.Extra -= largest
		slices.SortFunc(g.Files, func(a, b TwiceFile) int {
			if a.Listed != b.Listed {
				if a.Listed {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Path, b.Path)
		})
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b TwiceGroup) int {
		return cmp.Or(slices.Index(twiceSure, a.Kind)-slices.Index(twiceSure, b.Kind), cmp.Compare(b.Extra, a.Extra), strings.Compare(a.Files[0].Path, b.Files[0].Path))
	})
	return out, nil
}

func (c *twiceCheck) note(change func(*TwiceReport)) {
	c.mu.Lock()
	change(&c.report)
	c.mu.Unlock()
}

// waitForQuiet waits while the library is scanned, someone reads or it is quiet hours, and is false
// when ctx has ended.
func (s *Server) waitForQuiet(ctx context.Context) bool {
	for ctx.Err() == nil {
		scanning := s.Admin != nil && s.Admin.ScanState != nil && s.Admin.ScanState.IsScanning()
		if !scanning && !s.RecentlyActive() && !s.quiet() {
			return true
		}
		select {
		case <-ctx.Done():
		case <-time.After(pageCheckPause):
		}
	}
	return false
}

// everyComicFile lists the comics in the library and the files beside them that
// it leaves out, such as the CBR of a CBZ. A file that has two names, or is
// reached two ways, takes its space once and is there once.
func (s *Server) everyComicFile(ctx context.Context) ([]TwiceFile, error) {
	all, err := s.Store.ListSeries()
	if err != nil {
		return nil, err
	}
	issues, err := s.Store.ListIssueFiles()
	if err != nil {
		return nil, err
	}
	matches, err := s.Store.SureIssueMatches()
	if err != nil {
		return nil, err
	}
	listed := map[string]TwiceFile{}
	dirs := map[string]bool{}
	for _, sr := range all {
		name := s.shownName(sr.ID)
		for _, iss := range issues[sr.ID] {
			dir := store.IssueDir(sr.FolderPath, iss.ID, iss.Filename, iss.Root)
			path := filepath.Join(dir, iss.Filename)
			listed[comicKey(path)] = TwiceFile{Path: path, Listed: true, ID: iss.ID, SeriesID: sr.ID, Series: name, match: matches[iss.ID]}
			dirs[dir] = true
		}
	}
	left, err := s.Store.ListLeftOut()
	if err != nil {
		return nil, err
	}
	for _, l := range left {
		if isComicName(l.Path) {
			dirs[filepath.Dir(l.Path)] = true
		} else {
			dirs[l.Path] = true
		}
	}
	looks, err := s.Store.FileLooks()
	if err != nil {
		return nil, err
	}
	sorted := make([]string, 0, len(dirs))
	for dir := range dirs {
		sorted = append(sorted, dir)
	}
	slices.Sort(sorted)
	var out []TwiceFile
	infos := map[int64][]os.FileInfo{} // by size
	for _, dir := range sorted {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var entries []os.DirEntry
		err := errRootOffline
		if !s.away(dir) {
			entries, err = os.ReadDir(dir)
		}
		if err != nil {
			s.twice.note(func(r *TwiceReport) { r.Skipped = append(r.Skipped, dir) })
			continue
		}
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !isComicName(e.Name()) {
				continue
			}
			f, ok := listed[comicKey(path)]
			if !ok && looks[path].LeftOut {
				continue // no comic: comicPicker looked
			}
			fi, err := os.Stat(path)
			if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 ||
				slices.ContainsFunc(infos[fi.Size()], func(o os.FileInfo) bool { return os.SameFile(o, fi) }) {
				continue
			}
			infos[fi.Size()] = append(infos[fi.Size()], fi)
			f.Path, f.Size, f.name = path, fi.Size(), plainName(e.Name())
			out = append(out, f)
		}
	}
	return out, nil
}

var inBracketsRe = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)

// plainName is a file name without its ending, what is in brackets and what
// marks a copy: "Saga 001 (2012) (Digital) copy.cbz" is "saga 001".
func plainName(name string) string {
	for from := copyOf(name); from != ""; from = copyOf(from) {
		name = from
	}
	stem := inBracketsRe.ReplaceAllString(strings.TrimSuffix(name, filepath.Ext(name)), " ")
	return store.FoldName(strings.Join(strings.Fields(stem), " "))
}

func isZipName(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".cbz" || ext == ".zip"
}

func pagesOf(f *TwiceFile) int {
	if f.pages == 0 {
		f.pages = -1
		if c, err := archive.ListContents(f.Path); err == nil && c.Pages > 0 {
			f.pages = c.Pages
		}
	}
	return f.pages
}

// startAndEnd tells most files of one size apart without reading all of them.
func startAndEnd(path string) (string, error) {
	const part = 64 << 10
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, 0, part)); err != nil {
		return "", err
	}
	if _, err := io.Copy(h, io.NewSectionReader(f, max(0, fi.Size()-part), part)); err != nil {
		return "", err
	}
	return string(h.Sum(nil)), nil
}
