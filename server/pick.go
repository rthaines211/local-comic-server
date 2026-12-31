package server

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// listAllPDFs keeps documents in the library too: see SetListAllPDFs.
var listAllPDFs bool

// SetListAllPDFs has scans list every PDF, also the ones that look like a bill
// or a manual.
func SetListAllPDFs(all bool) { listAllPDFs = all }

// comicPicker tells which of the files in a folder a scan lists. A name doesn't
// always say: a ZIP can hold a comic or tax papers, and so can a PDF. Such files
// are looked into, once until they change.
type comicPicker struct {
	pace   pace
	st     *store.Store
	ss     *admin.ScanState
	looks  map[string]store.FileLook // by path
	asked  map[string]bool           // the ones this scan needed
	fresh  map[string]bool           // left out by a look in this scan, so not said yet
	failed int                       // files in a row that the drive didn't give us

	inCloud []string // comics or not: their files are only in a cloud, and not listed
}

func newComicPicker(st *store.Store, ss *admin.ScanState) (*comicPicker, error) {
	looks, err := st.FileLooks()
	return &comicPicker{st: st, ss: ss, looks: looks, asked: map[string]bool{}, fresh: map[string]bool{}}, err
}

// comics lists the comics in dir, a folder in root that holds entries, and what
// else is of use there.
func (p *comicPicker) comics(root, dir string, entries []fs.DirEntry) ([]string, keptFiles) {
	files, kept := filesOfUse(dir, entries)
	at := func(name string) string { return filepath.Join(dir, name) }
	id := func(name string) string { return comicFile{root: root, dir: dir, name: name}.id() }
	packed := func(name string) bool { return packedExts[strings.ToLower(filepath.Ext(name))] }

	// First the files that may be no comics.
	files = slices.DeleteFunc(files, func(f string) bool {
		if !mustLookInto(f) || !incloud.Only(at(f)) || p.looks[at(f)].Stamp == statStamp(at(f)) || p.st.ComicExists(id(f)) {
			return false
		}
		p.inCloud = append(p.inCloud, at(f))
		return true
	})
	files = slices.DeleteFunc(files, func(f string) bool { return archive.IsRARPart(f) && !p.st.ComicExists(id(f)) })
	p.look(dir, slices.DeleteFunc(slices.Clone(files), func(f string) bool { return !packed(f) }))
	files = slices.DeleteFunc(files, func(f string) bool {
		if !packed(f) {
			return false
		}
		look, known := p.looks[at(f)]
		// One that can't be read stays if it is listed: it was fine once.
		if known && look.LeftOut {
			p.leaveOut(at(f))
			return true
		}
		return (!known || look.Pages < 0) && !p.st.ComicExists(id(f))
	})

	// Then the archives of one comic, of which the best is listed.
	var twice []string
	byStem := map[string][]string{}
	for _, f := range files {
		if comicRank(f) >= archiveRank {
			byStem[comicStem(f)] = append(byStem[comicStem(f)], f)
		}
	}
	for _, same := range byStem {
		if len(same) > 1 {
			twice = append(twice, same...)
		}
	}
	p.look(dir, twice)
	files = bestKinds(files, func(better, worse string) bool {
		a, b := p.looks[at(better)], p.looks[at(worse)]
		// A page or two can be a scanner's own. More, and it isn't the same.
		return a.Pages > 0 && a.Pages >= b.Pages-2
	})

	if listAllPDFs {
		return files, kept
	}
	var pdfs []string
	for _, f := range files {
		if archive.IsPDF(f) {
			pdfs = append(pdfs, f)
		}
	}
	p.look(dir, pdfs)
	return slices.DeleteFunc(files, func(f string) bool {
		if !archive.IsPDF(f) || !p.looks[at(f)].LeftOut {
			return false
		}
		used, err := p.st.ComicInUse(id(f))
		if err != nil || used {
			return false
		}
		p.leaveOut(at(f))
		return true
	}), kept
}

// look looks into the files that weren't yet, or have changed, a few side by side.
func (p *comicPicker) look(dir string, files []string) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	atOnce := readsAtOnce
	if scanFileDelay > 0 {
		atOnce = 1
	}
	slots := make(chan struct{}, atOnce)
	found := map[string]store.FileLook{}
	for _, f := range files {
		path := filepath.Join(dir, f)
		p.asked[path] = true
		fi, err := os.Stat(path)
		if err != nil {
			delete(p.looks, path)
			continue
		}
		stamp := stampOf(fi)
		if was, ok := p.looks[path]; ok && was.Stamp == stamp {
			continue
		}
		if incloud.OnlyThere(path, fi) {
			delete(p.looks, path) // once it's here
			continue
		}
		if someoneReads() {
			wg.Wait() // one at a time, then
			p.pace.next()
		}
		slots <- struct{}{}
		mu.Lock()
		delete(p.looks, path)
		away := p.failed >= maxConsecutiveScanFailures
		mu.Unlock()
		if away {
			<-slots
			continue
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			look, ok := lookInto(path)
			look.Stamp = stamp
			mu.Lock()
			defer mu.Unlock()
			if !ok {
				p.failed++
				return
			}
			p.failed = 0
			found[path] = look
			if look.LeftOut {
				p.fresh[path] = true
			}
		}()
		if scanFileDelay > 0 {
			time.Sleep(scanFileDelay)
		}
	}
	wg.Wait()
	for path, l := range found {
		p.looks[path] = l
	}
	if err := p.st.SaveFileLooks(found, nil); err != nil {
		log.Printf("scanner: noting what was looked into: %v", err)
	}
}

// leaveOut says that a file isn't listed, once until it changes.
func (p *comicPicker) leaveOut(path string) {
	if !p.fresh[path] {
		return
	}
	delete(p.fresh, path)
	msg := fmt.Sprintf("leaving out %s: it doesn't look like a comic", path)
	log.Printf("scanner: %s", msg)
	if p.ss != nil {
		p.ss.AddLog("INFO", msg)
	}
}

// done forgets the files that a complete scan didn't come across.
func (p *comicPicker) done(complete bool) error {
	if !complete {
		return nil
	}
	var gone []string
	for path := range p.looks {
		if !p.asked[path] {
			gone = append(gone, path)
		}
	}
	return p.st.SaveFileLooks(nil, gone)
}

// lookInto looks into a file. ok is false when the drive didn't give it, or it
// took too long.
func lookInto(path string) (look store.FileLook, ok bool) {
	type result struct {
		look store.FileLook
		ok   bool
	}
	if archive.IsPDF(path) {
		archive.PreparePDF() // slow once; not on this file's clock
	}
	ch := make(chan result, 1)
	go func() {
		defer caught("scanner: looking into "+path, func() { ch <- result{store.FileLook{Pages: -1}, true} })
		if archive.IsPDF(path) {
			document, err := archive.IsDocument(path)
			// A damaged or locked one is listed, and says so.
			ch <- result{store.FileLook{LeftOut: document}, err == nil || !errors.Is(err, archive.ErrSlow) && fileReads(path)}
			return
		}
		c, err := archive.ListContents(path)
		if err != nil {
			ch <- result{store.FileLook{Pages: -1}, fileReads(path)}
			return
		}
		ch <- result{store.FileLook{Pages: c.Pages, LeftOut: packedExts[strings.ToLower(filepath.Ext(path))] && !c.LooksLikeComic()}, true}
	}()
	select {
	case r := <-ch:
		return r.look, r.ok
	case <-time.After(scanTimeoutFor(path)):
		log.Printf("scanner: timeout looking into %s", path)
		return look, false
	}
}

func stampOf(fi os.FileInfo) store.FileStamp {
	return store.FileStamp{Size: fi.Size(), MTime: fi.ModTime().UnixMilli()}
}

func comicStem(name string) string {
	return store.FoldName(strings.TrimSuffix(name, filepath.Ext(name)))
}

const archiveRank = 3

// comicRank orders the kinds of file a comic can come in, the best last.
func comicRank(name string) int {
	return slices.Index([]string{"", ".pdf", ".epub", ".cbt", ".cb7", ".rar", ".cbr", ".zip", ".cbz"}, strings.ToLower(filepath.Ext(name)))
}

// bestKinds leaves out the files of a comic that is there in a better kind too.
// Shops sell one comic in several forms: "X 001.pdf" beside "X 001.cbz" is the
// same issue, and the archive has the original images. An ePUB has them too, so
// it wins over a PDF. Of two archives the better one has to be good: replaces
// says so.
func bestKinds(files []string, replaces func(better, worse string) bool) []string {
	byStem := map[string][]string{}
	for _, f := range files {
		byStem[comicStem(f)] = append(byStem[comicStem(f)], f)
	}
	return slices.DeleteFunc(files, func(f string) bool {
		return slices.ContainsFunc(byStem[comicStem(f)], func(o string) bool {
			return comicRank(o) > comicRank(f) && (comicRank(f) < archiveRank || replaces(o, f))
		})
	})
}

// followKinds finds the comics that are listed as another kind of file from now
// on: a CBZ came beside the CBR, or a tagger made one of it. What the database
// holds for the old file goes to the new one.
func followKinds(st *store.Store, seen fileSizes, entries []seriesEntry, coverDir string, protected func(*store.Series) bool, note func(string)) error {
	now := map[string][]comicFile{} // by folder and name without its ending
	key := func(dir, name string) string { return comicKey(dir) + "\x00" + comicStem(name) }
	for _, e := range entries {
		for _, c := range e.comics {
			f := comicFile{root: e.root, dir: e.comicsDir(), name: c}
			k := key(f.dir, c)
			now[k] = append(now[k], f)
		}
	}
	all, err := st.ListSeries()
	if err != nil {
		return err
	}
	issues, err := st.ListIssueFiles()
	if err != nil {
		return err
	}
	var list []store.ComicTakeover
	for i := range all {
		s := &all[i]
		for _, iss := range issues[s.ID] {
			dir := store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root)
			if _, there := seen[comicKey(filepath.Join(dir, iss.Filename))]; there {
				continue
			}
			files := now[key(dir, iss.Filename)]
			if len(files) == 0 || protected(s) {
				continue
			}
			f := slices.MaxFunc(files, func(a, b comicFile) int { return comicRank(a.name) - comicRank(b.name) })
			if f.id() == iss.ID || strings.EqualFold(f.name, iss.Filename) {
				continue
			}
			list = append(list, store.ComicTakeover{Old: iss.ID, New: f.id(), Filename: f.name})
			note(fmt.Sprintf("%s is listed for %s now, keeping its match and reading progress", f.name, iss.Filename))
		}
	}
	return takeOver(st, list, coverDir)
}

// takeOver is store.TakeOverComics, and has the pictures of those comics made
// again.
func takeOver(st *store.Store, list []store.ComicTakeover, coverDir string) error {
	if len(list) == 0 {
		return nil
	}
	if err := st.TakeOverComics(list); err != nil {
		return err
	}
	if coverDir != "" { // made again when asked for
		for _, t := range list {
			for _, id := range []string{t.Old, t.New} {
				os.Remove(filepath.Join(coverDir, store.CoverFile("comic", id)))
				os.RemoveAll(pageThumbDir(coverDir, id))
			}
		}
	}
	return nil
}
