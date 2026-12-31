package writeback

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// FileMutationGate lets the worker cooperate with scan/match/organize so no two
// subsystems mutate library files at once. A nil gate means always-allowed.
type FileMutationGate interface {
	BeginWriteback() bool // true = acquired; false = scan/match/organize active
	EndWriteback()
}

// Worker is a single-goroutine async loop that writes ComicInfo.xml into
// archive files for queued writeback jobs.
type Worker struct {
	st           *store.Store
	libraryRoots []string // all configured comic directories (temp sweep)
	coverDir     string
	pause        time.Duration
	gate         FileMutationGate
	stop         chan struct{}
	stopOnce     sync.Once
	waits        bool // the last look found the library busy

	// OnResult, when set, is called after each job is marked done or errored.
	OnResult func(comicID string, err error)
}

// New constructs a Worker. libraryRoots must contain all configured comic directories
// (cfg.ComicDirs); it sweeps their temp files. Comic paths come from the store.
// Start() must be called to begin processing. gate coordinates with scan/match/organize
// so writeback doesn't rewrite a file another subsystem is mutating; nil means always-allowed.
func New(st *store.Store, libraryRoots []string, coverDir string, pause time.Duration, gate FileMutationGate) *Worker {
	return &Worker{
		st:           st,
		libraryRoots: libraryRoots,
		coverDir:     coverDir,
		pause:        pause,
		gate:         gate,
		stop:         make(chan struct{}),
	}
}

// Start launches the worker goroutine. Call Stop() to shut it down.
func (w *Worker) Start() {
	go func() {
		w.sweepTemps()
		for {
			select {
			case <-w.stop:
				return
			default:
			}
			worked := w.ProcessOne()
			d := w.pause
			switch {
			case w.waits: // a scan has the library: its end isn't told here
				d = max(d, 5*time.Second)
			case !worked:
				d = 5 * time.Minute
			}
			select {
			case <-w.stop:
				return
			case <-time.After(d):
			}
		}
	}()
}

// Stop signals the worker goroutine to exit. Safe to call multiple times.
func (w *Worker) Stop() {
	w.stopOnce.Do(func() { close(w.stop) })
}

// ProcessOne claims and processes at most one writeback job. Returns true if a
// job was attempted (whether it succeeded or failed), false if the queue is empty.
func (w *Worker) ProcessOne() bool {
	// end releases the gate. It runs before OnResult (below) so a listener
	// reacting to the result sees the gate free; the defer is a backstop.
	var once sync.Once
	end := func() {
		if w.gate != nil {
			once.Do(w.gate.EndWriteback)
		}
	}
	w.waits = false
	if w.gate != nil {
		if !w.gate.BeginWriteback() {
			w.waits = true
			return false // another mutator is active; treat as "no work", back off
		}
		defer end()
	}
	comicID, ok, err := w.st.NextWritebackJob()
	if err != nil || !ok {
		return false
	}
	// process returns the effective comic ID (may differ if CBR was converted to CBZ).
	// If conversion succeeded but a later step failed, the writeback row already lives
	// under the new ID — we must use effectiveID in both branches so the row is found.
	// Guard: if effectiveID is empty (early failure before any work), fall back to comicID.
	effectiveID, err := w.process(comicID)
	if effectiveID == "" {
		effectiveID = comicID
	}
	if err != nil {
		log.Printf("writeback %s: %v", effectiveID, err)
		w.st.MarkWritebackError(effectiveID, err.Error())
	} else {
		w.st.MarkWritebackDone(effectiveID)
	}
	end()
	if w.OnResult != nil {
		w.OnResult(effectiveID, err)
	}
	return true
}

// process handles one comic. Returns the effective comic ID (which may differ
// from comicID when a CBR is converted to CBZ) and any error.
func (w *Worker) process(comicID string) (string, error) {
	src, err := w.st.WritebackSource(comicID)
	if err != nil {
		return comicID, err
	}

	// The issue's own folder, from its series' folder_path. Probing every
	// root by folder name could hit a same-named folder in another root.
	path := filepath.Join(src.Dir, src.Filename)

	// PDFs and ePUBs have no ComicInfo.xml — DB-only metadata is the whole story
	// for them. An ePUB must not fall through: converting it deletes the book.
	if !archive.CanHoldDetails(path) {
		return comicID, nil
	}

	isCBZ := archive.IsCBZ(path)
	if !isCBZ && src.InTwinFolder && !strings.EqualFold(filepath.Ext(path), ".cbz") {
		// Converting renames the file; the downloader that owns a twin
		// folder would re-download it. DB-only, like a PDF.
		log.Printf("writeback %s: not converting %s in a twin folder", comicID, path)
		return comicID, nil
	}

	// What the file says now. When it can't be read in full, nothing is
	// written, or it would be lost, and a CBR isn't converted for nothing.
	old, metron, err := archive.ReadBothDetails(path)
	if err != nil {
		return comicID, fmt.Errorf("not written, the details in the comic can't be read: %w", err)
	}
	if old == nil && metron != nil {
		// The new ComicInfo.xml is what everyone reads from now on, so it starts
		// with what the other file says. That one stays in the comic.
		if old, err = metadata.MetronAsComicInfo(metron); err != nil {
			log.Printf("writeback %s: its MetronInfo.xml can't be read: %v", comicID, err)
			old = nil // nobody can, so nothing is lost
		}
	}
	was, err := metadata.ParseComicInfo(old)
	if err == nil {
		_, err = metadata.UpdateComicInfo(old, &metadata.ComicInfo{})
	}
	if err != nil {
		return comicID, fmt.Errorf("not written, or the details in the comic would be lost: its ComicInfo.xml can't be read: %w", err)
	}

	// Non-CBZ files (CBR, CB7, CBT) must be converted first. IDs are path-derived
	// so the extension change requires a full ID migration. One that was called
	// .cbz all along keeps its name, and so its ID.
	if !isCBZ {
		newPath, err := archive.ConvertToCbz(path)
		if err != nil {
			return comicID, err
		}
		if newPath != path {
			newFilename := filepath.Base(newPath)
			newID := store.PathToID(filepath.ToSlash(filepath.Join(src.FolderName, newFilename)))
			if err := w.st.MigrateComicIDFull(comicID, newID, newFilename); err != nil {
				return comicID, err
			}
			// Update locals to continue processing under the new identity.
			comicID = newID
			path = newPath
			src.Filename = newFilename
		}
	}

	// Only what LCS knows goes in: UpdateComicInfo leaves every field that is
	// empty here, and all others in the file, as they are.
	ci := &metadata.ComicInfo{
		Series: src.SeriesName,
		Number: src.Number,
		Title:  src.Title,
		// Enrichment keeps ComicVine HTML verbatim; files get plain text, as the API serves.
		Summary:   comicvine.StripToLine(src.Summary),
		Format:    canonicalFormat(src.Format),
		Publisher: src.Publisher,
		Genre:     strings.Join(src.Genres, ", "),
		// CV cover dates are often YYYY-only or missing: 0 is unknown.
		Year:  src.CoverYear,
		Month: src.CoverMonth,
		Day:   src.CoverDay,
	}
	// The year the series started isn't the year of a later issue.
	if ci.Year == 0 && was.Year == 0 {
		ci.Year = src.Year
	}
	// Typed credits win when confirmed enrichment supplied them; otherwise fall
	// back to the flat per-issue/series writer+penciller columns.
	if len(src.Creators) > 0 {
		applyCredits(ci, src.Creators)
	} else {
		ci.Writer = src.IssueWriter
		ci.Penciller = src.IssuePenciller
		// The series' are those of its first comic.
		if was.Writer == "" {
			ci.Writer = firstNonEmpty(src.IssueWriter, src.SeriesWriter)
		}
		if was.Penciller == "" {
			ci.Penciller = firstNonEmpty(src.IssuePenciller, src.SeriesPenciller)
		}
	}
	r, err := archive.Open(path)
	if err != nil {
		return comicID, err
	}
	ci.PageCount = r.PageCount()
	r.Close()

	xmlData, err := metadata.UpdateComicInfo(old, ci)
	if err != nil {
		return comicID, err
	}
	if err := archive.RewriteComicInfoXML(path, xmlData); err != nil {
		return comicID, err
	}

	// The scan knows a comic in a renamed folder by its size.
	if fi, err := os.Stat(path); err == nil {
		if err := w.st.SetIssueStamps(map[string]store.FileStamp{comicID: {Size: fi.Size(), MTime: fi.ModTime().UnixMilli()}}); err != nil {
			log.Printf("writeback %s: noting the file size: %v", comicID, err)
		}
	}

	// Invalidate cached page-derived thumbnail so the next request re-generates it.
	w.invalidateThumbnail(comicID)
	return comicID, nil
}

// invalidateThumbnail removes the cached cover thumbnail for a comic, if it exists.
func (w *Worker) invalidateThumbnail(comicID string) {
	if w.coverDir == "" {
		return
	}
	os.Remove(filepath.Join(w.coverDir, store.CoverFile("comic", comicID)))
}

// firstNonEmpty returns a if non-empty, otherwise b.
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// canonicalFormat maps internal format keys to ComicInfo-conventional strings.
// Unknown/already-canonical values are passed through unchanged so they are
// preserved rather than silently erased.
func canonicalFormat(f string) string {
	switch f {
	case "tpb":
		return "TPB"
	case "hc":
		return "HC"
	case "omnibus":
		return "Omnibus"
	case "annual":
		return "Annual"
	case "one-shot":
		return "One-Shot"
	case "single":
		return "Single Issue"
	default:
		return f
	}
}

// sweepTemps deletes temp archives orphaned by an interrupted rewrite or
// conversion (a restart mid-write). Only files older than an hour, so a
// concurrent writer's in-flight temp is never touched.
func (w *Worker) sweepTemps() {
	cutoff := time.Now().Add(-time.Hour)
	dirs := map[string]bool{}
	for _, root := range w.libraryRoots {
		if store.RootOffline(root) {
			continue
		}
		dirs[root] = true
		found, _ := filepath.Glob(filepath.Join(globQuote(root), "*"))
		for _, d := range found {
			dirs[d] = true
		}
	}
	if w.st != nil {
		comics, err := w.st.ComicFolders() // a series can be in a publisher's folder
		if err != nil {
			log.Printf("writeback: sweep: %v", err)
		}
		for _, d := range comics {
			dirs[d] = true
		}
	}
	for dir := range dirs {
		for _, pat := range []string{".rewrite-*.cbz", ".convert-*.cbz"} {
			matches, _ := filepath.Glob(filepath.Join(globQuote(dir), pat))
			for _, m := range matches {
				fi, err := os.Stat(m)
				if err != nil || fi.ModTime().After(cutoff) {
					continue
				}
				if err := os.Remove(m); err != nil {
					log.Printf("writeback: sweep %s: %v", m, err)
					continue
				}
				log.Printf("writeback: removed orphaned temp %s", m)
			}
		}
	}
}

// globQuote makes a folder's name stand for itself in a pattern: "Saga [2012]".
func globQuote(dir string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(dir)
}
