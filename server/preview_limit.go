package server

import (
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"
)

// pagePreviewsMax is how much disk space the page previews take, in bytes: some
// 20,000 pages. One that is gone is made again when someone looks at it. A var
// for tests.
var pagePreviewsMax int64 = 500 << 20

// previewInUse is how long after its last look a comic's previews stay whatever
// their size: someone may be scrolling through it.
const previewInUse = 5 * time.Minute

// previewGrowth is what was saved since the previews were last counted.
type previewGrowth struct {
	bytes    atomic.Int64
	counted  atomic.Bool // since the start
	trimming atomic.Bool
}

// previewSaved looks after the limit, once in a while: counting means going
// through the whole folder.
func (s *Server) previewSaved(size int) {
	g := &s.previews
	if g.bytes.Add(int64(size)) < pagePreviewsMax/20 && g.counted.Load() {
		return
	}
	if !g.trimming.CompareAndSwap(false, true) {
		return
	}
	g.counted.Store(true)
	g.bytes.Store(0)
	go func() {
		defer g.trimming.Store(false)
		trimPagePreviews(s.CoverDir, pagePreviewsMax)
	}()
}

// notePreviewUsed marks a comic's previews as looked at, on their folder: the
// time of a preview itself says which version of the comic it shows.
func notePreviewUsed(dir string) {
	now := time.Now()
	if fi, err := os.Stat(dir); err == nil && now.Sub(fi.ModTime()) > previewInUse/5 {
		os.Chtimes(dir, now, now)
	}
}

// trimPagePreviews removes previews until they take no more than limit bytes: a
// comic's all together, the ones nobody looked at for longest first.
func trimPagePreviews(coverDir string, limit int64) {
	type comic struct {
		dir  string
		size int64
		used time.Time
	}
	var comics []comic
	var total int64
	root := pageThumbsRoot(coverDir)
	dirs, _ := os.ReadDir(root) // none yet
	for _, d := range dirs {
		fi, err := d.Info()
		if err != nil || !d.IsDir() || len(d.Name()) != len(pageThumbName("")) {
			continue
		}
		c := comic{dir: filepath.Join(root, d.Name()), used: fi.ModTime()}
		files, _ := os.ReadDir(c.dir)
		for _, f := range files {
			if fi, err := f.Info(); err == nil {
				c.size += fi.Size()
			}
		}
		total += c.size
		comics = append(comics, c)
	}
	if total <= limit {
		return
	}
	slices.SortFunc(comics, func(a, b comic) int { return a.used.Compare(b.used) })
	removed := 0
	for _, c := range comics {
		if total <= limit {
			break
		}
		// Asked again: it may have been opened while the others were counted.
		if fi, err := os.Stat(c.dir); err != nil || time.Since(fi.ModTime()) < previewInUse {
			continue
		}
		if err := os.RemoveAll(c.dir); err != nil {
			log.Printf("page previews: %v", err)
			continue
		}
		total -= c.size
		removed++
	}
	log.Printf("page previews: removed those of %d comics, the longest unused; %d MB left", removed, total>>20)
}
