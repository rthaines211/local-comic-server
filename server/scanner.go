package server

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/moves"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
	"golang.org/x/text/unicode/norm"
)

const scanFileTimeout = 30 * time.Second
const maxConsecutiveScanFailures = 5

var fnGroupRe = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)

// scanFileDelay paces archive opens during a scan. Zero (default) disables
// throttling. Set via SetScanFileDelay from main at startup.
var scanFileDelay time.Duration

// SetScanFileDelay configures the inter-open delay used during scans.
func SetScanFileDelay(d time.Duration) { scanFileDelay = d }

func slugify(name string) string { return store.SlugifyName(name) }

// entryID is a series folder's id: the slug of its name for a folder directly
// under its root (unchanged from the flat scan), else the slugs of each
// root-relative path segment joined by "--", which no plain slug contains.
// So same-named folders under different parents (Batman/Annuals,
// Superman/Annuals) are separate series, and twins must share a parent.
// LinkAnnuals shows such an annual in its series without joining the two.
//
// It is the id of a new series. A scan asks scanIDs, which knows the rows that
// have an older one.
func entryID(e seriesEntry) string {
	dir := e.dir
	if e.loose { // the id a folder of its name beside its comics would have
		dir = filepath.Join(e.comicsDir(), e.name)
	}
	rel, err := filepath.Rel(e.root, dir)
	if err != nil {
		return slugify(e.name)
	}
	return store.FolderSeriesID(rel)
}

// scanIDs gives each folder's series id during one scan: entryID, or the id
// its row has from an older version. Read once at the start, so an id doesn't
// change while the scan moves rows around.
type scanIDs store.KeptIDs

func (ids scanIDs) of(e seriesEntry) string {
	if id, ok := ids.ByFolder[e.dir]; ok {
		return id
	}
	id := entryID(e)
	if old, ok := ids.ByID[id]; ok {
		return old
	}
	return id
}

// readScanIDs reads the ids to keep, after giving each row without a usable one
// the id its folder has now.
func readScanIDs(st *store.Store, coverDir string, protected func(*store.Series) bool) (scanIDs, error) {
	old, err := st.OldSeriesIDs()
	if err != nil {
		return scanIDs{}, err
	}
	for _, u := range old.Unnamed {
		s, err := st.GetSeries(u.OldID)
		if err != nil {
			return scanIDs{}, err
		}
		taken, err := st.SeriesExists(u.NewID)
		if err != nil {
			return scanIDs{}, err
		}
		if taken || protected(s) {
			continue
		}
		if err := st.MigrateSeriesFolder(u.OldID, u.NewID, u.Folder, u.Name, nil); err != nil {
			return scanIDs{}, err
		}
		if err := st.TouchSeries(u.NewID); err != nil {
			log.Printf("scanner: touching %s: %v", u.NewID, err)
		}
		if coverDir != "" {
			os.Remove(filepath.Join(coverDir, store.CoverFile("series", u.OldID)))
		}
	}
	return scanIDs(old), nil
}

// issueNumber is a comic's number from its name (parse.IssueNumber), else from
// its own details, which needs the file opened: ask does that. series is the
// folder's name.
func issueNumber(f comicFile, series string, ask func(path string) string) string {
	if f.special {
		return ""
	}
	guess, sure := parse.IssueNumber(f.name, series)
	if sure {
		return guess
	}
	if n := ask(f.path()); n != "" { // rare
		return n
	}
	if guess != "" {
		return guess
	}
	return f.volumeNumber // "" for most
}

// asksFile reports whether issueNumber opens the file.
func asksFile(f comicFile, series string) bool {
	if f.special {
		return false
	}
	_, sure := parse.IssueNumber(f.name, series)
	return !sure
}

// seriesTitle is the series' name for issueNumber: see parse.SeriesTitle.
func seriesTitle(e seriesEntry, files []comicFile) string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.name
	}
	return parse.SeriesTitle(e.name, names)
}

// inReadingOrder returns files in the order they are listed (store.SortIssues),
// with the numbers stored for them and those in new names.
func inReadingOrder(e seriesEntry, files []comicFile, stored []store.Issue) []comicFile {
	numbers := make(map[string]string, len(stored))
	for _, iss := range stored {
		numbers[iss.ID] = iss.Number
	}
	title := seriesTitle(e, files)
	byID := make(map[string]comicFile, len(files))
	issues := make([]store.Issue, len(files))
	for i, f := range files {
		id := f.id()
		byID[id] = f
		issues[i] = store.Issue{ID: id, Filename: f.name}
		if n, ok := numbers[id]; ok {
			issues[i].Number = n
		} else if !f.special {
			issues[i].Number, _ = parse.IssueNumber(f.name, title)
		}
	}
	store.SortIssues(e.dir, issues)
	out := make([]comicFile, len(files))
	for i, iss := range issues {
		out[i] = byID[iss.ID]
	}
	return out
}

func ScanLibrary(comicDirs []string, st *store.Store, coverDir string, ss *admin.ScanState) error {
	return scanLibrary(comicDirs, st, coverDir, ss, nil, "")
}

// scanLibrary scans the library, or only one series of it (see seriesOnly), or
// only the comics folder root (see RescanFolder); "" for all of them.
func scanLibrary(comicDirs []string, st *store.Store, coverDir string, ss *admin.ScanState, only *seriesOnly, root string) (err error) {
	scanStopping.Store(false)
	// The library is as the scan left it: each series is saved in one step.
	defer caught("scanner", func() {
		err = errScanFault
		if ss != nil && (only != nil || root != "") {
			ss.EndSeriesScan()
		} else if ss != nil {
			ss.AddLog("ERROR", err.Error())
			ss.FailScan(scanFailure(err))
		}
	})
	for turn := 1; ; turn++ {
		if err := scanFolders(comicDirs, st, coverDir, ss, only, root, turn < aliasTurns); err != errScanAgain {
			return err
		}
	}
}

// scanFolders is one go at it. With mayRestart it returns errScanAgain, before it
// changes anything, when it finds that aliases lead to other folders than before.
func scanFolders(comicDirs []string, st *store.Store, coverDir string, ss *admin.ScanState, only *seriesOnly, oneRoot string, mayRestart bool) error {
	// An organize apply renames/moves folders on disk; a scan racing it would
	// see a stale directory listing and CASCADE-delete series whose folders
	// just moved out from under it. Refuse until organize finishes.
	if ss != nil && ss.IsOrganizeRunning() {
		ss.AddLog("WARN", "scan skipped: organize apply is in progress")
		log.Printf("scanner: skipped, organize apply in progress")
		return nil
	}
	if ss != nil {
		if only != nil || oneRoot != "" {
			ss.StartSeriesScan()
		} else {
			ss.StartScan()
		}
	}

	// abort ends a scan that can't tell anything about the library.
	abort := func(msg string, err error) error {
		if ss != nil && errors.Is(err, ErrFoldersChanged) {
			ss.DropScan()
		} else if ss != nil && errors.Is(err, ErrScanStopped) {
			ss.StopScan()
		} else if ss != nil && (only != nil || oneRoot != "") {
			ss.EndSeriesScan() // RescanSeries says how it went
		} else if ss != nil {
			ss.AddLog("ERROR", msg)
			ss.FailScan(scanFailure(err))
		}
		return err
	}

	wholeScan := func(why string) error {
		return abort("looking through the whole library: "+why, errWholeScan)
	}

	// Issue ids are root-relative; IssueDir resolves them against these.
	// A folder inside another is walked as part of it.
	err := st.UseLibraryRoots(comicDirs)
	if err == nil {
		moves.Recover(st, coverDir) // or a comic half renamed would be a new one
		err = restoreReturned(st, ss)
	}
	if err == nil {
		err = st.RebaseSeries()
	}
	if err != nil {
		return abort("aborting: cannot read the database", fmt.Errorf("scanner: library folders: %w", err))
	}
	chosen := comicDirs
	comicDirs = store.LibraryRoots()
	if oneRoot != "" && !slices.Contains(comicDirs, oneRoot) {
		return wholeScan(oneRoot + " is inside another comics folder")
	}
	if only != nil {
		if err := only.find(st); err != nil {
			return wholeScan(err.Error())
		}
	}
	before, err := comicIDs(st)
	if err != nil {
		return abort("aborting: cannot read the database", fmt.Errorf("scanner: listing comics: %w", err))
	}

	// Phase 1: enumerate all series directories, at any depth. Every folder
	// below a root that holds comics is a series (a parent and its child
	// folder can both be one).
	var entries []seriesEntry
	// partial: a folder below a root couldn't be read. Its series are
	// missing from entries, so pruning would delete rows for files that
	// still exist.
	partial := false
	var skipped []string // folders that couldn't be read; their series are left alone
	skip := func(dir string, err error) {
		msg := fmt.Sprintf("skipping %s: %v", dir, err)
		log.Printf("scanner: %s", msg)
		if ss != nil {
			ss.AddLog("WARN", msg)
		}
		partial = true
		skipped = append(skipped, dir)
		if ss != nil && !store.RootOffline(dir) { // the user knows about those
			ss.AddSkipped(skippedFolder(dir, err))
		}
	}
	usable := len(comicDirs) // library folders this scan can go by
	var rootErr error        // why the last one that should be readable isn't

	// walkedOn: the device each root was on when its walk began. A root that
	// is elsewhere later in the scan went away meanwhile (even if it came
	// back): what was listed under it proves nothing.
	walkedOn := map[string]uint64{}
	places := append([]string(nil), comicDirs...) // and the drives mounted inside them
	recheckRoots := func() {
		for root, dev := range walkedOn {
			if now, ok := deviceOf(root); !ok || now != dev {
				skip(root, errRootMoved)
				delete(walkedOn, root)
			}
		}
	}

	seen := fileSizes{}
	var clouds cloudFiles
	times := map[string]int64{}    // when each comic was last changed, by comicKey
	kept := map[string]keptFiles{} // folder -> what is kept with its comics
	isRoot := map[string]bool{}
	for _, r := range comicDirs {
		isRoot[filepath.Clean(r)] = true
	}

	news, err := newArrivals(st, times)
	if err != nil {
		return abort("aborting: cannot read the database", err)
	}

	pick, err := newComicPicker(st, ss)
	if err != nil {
		return abort("aborting: cannot read the database", fmt.Errorf("scanner: files looked into: %w", err))
	}
	devices := map[string]uint64{} // folder -> its device
	rootAt := map[string]int{}     // library folder -> its place in the list
	var folders pace
	leavesOut := func(dir string, inDir []fs.DirEntry) bool {
		if !asksToBeLeftOut(inDir) {
			return false
		}
		msg := fmt.Sprintf("leaving out %s: there is a file named .lcsignore in it", dir)
		log.Printf("scanner: %s", msg)
		if ss != nil {
			ss.AddLog("INFO", msg)
		}
		return true
	}
	walk := &libraryWalk{seen: map[string][]string{}, failed: skip} // a failed read is not an empty folder
	walk.enter = func(dir, name string) bool {
		if cutShort() != nil {
			return false // what was found is dropped below
		}
		// A root inside this root is walked as its own.
		if leftOutFolder(name) || isRoot[dir] || !only.near(dir) {
			return false
		}
		folders.next()
		return true
	}
	walk.visit = func(dir string, inDir []fs.DirEntry) (goOn bool) {
		if isRoot[dir] {
			return true // seen to below
		}
		above := devices[filepath.Dir(dir)]
		devices[dir] = above
		dev, ok := deviceOf(dir)
		if !ok {
			skip(dir, errMountGone) // it was there a moment ago
			return false
		}
		if leavesOut(dir, inDir) {
			return false
		}
		if devices[dir] = dev; dev != above {
			walkedOn[dir] = dev
			places = append(places, dir)
			fi, err := os.Lstat(dir)
			if err := st.AddInnerMount(dir, err == nil && isLink(fi.Mode())); err != nil {
				log.Printf("scanner: noting the drive at %s: %v", dir, err)
			}
		}
		if !only.has(dir) {
			return true
		}
		comics, files := pick.comics(rootOf(dir), dir, inDir)
		if files != (keptFiles{}) {
			kept[dir] = files
		}
		clouds.placeholders(dir, inDir)
		if len(comics) == 0 {
			return true
		}
		clouds = append(clouds, seen.add(dir, comics, times)...)
		sort.Slice(comics, func(i, j int) bool { return naturalLess(comics[i], comics[j]) })
		entries = append(entries, seriesEntry{name: folderTitle(dir, comics), dir: dir, comics: comics, root: rootOf(dir)})
		return true
	}
	walk.unfollowed = func(link string, err error) {
		if !only.near(link) {
			return
		}
		if err == nil {
			log.Printf("scanner: not following %s: the library is in the folder it leads to", link)
			return
		}
		// Its drive may be away. A link that never led to a comic is no loss.
		root, _ := store.RootOf(link)
		if total, _, cerr := comicsIn(st, root, link); cerr != nil || total > 0 {
			skip(link, err)
		} else {
			log.Printf("scanner: not following %s: %v", link, err)
		}
	}

	for i, root := range comicDirs {
		rootAt[root] = i
		if !only.near(root) {
			continue
		}
		if oneRoot != "" && root != oneRoot { // left alone, as if its drive were away
			partial = true
			skipped = append(skipped, root)
			walk.away = append(walk.away, root, wasAt(root))
			usable--
			continue
		}
		if store.RootOffline(root) {
			skip(root, errRootOffline) // never opened; its series are left alone
			walk.away = append(walk.away, root, wasAt(root))
			usable--
			continue
		}
		if ss != nil {
			ss.AddLog("INFO", "reading "+root)
		}
		// Where a linked root really is (~/Comics -> /Volumes/Drive/Comics).
		// Paths map back under root.
		resolved, err := filepath.EvalSymlinks(root)
		devBefore, _ := deviceOf(root)
		var inRoot []fs.DirEntry
		if err == nil {
			inRoot, err = readComicDir(root)
		}
		if err != nil {
			// A root we cannot read usually means the drive is unmounted, or
			// that macOS doesn't let us in. Its series are left alone, and the
			// other folders are scanned.
			skip(root, err)
			walk.away = append(walk.away, root, wasAt(root))
			usable--
			rootErr = &rootError{root, err}
			continue
		}
		walk.roots = append(walk.roots, resolved)
		rootsReally.Store(root, resolved)
		dev, ok := checkRootDevice(st, root)
		if !ok || dev != devBefore { // then what was read may be of neither
			skip(root, errRootMoved)
			walk.away = append(walk.away, resolved)
			usable--
			rootErr = &rootError{root, errRootMoved}
			continue
		}
		walkedOn[root] = dev
		devices[root] = dev
		if leavesOut(root, inRoot) {
			continue
		}
		if only == nil {
			comics, _ := pick.comics(root, root, inRoot)
			clouds.placeholders(root, inRoot)
			clouds = append(clouds, seen.add(root, comics, times)...)
			entries = append(entries, looseEntries(st, root, comics)...)
		}
		walk.contents(root, resolved, inRoot, true)
	}
	if only == nil { // a link in its folders ends a scan of one series below
		walk.follow()
	}
	if why := cutShort(); why != nil {
		return abort(why.Error(), why)
	}
	if only == nil && mayRestart && followsAliases {
		recheckRoots() // an alias on a drive that went away isn't gone
		again, err := followAliases(st, chosen, walk.files, func(path string) bool {
			return slices.ContainsFunc(skipped, func(d string) bool { return inside(path, d) })
		})
		if err != nil {
			return abort("aborting: cannot read the database", fmt.Errorf("scanner: aliases: %w", err))
		}
		if again {
			return errScanAgain
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return rootAt[entries[i].root] < rootAt[entries[j].root] })

	if rootErr != nil && usable == 0 {
		return abort("aborting: no comics folder can be read", rootErr)
	}

	if only != nil {
		if len(skipped) > 0 || slices.ContainsFunc(walk.links, only.near) {
			return wholeScan("not every folder of the series can be read")
		}
		if entries, err = only.entries(st, entries, seen); err != nil {
			return wholeScan(err.Error())
		}
	}

	if oneRoot != "" {
		if len(skipped) > len(comicDirs)-1 {
			return wholeScan("not every folder in it can be read")
		}
		if err := folderAlone(st, oneRoot, seen); err != nil {
			return wholeScan(err.Error())
		}
	}

	// A scan of one part says nothing of the rest.
	if clouds = append(clouds, pick.inCloud...); only == nil && oneRoot == "" {
		if ss != nil {
			// A download that is done isn't always told as a change either.
			ss.SetElsewhere(walk.linked || len(clouds) > 0 || len(places) > len(comicDirs) ||
				slices.ContainsFunc(comicDirs, func(dir string) bool { return !slices.Contains(chosen, dir) }))
		}
		found := clouds.folders()
		for _, f := range found {
			log.Printf("scanner: %s: %s", f.Path, f.Text)
			if ss != nil {
				ss.AddLog("WARN", f.Path+": "+f.Text)
			}
		}
		if ss != nil {
			ss.SetInCloud(found)
		}
	}
	entries, copying, err := waitForCopies(st, entries, seen, times)
	if err != nil {
		return abort("aborting: cannot read the database", fmt.Errorf("scanner: files being copied: %w", err))
	}
	if ss != nil {
		ss.SetCopying(copying)
		if copying > 0 {
			ss.AddLog("INFO", stillCopying(copying))
		}
	}

	var gone []string
	if only == nil {
		if gone, err = lostMounts(st, walkedOn, skipped); err != nil {
			return abort("aborting: cannot read the database", fmt.Errorf("scanner: drives inside library folders: %w", err))
		}
	}
	for _, m := range gone {
		skip(m, errMountGone)
	}
	recheckRoots()

	keepOrphans := unseenRoot(comicDirs, skipped, st)
	// protected: a scan that couldn't read everything can't tell whether
	// this series' files are gone, so its rows are neither changed nor pruned.
	protected := func(s *store.Series) bool {
		if only != nil && s.ID != only.series {
			return true
		}
		if !partial {
			return false
		}
		if keepOrphans {
			if _, ok := store.RootOf(s.FolderPath); !ok {
				return true
			}
		}
		return readsSkipped(st, s, skipped)
	}

	note := func(msg string) {
		log.Printf("scanner: %s", msg)
		if ss != nil {
			ss.AddLog("INFO", msg)
		}
	}
	var leftOut []store.LeftOut // comics that are listed from another file
	leave := func(l store.LeftOut) {
		leftOut = append(leftOut, l)
		note(leftOutNote(l))
	}
	ids, err := readScanIDs(st, coverDir, protected)
	if err != nil {
		return abort("aborting: cannot read the database", fmt.Errorf("scanner: reading series ids: %w", err))
	}
	if err := adoptLetterForms(st, entries, coverDir, protected); err != nil {
		return abort("aborting: cannot read the database", fmt.Errorf("scanner: accented names: %w", err))
	}
	for i := range entries {
		entries[i].comics = withoutFormCopies(st, entries[i], seen, leave)
	}
	if err := hideCopies(st, seen, entries, coverDir, protected, leave); err != nil {
		return abort("aborting: cannot fold copies of comics", fmt.Errorf("scanner: copies: %w", err))
	}
	if err := followKinds(st, seen, entries, coverDir, protected, note); err != nil {
		return abort("aborting: cannot follow comics of another kind", fmt.Errorf("scanner: comics of another kind: %w", err))
	}
	entries, split, err := splitMixed(st, ids, entries, isRoot, coverDir, news, protected, note)
	if err != nil {
		return abort("aborting: cannot take a mixed folder apart", fmt.Errorf("scanner: mixed folders: %w", err))
	}
	entries = joinVolumeFolders(st, ids, entries, isRoot, coverDir, protected, note)

	entries, err = joinIssueFolders(st, ids, entries, isRoot, coverDir, protected, note)
	if err != nil {
		return abort("aborting: cannot join folders of one issue", fmt.Errorf("scanner: folders of one issue: %w", err))
	}

	// Two folders in one parent can slugify to one series id: Mylar's folder_format strips
	// colons, so new issues land in "Rook Exodus (2024)" beside the organized
	// "Rook: Exodus (2024)". The series row holds one primary folder — the one
	// the row already points at, else the better twin (betterTwin) — and its
	// issues are the union of every twin's comics, each keeping its own
	// path-derived id. The same folder in another library folder is a twin too:
	// a series that goes on on a second disk (goesOnIn). Twin folders are Mylar's: nothing here moves them.
	// (Processing each twin as its own series replaced the issue rows twice
	// per scan and CASCADE-wiped their matches — the PR #20 loop.)
	keep := map[string]string{}   // slug -> dir
	owned := map[string]bool{}    // slug whose kept dir is the row's own folder
	sizes := map[string]int{}     // dir -> comic count
	inFolder := map[string]bool{} // root + slug that has a real folder
	for _, e := range entries {
		sizes[e.dir] = e.count()
		if !e.loose {
			inFolder[e.root+"\x00"+ids.of(e)] = true
		}
	}
	for _, e := range entries {
		slug := ids.of(e)
		if owned[slug] {
			continue
		}
		// Loose comics of a series that has a folder beside them are shown in
		// it, also when they were a series before the folder was made.
		if e.loose && inFolder[e.root+"\x00"+slug] {
			continue
		}
		if s, err := st.GetSeries(slug); err == nil && (strings.EqualFold(s.FolderPath, e.dir) ||
			strings.EqualFold(s.FolderPath, store.LooseFolder(e.above(), filepath.Base(s.FolderPath)))) {
			keep[slug], owned[slug] = e.dir, true
			continue
		}
		if k, ok := keep[slug]; !ok || betterTwin(filepath.Base(e.dir), e.count(), filepath.Base(k), sizes[k]) {
			keep[slug] = e.dir
		}
	}
	primary := map[string]int{} // slug -> index in deduped
	deduped := entries[:0:0]
	var twins []seriesEntry
	for _, e := range entries {
		if keep[ids.of(e)] == e.dir {
			primary[ids.of(e)] = len(deduped)
			deduped = append(deduped, e)
		} else {
			twins = append(twins, e)
		}
	}
	for _, tw := range twins { // entries are in root, then name order
		p := &deduped[primary[ids.of(tw)]]
		if tw.root != p.root && !goesOnIn(st, ids.of(tw), *p, tw) {
			leave(store.LeftOut{Path: tw.comicsDir(), Why: whyOtherRun, Instead: p.comicsDir()})
		} else {
			p.twins = append(p.twins, tw)
			note(fmt.Sprintf("merging twin folder %s into series %s", tw.comicsDir(), p.dir))
		}
	}
	entries = deduped
	if only != nil && (len(entries) != 1 || ids.of(entries[0]) != only.series || !strings.EqualFold(entries[0].dir, only.folder)) {
		return wholeScan("its folders are more than one series now")
	}
	if oneRoot != "" {
		for _, e := range entries {
			if more, err := spreads(st, ids.of(e), e, protected); err != nil {
				return abort("aborting: cannot read the database", fmt.Errorf("scanner: comics of %s: %w", e.dir, err))
			} else if more {
				return wholeScan(e.dir + " belongs to a series in another folder")
			}
		}
	}
	for i := range entries {
		if e := &entries[i]; len(e.twins) > 0 || len(e.parts) > 0 {
			if e.listed, err = listedComics(st, ids.of(*e)); err != nil {
				return abort("aborting: cannot read the database", fmt.Errorf("scanner: comics of %s: %w", e.dir, err))
			}
		}
	}
	if err := followMoves(st, ids, seen, times, entries, coverDir, protected, note); err != nil {
		// Going on would drop the matches of whatever moved.
		return abort("aborting: cannot follow moved folders", fmt.Errorf("scanner: moved folders: %w", err))
	}
	renamed, made, err := followRenames(st, ids, seen, times, entries, coverDir, protected, note)
	if err != nil {
		return abort("aborting: cannot follow renamed comics", fmt.Errorf("scanner: renamed comics: %w", err))
	}
	known, err := comicIDs(st) // under the ids they have now
	if err != nil {
		return abort("aborting: cannot read the database", fmt.Errorf("scanner: listing comics: %w", err))
	}

	// Folders that shared a series come apart here. Its row goes first and lets
	// go of the others' comics, so they start without the matches and edits they
	// had as part of the wrong series.
	hasRow := map[string]bool{}
	for _, e := range entries {
		if exists, err := st.SeriesExists(ids.of(e)); err == nil && exists {
			hasRow[e.dir] = true
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return hasRow[entries[i].dir] && !hasRow[entries[j].dir] })

	if ss != nil {
		ss.SetTotal(len(entries))
	}

	// Phase 2: process each series, skipping unchanged
	var allIDs []string
	var newCount, damagedCount int
	failures := map[string]int{} // place -> comics in a row that couldn't be read
	lost := map[string]bool{}    // places whose drive went away during this scan
	noteDamaged := func(path, problem string) {
		damagedCount++
		why := "the file looks damaged"
		if problem != "" {
			why = problemText(problem, path)
		}
		msg := "can't open " + path + ": " + why
		log.Printf("scanner: %s", msg)
		if ss != nil {
			ss.AddLog("WARN", msg)
		}
	}
	placeOf := func(dir string) string {
		best := ""
		for _, p := range places {
			if len(p) > len(best) && inside(dir, p) {
				best = p
			}
		}
		return best
	}

	coverFile := func(seriesID string) string { return filepath.Join(coverDir, store.CoverFile("series", seriesID)) }
	isLost := func(e seriesEntry) bool { return lost[e.root] || lost[placeOf(e.comicsDir())] }
	// unread reports whether the first comic of a series without details has to
	// be read (again). When it was read and is the same file, it has none.
	unread := func(first comicFile) (problem string, yes bool) {
		size, mtime := seen.of(first), times[comicKey(first.path())]
		was, problem, err := st.FileRead(first.id())
		return problem, err != nil || size == 0 || was != store.FileStamp{Size: size, MTime: mtime} || problem == archive.Slow || problem == noAccess ||
			problem == whyInCloud && !incloud.Only(first.path())
	}

	// The comics are read ahead. What a turn changes can prove a guess wrong,
	// and then the series reads its comic itself, as it does when the reading
	// failed: only then the loop knows that its drive is gone now.
	ahead := newReadAhead(len(entries), readsAtOnce, func(i int) func() comicRead {
		e := entries[i]
		id := ids.of(e)
		if isLost(e) {
			return nil
		}
		s, err := st.GetSeries(id)
		known := err == nil && !made[id] && !split[id]
		if known && (protected(s) || hasMetadata(s) && s.IssueCount == e.count() && s.FolderPath == e.dir) {
			return nil
		}
		files := e.files(quietly)
		stored, err := st.ListIssues(id)
		if err != nil {
			return nil
		}
		files = inReadingOrder(e, files, stored)
		first := files[0].path()
		if known && !renamed[id] && s.FolderPath == e.dir && sameIssueIDs(stored, e, files) {
			if _, yes := unread(files[0]); hasMetadata(s) || !yes {
				return nil
			}
		}
		numbered := map[string]bool{}
		for _, iss := range stored {
			numbered[iss.ID] = true
		}
		title := seriesTitle(e, files)
		var ask []string
		for _, f := range files[1:] {
			if !numbered[f.id()] && asksFile(f, title) {
				ask = append(ask, f.path())
			}
		}
		return func() comicRead {
			defer takeTurn(first)()
			r := readFirstComic(first, coverFile(id))
			if !r.ok {
				return r
			}
			r.numbers = map[string]string{}
			for _, path := range ask {
				if n, ok := askIssueNumber(path); ok { // else it is asked again
					r.numbers[path] = n
				}
			}
			return r
		}
	})

	for turn, e := range entries {
		if why := cutShort(); why != nil { // the series so far are whole, and nothing was removed
			return abort(why.Error(), why)
		}
		seriesID := ids.of(e)
		allIDs = append(allIDs, seriesID)
		if isLost(e) {
			if ss != nil {
				ss.IncrScanned()
			}
			continue
		}

		// Check if series exists with same issue count AND same folder — skip if
		// unchanged. The path check matters: a folder that moved roots (or had a
		// same-slug twin deleted) keeps its issue count, and skipping it would
		// leave folder_path pointing at a directory that no longer exists.
		//
		// hasMetadata is the staleness term: the file-identity checks below all
		// pass for a row that was indexed by a run where extraction failed (scan
		// timeout, unavailable drive, older scanner), so without it such a row is
		// skipped forever and never retried — its files never change again.
		existing, err := st.GetSeries(seriesID)
		isNew := err != nil || made[seriesID] || split[seriesID] // store.ErrNotFound means new series
		if !isNew && protected(existing) {
			// Part of this series couldn't be read: re-pointing it at the
			// readable twin or replacing its issues would CASCADE away the
			// matches of the issues we couldn't see. Leave it as it is.
			if ss != nil {
				ss.IncrScanned()
			}
			continue
		}
		if !isNew && existing.FolderPath != e.dir && strings.EqualFold(existing.FolderPath, e.dir) {
			// Case-only drift (a case-insensitive volume kept the old
			// spelling): carry every issue's rows to the disk spelling's ids
			// instead of replacing them, which would CASCADE away matches
			// and orphan progress.
			// On failure leave the rows alone: the replace below would CASCADE
			// them away. The next scan retries.
			name := store.NameAfterRename(existing, e.name)
			if err := adoptCase(st, existing, e.dir, name, e.comics, coverDir); err != nil {
				log.Printf("scanner: adopting folder case %s: %v", e.dir, err)
				if ss != nil {
					ss.IncrScanned()
				}
				continue
			}
			if existing, err = st.GetSeries(seriesID); err != nil {
				log.Printf("scanner: re-reading %s: %v", seriesID, err)
				continue
			}
		}
		files := e.files(leave)
		if !isNew && e.hasParts() {
			if err := adoptPathCase(st, existing, files, coverDir); err != nil {
				log.Printf("scanner: adopting case in %s: %v", e.dir, err)
				if ss != nil {
					ss.IncrScanned()
				}
				continue
			}
		}
		stored, err := st.ListIssues(seriesID)
		if err != nil {
			log.Printf("scanner: reading issues of %s: %v", seriesID, err)
			continue
		}
		files = inReadingOrder(e, files, stored)
		if !isNew {
			if named, err := st.NamePlainFolder(existing, e.name, folderYear(e)); err != nil {
				log.Printf("scanner: naming %s: %v", e.dir, err)
			} else if named {
				note(fmt.Sprintf("%s is called %s now, after the folder above it", e.dir, store.SeriesName(e.name)))
			}
			if book := store.BookFormat(e.dir); book != "" {
				if err := st.SetBookFormat(seriesID, book); err != nil {
					log.Printf("scanner: marking %s as collected editions: %v", e.dir, err)
				}
			}
		}
		changed := isNew || renamed[seriesID] || existing.IssueCount != len(files) || existing.FolderPath != e.dir || !sameIssueIDs(stored, e, files)
		if !changed {
			problem, again := "", false
			if !hasMetadata(existing) {
				problem, again = unread(files[0])
			}
			if !again {
				// Of the ones that open, there was nothing to say the first time.
				if problem != "" && problem != archive.Empty && problem != whyInCloud && !archive.IsPDF(files[0].name) {
					noteDamaged(files[0].path(), problem)
				}
				if ss != nil {
					ss.IncrScanned()
				}
				continue
			}
		}

		// Full processing: metadata, cover, upsert, issues
		first := files[0]
		firstPath := first.path()
		read, _ := ahead.take(turn)
		if !read.ok || read.path != firstPath {
			giveWay(0)
			read = readFirstComic(firstPath, coverFile(seriesID))
		}
		m, ok := read.details, read.ok
		if !ok && fileReads(firstPath) {
			// The drive gave us the file, so it's the file: it is listed like
			// any other, and says nothing about the drive.
			ok = true
			if d, _ := readFileDetails(firstPath); d.Problem != whyInCloud {
				noteDamaged(firstPath, d.Problem)
			}
		}
		place := placeOf(first.dir)
		if ok {
			failures[place] = 0
		} else {
			failures[place]++
			recheckRoots() // gone, or an empty mount point left behind?
			_, there := walkedOn[place]
			if there && failures[place] >= maxConsecutiveScanFailures {
				skip(place, errDriveLost)
				delete(walkedOn, place)
				there = false
			}
			if !there {
				// Its series stay as they are; the other folders go on.
				if !lost[place] && isRoot[filepath.Clean(place)] {
					usable--
					rootErr = &rootError{place, errDriveLost}
				}
				lost[place] = true
				if ss != nil {
					ss.IncrScanned()
				}
				continue
			}
		}

		if scanFileDelay > 0 {
			time.Sleep(scanFileDelay)
		}

		if len(read.cover) > 0 && coverDir != "" {
			if err := saveWhole(coverFile(seriesID), read.cover); err != nil {
				log.Printf("scanner: saving the cover of %s: %v", seriesID, err)
			}
		}

		coverPath, _ := filepath.Rel(first.root, firstPath)

		series := store.Series{
			ID:         seriesID,
			Name:       store.SeriesName(e.name),
			FolderPath: e.dir,
			IssueCount: len(files),
			CoverPath:  coverPath,
			Writer:     m.Writer,
			Penciller:  m.Penciller,
			Publisher:  m.Publisher,
			Year:       cmp.Or(m.Year, folderYear(e)),
			CreatedAt:  news.series(e), // ignored on re-scan (INSERT-only)
		}

		if err := st.UpsertSeries(series); err != nil {
			log.Printf("scanner: failed to upsert series %s: %v", seriesID, err)
			if ss != nil {
				ss.IncrScanned()
			}
			continue
		}

		if genres := collectGenres([]string{m.Genre}); len(genres) > 0 {
			if err := st.ReplaceSeriesGenres(seriesID, genres); err != nil {
				log.Printf("scanner: failed to replace genres for %s: %v", seriesID, err)
			}
		}

		// A stored number is kept, so only a new comic's is worked out.
		numbered := map[string]bool{}
		for _, iss := range stored {
			numbered[iss.ID] = true
		}
		title := seriesTitle(e, files)
		var dbIssues []store.Issue
		for i, f := range files {
			iss := store.Issue{ID: f.id(), SeriesID: seriesID, Filename: f.name, Position: i, Root: e.otherRoot(f), AddedAt: news.at}
			if !numbered[iss.ID] {
				iss.Number = issueNumber(f, title, func(path string) string {
					if path == firstPath {
						return read.number
					}
					if n, ok := read.numbers[path]; ok {
						return n
					}
					return extractIssueNumber(path)
				})
			}
			dbIssues = append(dbIssues, iss)
		}
		if err := st.ReplaceIssues(seriesID, dbIssues); err != nil {
			log.Printf("scanner: failed to save issues for %s: %v", seriesID, err)
		} else if book := store.BookFormat(e.dir); book != "" {
			if err := st.SetBookFormat(seriesID, book); err != nil {
				log.Printf("scanner: marking %s as collected editions: %v", e.dir, err)
			}
		}

		// Queue for the auto pipeline only what the scan created or whose
		// files changed (spec §1) — a metadata-only re-read is not a change.
		// Recorded even when auto_pipeline is off, so enabling it later
		// catches up on what arrived meanwhile.
		if changed {
			if err := st.AddPipelinePending(seriesID); err != nil {
				log.Printf("scanner: pipeline pending %s: %v", seriesID, err)
			}
		}

		if isNew {
			newCount++
		}

		if ss != nil {
			ss.AddLog("OK", fmt.Sprintf("series %s · %d issues", e.name, len(files)))
			ss.IncrScanned()
		}
	}

	if len(lost) > 0 && usable == 0 {
		return abort("aborting: drive appears unavailable (repeated read failures)", rootErr)
	}

	if err := noteFiles(st, seen, times, entries); err != nil {
		log.Printf("scanner: noting files: %v", err)
	}

	recheckRoots()
	was, err := st.ListFolderFacts()
	if err == nil {
		facts := map[string]store.FolderFacts{}
		for _, e := range entries {
			id := ids.of(e)
			if isLost(e) {
				continue
			}
			if partial {
				if s, err := st.GetSeries(id); err != nil || protected(s) {
					continue
				}
			}
			facts[id] = folderFacts(e, kept, was[id])
		}
		err = st.SaveFolderFacts(facts)
	}
	if err != nil {
		log.Printf("scanner: what is kept with the comics: %v", err)
	}

	if only != nil {
		if len(lost) > 0 {
			return abort("aborting: the drive went away", fmt.Errorf("scanner: %s: %w", only.folder, errDriveLost))
		}
		only.finish(st, leftOut)
		if ss != nil {
			ss.AddLog("DONE", "scan complete · "+only.folder)
			ss.EndSeriesScan()
		}
		return linkAnnuals(st, func(string) {})
	}

	// Prune what's gone, but keep series under a folder we couldn't read:
	// their files may still be there. An unreadable folder with no series in
	// it (lost+found) doesn't stop pruning.
	recheckRoots()
	allSeries, listErr := st.ListSeries()
	keepIDs := append([]string(nil), allIDs...)
	allIDSet := make(map[string]bool, len(allIDs))
	for _, id := range allIDs {
		allIDSet[id] = true
	}
	removedCount := 0
	for i := range allSeries {
		s := &allSeries[i]
		if allIDSet[s.ID] {
			continue
		}
		if protected(s) {
			keepIDs = append(keepIDs, s.ID)
			continue
		}
		removedCount++
	}
	if kept := len(keepIDs) - len(allIDs); kept > 0 {
		msg := fmt.Sprintf("scan incomplete: kept %d series under unreadable folders", kept)
		log.Printf("scanner: %s", msg)
		if ss != nil {
			ss.AddLog("WARN", msg)
		}
	}

	if err := pick.done(!partial); err != nil {
		log.Printf("scanner: noting what was looked into: %v", err)
	}
	if listErr == nil { // else we can't tell what's protected: prune nothing
		if err := st.DeleteSeriesNotIn(keepIDs); err != nil {
			return abort("aborting: cannot remove what's gone", err)
		}
		if err := st.ForgetRemoved(time.Now()); err != nil {
			log.Printf("scanner: forgetting old series: %v", err)
		}
		forgetGoneEPUBs(comicDirs)
		trimPagePreviews(coverDir, pagePreviewsMax)
		if n, err := cleanCovers(st, coverDir); err != nil {
			log.Printf("scanner: removing old covers: %v", err)
		} else if n > 0 {
			log.Printf("scanner: removed %d pictures of comics that left", n)
		}
	}

	if err := st.StartTracking(); err != nil {
		log.Printf("scanner: noting the first scan: %v", err)
	}

	enough := time.Now().Add(scanDetailsTime)
	if err := readDetails(st, readsAtOnce, func() bool { return time.Now().After(enough) || cutShort() != nil }); err != nil {
		log.Printf("scanner: reading titles and dates: %v", err)
	}

	if root := noRootLeft(comicDirs, walkedOn); root != "" {
		// Every folder went away meanwhile: what is listed is what was, and
		// nobody should read that as "no changes".
		return abort("aborting: drive appears unavailable", &rootError{root, errDriveLost})
	}
	if err := st.SaveLeftOut(leftOut, func(path string) bool {
		return slices.ContainsFunc(skipped, func(d string) bool { return inside(path, d) })
	}); err != nil {
		log.Printf("scanner: noting what isn't listed: %v", err)
	}

	newIssues, removedIssues := 0, 0
	if now, err := comicIDs(st); err != nil {
		log.Printf("scanner: counting new comics: %v", err)
	} else {
		for id := range now {
			if !before[id] && !known[id] {
				newIssues++
			}
		}
		for id := range known {
			if !now[id] {
				removedIssues++
			}
		}
	}

	if ss != nil && oneRoot != "" {
		ss.AddLog("DONE", "scan complete · "+oneRoot)
		ss.EndSeriesScan()
	} else if ss != nil {
		ss.FinishScan(admin.ScanResult{
			SeriesCount:       len(allIDs),
			NewCount:          newCount,
			RemovedCount:      removedCount,
			NewIssueCount:     newIssues,
			RemovedIssueCount: removedIssues,
			WarningCount:      len(skipped) + damagedCount,
		})
		ss.AddLog("DONE", fmt.Sprintf("scan complete · %d series · %d new · %d removed", len(allIDs), newCount, removedCount))
	}
	return linkAnnuals(st, note)
}

func linkAnnuals(st *store.Store, note func(string)) error {
	if err := LinkAnnuals(st); err != nil {
		// Only where annuals are shown; the scan itself is done.
		log.Printf("scanner: putting annuals in their series: %v", err)
	}
	if n, err := st.TuckedAnnuals(); err == nil && n > 0 {
		note(fmt.Sprintf("folders of annuals shown inside other series, which the library doesn't count: %d", n))
	}
	return nil
}

// comicIDs is the id of every comic in the library.
func comicIDs(st *store.Store) (map[string]bool, error) {
	files, err := st.ListIssueFiles()
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, list := range files {
		for _, f := range list {
			ids[f.ID] = true
		}
	}
	return ids, nil
}

// leftOutNote is the line in the log for a comic, or a folder, that isn't listed.
func leftOutNote(l store.LeftOut) string {
	switch l.Why {
	case whyOtherRun:
		return fmt.Sprintf("skipping %s: same folder name as %s, but another run of the series", l.Path, l.Instead)
	case whyExactCopy:
		return fmt.Sprintf("skipping %s: it is a copy of %s", l.Path, l.Instead)
	case whySameFile:
		return fmt.Sprintf("skipping %s: the same name and size as %s", l.Path, l.Instead)
	}
	return fmt.Sprintf("skipping %s: same issue as %s", l.Path, l.Instead)
}

// quietly is for a second look at what the scan says elsewhere.
func quietly(store.LeftOut) {}

// restoreReturned puts back what was kept of series whose folder is back.
func restoreReturned(st *store.Store, ss *admin.ScanState) error {
	back, err := st.RestoreReturned(func(path string) bool {
		fi, err := os.Stat(path)
		return err == nil && !inSystemFolder(path) && leftOutBy(rootOf(path), path) == "" && !st.LeftOut(path, stampOf(fi))
	})
	if len(back) > 0 {
		msg := fmt.Sprintf("%d series are back, with the matches and details they had", len(back))
		log.Printf("scanner: %s", msg)
		if ss != nil {
			ss.AddLog("INFO", msg)
		}
	}
	return err
}

// rootOf is the library folder that dir is in.
func rootOf(dir string) string {
	root, _ := store.RootOf(dir)
	return root
}

// naturalLess is the shared natural, case-insensitive order (issues and pages).
var naturalLess = archive.NaturalLess

// adoptLetterForms has the rows follow a disk that stores accents another way.
func adoptLetterForms(st *store.Store, entries []seriesEntry, coverDir string, protected func(*store.Series) bool) error {
	var disk store.DiskPaths
	for _, e := range entries {
		if rel, err := filepath.Rel(e.root, e.dir); err == nil {
			disk.Folders = append(disk.Folders, rel)
		}
		if rel, err := filepath.Rel(e.root, e.comicsDir()); err == nil {
			for _, c := range e.comics {
				disk.Comics = append(disk.Comics, filepath.Join(rel, c))
			}
		}
	}
	old, err := st.AdoptLetterForms(disk, protected)
	if len(old) > 0 {
		log.Printf("scanner: %d comics have their accents stored another way now, keeping what they had", len(old))
	}
	for _, id := range old {
		if coverDir != "" { // made again when asked for
			os.Remove(filepath.Join(coverDir, store.CoverFile("comic", id)))
			os.RemoveAll(pageThumbDir(coverDir, id))
		}
	}
	return err
}

// withoutFormCopies is e's comics without the copies whose names differ only in
// how accents are stored, which a sync between a Mac and another disk can leave
// side by side. One that is listed already stays, so nothing is lost.
func withoutFormCopies(st *store.Store, e seriesEntry, sizes fileSizes, leave func(store.LeftOut)) []string {
	same := map[string][]string{}
	twice := false
	for _, c := range e.comics {
		k := norm.NFC.String(c)
		same[k] = append(same[k], c)
		twice = twice || len(same[k]) > 1
	}
	if !twice {
		return e.comics
	}
	drop := map[string]bool{}
	for nfc, names := range same {
		if len(names) < 2 {
			continue
		}
		at := func(c string) comicFile { return comicFile{root: e.root, dir: e.comicsDir(), name: c} }
		listed := slices.DeleteFunc(slices.Clone(names), func(c string) bool { return !st.ComicExists(at(c).id()) })
		if len(listed) == 0 {
			if listed = names[:1]; slices.Contains(names, nfc) {
				listed = []string{nfc}
			}
		}
		for _, c := range names {
			if !slices.Contains(listed, c) && sizes.of(at(c)) == sizes.of(at(listed[0])) {
				drop[c] = true
				leave(store.LeftOut{Path: at(c).path(), Why: whySameFile, Instead: at(listed[0]).path()})
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(e.comics), func(c string) bool { return drop[c] })
}

// folderYear is the year a series began, by the name of its folder, or of the
// one that holds its issue 1. 0 when they don't say.
func folderYear(e seriesEntry) int {
	if y := parse.ParseFolder(e.name).Year; y != 0 {
		return y
	}
	for _, p := range e.parts {
		if p.kind == issueFolder && p.number == "1" {
			return parse.ParseFolder(p.name).Year
		}
	}
	return 0
}

// oldestMtime returns the earliest file-modification time among a series'
// comic files, or the zero Time when none is known. times has what the scan saw
// of them already: asking a network drive again takes a while for each.
func oldestMtime(e seriesEntry, times map[string]int64) time.Time {
	var oldest time.Time
	for _, name := range e.comics {
		at, ok := times[comicKey(filepath.Join(e.comicsDir(), name))]
		if !ok {
			continue
		}
		if t := time.UnixMilli(at); oldest.IsZero() || t.Before(oldest) {
			oldest = t
		}
	}
	for _, p := range e.parts {
		if t := oldestMtime(p.seriesEntry, times); !t.IsZero() && (oldest.IsZero() || t.Before(oldest)) {
			oldest = t
		}
	}
	return oldest
}

// readComicDir is os.ReadDir, also in iCloud; a var so a test can fail one folder's read.
var readComicDir = incloud.ReadDir

// listFiles lists the files in dir that can be comics by their names, and what
// else is of use there.
func listFiles(dir string) ([]string, keptFiles, error) {
	entries, err := readComicDir(dir)
	if err != nil {
		return nil, keptFiles{}, err
	}
	files, kept := filesOfUse(dir, entries)
	return files, kept, nil
}

// filesOfUse is listFiles for a folder that has been read.
func filesOfUse(dir string, entries []fs.DirEntry) ([]string, keptFiles) {
	var files []string
	for _, e := range entries {
		// Dotfiles are writeback temp files (.rewrite-*, .convert-*) or macOS
		// AppleDouble shadows (._*), never comics.
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !isComicName(e.Name()) {
			continue
		}
		if archive.IsEPUB(e.Name()) && skipEPUB(filepath.Join(dir, e.Name())) {
			continue
		}
		files = append(files, e.Name())
	}
	return files, findKept(entries)
}

// listComics lists the comics in dir without looking into them. A scan does:
// see comicPicker.
func listComics(dir string) ([]string, error) {
	files, _, err := listFiles(dir)
	files = slices.DeleteFunc(files, func(f string) bool { return packedExts[strings.ToLower(filepath.Ext(f))] })
	return bestKinds(files, func(better, worse string) bool { return true }), err
}

// skipEPUB reports whether the ePUB at path stays out of the library: a novel,
// or a book its store locked. (A locked comic and a locked novel look the
// same.) Each file is looked into once until it changes. One that couldn't be
// read is listed, like a damaged CBZ: the drive may be away.
func skipEPUB(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || incloud.OnlyThere(path, fi) {
		return false
	}
	key := fmt.Sprintf("%s|%d|%d", path, fi.Size(), fi.ModTime().UnixNano())
	if v, ok := epubSkips.Load(path); ok && v.(epubSkip).key == key {
		return v.(epubSkip).why != nil
	}
	err = archive.CheckEPUB(path)
	if err != nil && !errors.Is(err, archive.ErrEPUB) {
		return false
	}
	epubSkips.Store(path, epubSkip{key, err})
	if err != nil {
		log.Printf("scanner: leaving out %s: %v", path, err)
	}
	return err != nil
}

type epubSkip struct {
	key string
	why error // nil: a comic
}

var epubSkips sync.Map // path -> epubSkip

// lockedEPUBs lists the copy-locked ePUBs left out of these folders, sorted. The
// app asks every few seconds, so it must not look at the drives: one would never
// get to sleep.
func lockedEPUBs(roots []string) []string {
	out := []string{}
	epubSkips.Range(func(p, v any) bool {
		if !errors.Is(v.(epubSkip).why, archive.ErrEPUBLocked) {
			return true
		}
		path := p.(string)
		for _, root := range roots {
			if inside(path, root) && !store.RootOffline(root) {
				out = append(out, path)
				break
			}
		}
		return true
	})
	sort.Strings(out)
	return out
}

// forgetGoneEPUBs is for a scan: it drops the skipped ePUBs that are no longer
// in these folders.
func forgetGoneEPUBs(roots []string) {
	epubSkips.Range(func(p, _ any) bool {
		for _, root := range roots {
			if inside(p.(string), root) && !store.RootOffline(root) {
				if _, err := os.Stat(p.(string)); errors.Is(err, fs.ErrNotExist) {
					epubSkips.Delete(p)
				}
				break
			}
		}
		return true
	})
}

var (
	errRootOffline = errors.New("folder is offline")
	errScanFault   = errors.New("the scan stopped because of a fault in LCS")
	errDriveLost   = errors.New("its drive looks disconnected (repeated read failures)")
)

// fileReadTimeout bounds fileReads on a drive that hangs; a var for tests.
var fileReadTimeout = 10 * time.Second

// fileReads tells a damaged comic from a lost drive, once a comic couldn't be
// opened: whether the drive still hands over both ends of the file (where its
// format is told and a zip has its index). A file we may not read counts as
// read: the drive is there to say so.
func fileReads(path string) bool {
	reads, _ := driveGives(path)
	return reads
}

// driveGives is fileReads, and also tells when the drive took too long to say.
func driveGives(path string) (reads, late bool) {
	if incloud.Only(path) {
		return true, false // the disk is there, the file is elsewhere
	}
	ch := make(chan bool, 1)
	go func() {
		f, err := os.Open(path)
		if err != nil {
			ch <- errors.Is(err, fs.ErrPermission)
			return
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			ch <- false
			return
		}
		buf := make([]byte, 64<<10)
		for _, at := range []int64{0, max(0, fi.Size()-int64(len(buf)))} {
			if _, err := f.ReadAt(buf, at); err != nil && err != io.EOF {
				ch <- false
				return
			}
		}
		ch <- true
	}()
	select {
	case ok := <-ch:
		return ok, false
	case <-time.After(fileReadTimeout):
		return false, true
	}
}

// folderTitle is store.FolderTitle, but the folder's own name when its comics
// have that too: "Marvel/1985/1985 001.cbz" is a series called 1985.
func folderTitle(dir string, comics []string) string {
	name := filepath.Base(dir)
	title := store.FolderTitle(dir)
	if title != name && slices.ContainsFunc(comics, func(c string) bool {
		return titleKey(store.LooseSeriesName(c, "")) == titleKey(name)
	}) {
		return name
	}
	return title
}

// looseRow is the loose series in dir that lists an entry's first comic, nil for
// none.
func looseRow(st *store.Store, e seriesEntry, dir string) *store.Series {
	if len(e.comics) == 0 {
		return nil
	}
	return st.LooseSeriesOf(comicFile{root: e.root, dir: e.comicsDir(), name: e.comics[0]}.id(), dir)
}

// looseEntries groups the comics that lie in the library folder itself into
// series by their names. One that is listed already keeps the name it was
// first given, whatever its first file is called now.
func looseEntries(st *store.Store, root string, comics []string) []seriesEntry {
	sort.Slice(comics, func(i, j int) bool { return naturalLess(comics[i], comics[j]) })
	var out []seriesEntry
	at := map[string]int{} // series id -> index in out
	for _, c := range comics {
		name := store.LooseSeriesName(c, filepath.Base(root))
		if s := st.LooseSeriesOf(comicFile{root: root, dir: root, name: c}.id(), root); s != nil {
			name = filepath.Base(s.FolderPath)
		}
		id := slugify(name)
		i, ok := at[id]
		if !ok {
			if s, err := st.GetSeries(id); err == nil && store.IsLoose(s.FolderPath) && strings.EqualFold(store.DiskFolder(s.FolderPath), root) {
				name = filepath.Base(s.FolderPath)
			}
			i = len(out)
			at[id] = i
			out = append(out, seriesEntry{name: name, dir: store.LooseFolder(root, name), root: root, loose: true})
		}
		out[i].comics = append(out[i].comics, c)
	}
	return out
}

// unseenRoot reports whether a root this scan can't read holds no stored
// series. It may be a folder never scanned, or one whose path was spelled
// differently when it was: then its rows look like a removed folder's. The
// scan can't tell the two apart, so it keeps every series outside the roots
// until that folder is back.
func unseenRoot(comicDirs, skipped []string, st *store.Store) bool {
	seen := map[string]bool{}
	all, err := st.ListSeries()
	if err != nil {
		return true
	}
	for _, s := range all {
		if root, ok := store.RootOf(s.FolderPath); ok {
			seen[root] = true
		}
	}
	spread, err := st.SpreadSeries()
	if err != nil {
		return true
	}
	for root := range spread {
		seen[root] = true
	}
	for _, root := range comicDirs {
		if slices.Contains(skipped, root) && !seen[filepath.Clean(root)] {
			return true
		}
	}
	return false
}

// readsSkipped reports whether series s keeps its folder, or any issue's
// folder, in or below one of the unreadable skipped folders.
func readsSkipped(st *store.Store, s *store.Series, skipped []string) bool {
	under := func(p string) bool {
		return slices.ContainsFunc(skipped, func(d string) bool { return inside(p, d) })
	}
	if under(s.FolderPath) {
		return true
	}
	issues, err := st.ListIssues(s.ID)
	if err != nil {
		return true // can't tell: leave it alone
	}
	for _, iss := range issues {
		if under(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root)) {
			return true
		}
	}
	return false
}

// scanTimeoutFor scales the archive-open budget by file size so multi-GB
// omnibus editions don't hit the 30s floor before their cover reads. Opening a
// large cbz reads the central directory at EOF then decodes page 0; both grow
// with size. ponytail: integer GB steps, cap at 5min — upgrade to a real
// bytes/sec budget only if the cap starts biting.
func scanTimeoutFor(comicPath string) time.Duration {
	if archive.IsPDF(comicPath) {
		return archive.PDFTimeout + 5*time.Second // it gives up by itself, with ErrPDF
	}
	fi, err := os.Stat(comicPath)
	if err != nil {
		return scanFileTimeout
	}
	gb := fi.Size() / (1 << 30)
	d := scanFileTimeout + time.Duration(gb)*60*time.Second
	if d > 5*time.Minute {
		d = 5 * time.Minute
	}
	return d
}

// comicRead is what a scan reads from the first comic of a series.
type comicRead struct {
	path    string
	ok      bool // false when it couldn't be opened: it is damaged, or its drive is gone
	details issueMetadata
	number  string            // by its details
	cover   []byte            // for the series, nil when it has one or this comic gives none
	numbers map[string]string // of the series' other new comics whose names don't say, by path
}

// openFront is archive.OpenFront; a var so a test can be a slow disk.
var openFront = archive.OpenFront

// readFirstComic opens a comic once for its details and, unless there is a file
// at coverPath, for the series' cover. It keeps nothing on disk. Bounded by
// scanTimeoutFor.
func readFirstComic(comicPath, coverPath string) comicRead {
	if incloud.Only(comicPath) {
		return comicRead{path: comicPath}
	}
	if archive.IsPDF(comicPath) {
		archive.PreparePDF() // slow once; not this file's fault, so not on its clock
	}
	ch := make(chan comicRead, 1)
	go func() {
		read := comicRead{path: comicPath}
		defer func() { ch <- read }()
		defer caught("scanner: reading "+comicPath, nil)
		stamp := comicStamp(comicPath) // before it is read
		ar, err := openFront(comicPath, coverPages+nextPages)
		if errors.Is(err, archive.ErrPDF) {
			// The drive is fine, this PDF isn't: a folder of locked PDFs
			// must not look like an unplugged drive and abort the scan.
			log.Printf("scanner: %s: %v", comicPath, err)
			read.ok = true
			return
		}
		if err != nil {
			return
		}
		defer ar.Close()
		read.ok = true
		if info, err := metadata.ParseComicInfo(ar.ComicInfoXML()); err == nil {
			read.number = info.Number
			read.details = issueMetadata{
				Writer:    info.Writer,
				Penciller: info.Penciller,
				Publisher: metadata.CanonicalPublisher(info.Publisher),
				Genre:     info.Genre,
				Year:      info.Year,
			}
		}
		// CoverKeeper sees to the rest after the scan: a cover from another file
		// than this one, and a series whose first comic gives none.
		if _, have := noteOf(coverPath); have {
			return
		}
		src := coverSourceOf(comicPath, ar)
		src.decoding = scanDecoding
		cover, err := makeCover(src)
		if !cover.made {
			log.Printf("scanner: no cover from %s: %v", comicPath, err)
			return
		}
		read.cover = withNote(cover.data, coverNote(stamp))
	}()
	timeout := scanTimeoutFor(comicPath)
	select {
	case read := <-ch:
		return read
	case <-time.After(timeout):
		log.Printf("scanner: timeout reading %s (>%s), skipping", comicPath, timeout)
		return comicRead{path: comicPath}
	}
}

// scanDecoding leaves half the processor to who is reading while a scan makes
// covers, and bounds the memory for whole pages.
var scanDecoding = make(chan struct{}, min(4, max(1, runtime.NumCPU()/2)))

type issueMetadata struct {
	Writer    string
	Penciller string
	Publisher string
	Genre     string
	Year      int
}

// hasMetadata reports whether a stored series row actually carries scanned
// metadata. A row with none was written by a run whose extraction failed, and
// must not be skipped by the unchanged-files check — see the call site.
// Publisher and Writer are the two fields nearly every ComicInfo.xml sets, so
// both being empty means the whole issueMetadata struct went unwritten rather
// than one tag being absent from the file.
func hasMetadata(s *store.Series) bool {
	if s == nil {
		return false
	}
	return strings.TrimSpace(s.TaggedPublisher) != "" || strings.TrimSpace(s.Writer) != ""
}

func mostCommon(values []string) string {
	counts := make(map[string]int)
	for _, v := range values {
		if v != "" {
			counts[v]++
		}
	}
	var best string
	var bestCount int
	for v, c := range counts {
		if c > bestCount {
			best = v
			bestCount = c
		}
	}
	return best
}

func earliestYear(years []int) int {
	var min int
	for _, y := range years {
		if y > 0 && (min == 0 || y < min) {
			min = y
		}
	}
	return min
}

func collectGenres(rawGenres []string) []string {
	seen := make(map[string]bool)
	for _, raw := range rawGenres {
		for _, g := range strings.Split(raw, ",") {
			g = strings.TrimSpace(g)
			if g != "" && !seen[g] {
				seen[g] = true
			}
		}
	}
	result := make([]string, 0, len(seen))
	for g := range seen {
		result = append(result, g)
	}
	sort.Strings(result)
	return result
}

// seriesEntry is one series folder found on disk, plus the same-root twin
// folders whose comics it also lists (see ScanLibrary).
type seriesEntry struct {
	name   string
	dir    string
	comics []string // naturally sorted
	root   string
	twins  []seriesEntry
	parts  []seriesPart    // volume and Specials folders inside dir (joinVolumeFolders)
	listed map[string]bool // paths of the comics its row has, when it has twins or parts
	loose  bool            // comics lie in no folder of their own; dir is made up (store.LooseFolder)
}

// comicsDir is the folder on disk that holds e.comics.
func (e seriesEntry) comicsDir() string {
	return store.DiskFolder(e.dir)
}

// above is the folder on disk that holds the series' folder, or its comics
// when they have none.
func (e seriesEntry) above() string {
	if e.loose {
		return e.comicsDir()
	}
	return filepath.Dir(e.dir)
}

// otherRoot is store.Issue.Root for one of the series' comics.
func (e seriesEntry) otherRoot(f comicFile) string {
	if f.root == e.root {
		return ""
	}
	return f.root
}

// comicFile is one comic of a series: its library root, folder and filename.
type comicFile struct {
	root, dir, name string
	// volumeNumber is the volume of the folder a comic is alone in: its
	// number when neither its name nor its ComicInfo.xml has one.
	volumeNumber string
	// special: "Naruto SP01" is not chapter 1, so it gets no number.
	special bool
}

func (f comicFile) path() string { return filepath.Join(f.dir, f.name) }

// id is the comic's path-derived id, relative to the library root.
func (f comicFile) id() string {
	rel, _ := filepath.Rel(f.root, filepath.Join(f.dir, f.name)) // dir is always under root
	return pathToID(filepath.ToSlash(rel))
}

// files lists the series' comics: the primary folder's, then each twin's,
// in a fixed order so an unchanged pair of folders yields the same list
// every scan. An issue a twin shares with an earlier folder — the same
// filename, or the same parsed number and format — is listed once, from the
// primary folder (or the earlier twin); skip is told about each dropped copy.
// Within one folder nothing is dropped (two #1 variants both stay).
func (e seriesEntry) files(skip func(store.LeftOut)) []comicFile {
	if e.hasParts() {
		return e.joinedFiles(skip)
	}
	var out []comicFile
	seen := map[string]string{} // dedup key -> path of the kept copy, earlier folders only
	add := func(root, dir string, comics []string) {
		mine := map[string]string{}
		for _, c := range comics {
			keys := []string{"name:" + store.FoldName(c)}
			if p := parse.ParseFile(c); p.Number != "" {
				keys = append(keys, "num:"+p.Format+"#"+parse.TrimNumber(p.Number))
			}
			dup := ""
			for _, k := range keys {
				if kept, ok := seen[k]; ok {
					dup = kept
					break
				}
			}
			if dup != "" && !e.bothListed(filepath.Join(dir, c), dup) {
				skip(store.LeftOut{Path: filepath.Join(dir, c), Why: whySameIssue, Instead: dup})
				continue
			}
			for _, k := range keys {
				mine[k] = filepath.Join(dir, c)
			}
			out = insertByNumber(out, comicFile{root: root, dir: dir, name: c}, dir != e.comicsDir())
		}
		for k, v := range mine {
			if _, ok := seen[k]; !ok {
				seen[k] = v
			}
		}
	}
	add(e.root, e.comicsDir(), e.comics)
	for _, tw := range e.twins {
		add(tw.root, tw.comicsDir(), tw.comics)
	}
	return out
}

// bothListed reports whether two comics that look like one issue have been
// listed side by side. Then both stay: names are read better than they were,
// and a comic someone is reading must not leave the list for that.
func (e seriesEntry) bothListed(path, other string) bool {
	return e.listed[path] && e.listed[other]
}

// insertByNumber appends f, or — for a twin's comic — inserts it before the
// first listed comic of the same format with a higher parsed number, so a
// twin issue that fills a gap lands in number order. The listed comics keep
// their relative (natural filename) order; a single-folder series is
// untouched. A twin comic with no parsed number goes last.
func insertByNumber(out []comicFile, f comicFile, twin bool) []comicFile {
	p := parse.ParseFile(f.name)
	if twin && p.Number != "" {
		n := parse.TrimNumber(p.Number)
		for i, o := range out {
			q := parse.ParseFile(o.name)
			if q.Number != "" && q.Format == p.Format && naturalLess(n, parse.TrimNumber(q.Number)) {
				return append(out[:i], append([]comicFile{f}, out[i:]...)...)
			}
		}
	}
	return append(out, f)
}

// sameIssueIDs reports whether the stored issues are exactly the comics on
// disk. Ids are path-derived (folder + filename), so this catches in-place
// renames (e.g. an organize run against another DB) and a file moving
// between twin folders, either of which would leave ids pointing at files
// that no longer exist.
func sameIssueIDs(issues []store.Issue, e seriesEntry, files []comicFile) bool {
	if len(issues) != len(files) {
		return false
	}
	root := make(map[string]string, len(issues))
	for _, iss := range issues {
		root[iss.ID] = iss.Root
	}
	for _, f := range files {
		if r, ok := root[f.id()]; !ok || r != e.otherRoot(f) {
			return false
		}
	}
	return true
}

// adoptCase is adoptFolderCase; a var so a test can make it fail.
var adoptCase = adoptFolderCase

// adoptFolderCase migrates a series whose stored folder differs from disk
// only by case onto the disk spelling, keeping every issue-keyed row. Each
// issue is paired with its disk file case-insensitively (an organize
// case-only file rename can have drifted too) and takes the disk filename,
// so the scan's exact filename check then passes instead of replacing rows.
func adoptFolderCase(st *store.Store, s *store.Series, dir, name string, comics []string, coverDir string) error {
	issues, err := st.ListIssues(s.ID)
	if err != nil {
		return err
	}
	root, ok := store.RootOf(dir)
	if !ok {
		root = filepath.Dir(dir)
	}
	pairs := make([]store.IDPair, 0, len(issues))
	for _, iss := range issues {
		if store.InTwinFolder(s.FolderPath, iss.ID, iss.Filename, iss.Root) {
			continue // a twin folder's issue keeps its id; only the primary drifted
		}
		if store.InSubfolder(s.FolderPath, iss.ID, iss.Filename, iss.Root) {
			continue // adoptPathCase pairs it with its own folder on disk
		}
		fn := iss.Filename
		for _, c := range comics {
			if c == iss.Filename {
				fn = c
				break
			}
			if strings.EqualFold(c, iss.Filename) {
				fn = c
			}
		}
		pairs = append(pairs, store.IDPair{Old: iss.ID, New: comicFile{root: root, dir: store.DiskFolder(dir), name: fn}.id(), Filename: fn})
	}
	if err := st.MigrateSeriesFolder(s.ID, s.ID, dir, name, pairs); err != nil {
		return err
	}
	// /sync must re-send the series with its new inline issue ids, or the
	// app keeps the old ids and writes orphan progress.
	if err := st.TouchSeries(s.ID); err != nil {
		log.Printf("scanner: touch %s: %v", s.ID, err)
	}
	for _, p := range pairs {
		if p.Old != p.New && coverDir != "" {
			os.Remove(filepath.Join(coverDir, store.CoverFile("comic", p.Old)))
		}
	}
	return nil
}

// goesOnIn reports whether tw, the same folder in another library folder, holds
// more of series p: "Saga 051" and up on the disk that had room. Two runs of a
// series can have one folder name too ("Batman" of 2011 and of 2016), and share
// their numbers but not their years.
func goesOnIn(st *store.Store, id string, p, tw seriesEntry) bool {
	if p.hasParts() || tw.hasParts() || len(tw.parts) > 0 {
		return true // numbers start again in every volume
	}
	if issues, err := st.ListIssues(id); err != nil || slices.ContainsFunc(issues, func(i store.Issue) bool { return i.Root == tw.root }) {
		return true // it is listed already
	}
	years := map[string]int{}
	for _, c := range p.comics {
		if f := parse.ParseFile(c); f.Number != "" && f.Year != 0 {
			years[f.Format+"#"+parse.TrimNumber(f.Number)] = f.Year
		}
	}
	same, other := 0, 0
	for _, c := range tw.comics {
		f := parse.ParseFile(c)
		y := years[f.Format+"#"+parse.TrimNumber(f.Number)]
		if y == 0 || f.Year == 0 {
			continue
		}
		if d := y - f.Year; d < -1 || d > 1 { // a cover date can be next year's
			other++
		} else {
			same++
		}
	}
	return other <= same
}

// betterTwin reports whether folder a (n comics) should hold a series id
// over same-slug folder b (m comics) when no row decides: more comics wins,
// then the spelling with a colon (organize's canonical form, which
// downloaders strip), then the bytewise-first name.
func betterTwin(a string, n int, b string, m int) bool {
	if n != m {
		return n > m
	}
	if ca, cb := strings.Contains(a, ":"), strings.Contains(b, ":"); ca != cb {
		return ca
	}
	return a < b
}
