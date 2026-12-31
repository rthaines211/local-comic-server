// Package moves gives comics and series folders another name, on disk and in the
// library together, and takes a batch of that back.
//
// Whoever calls it keeps scans and other writers away meanwhile
// (admin.BeginRename).
package moves

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/rthaines211/gutter-server/rename"
	"github.com/rthaines211/gutter-server/store"
)

// Refusal is a user-facing reason why nothing was changed.
type Refusal string

func (r Refusal) Error() string { return string(r) }

const (
	fileTaken   Refusal = "a file with that name already exists"
	folderTaken Refusal = "target folder already exists"
	seriesTaken Refusal = "a series with that name already exists"
	fileGone    Refusal = "The file isn't there under the name LCS has for it. Scan your comics and try again."
	folderGone  Refusal = "The folder isn't there under the name LCS has for it. Scan your comics and try again."
	listed      Refusal = "LCS still lists another comic under that name. Scan your comics and try again."
	addedFolder Refusal = "You added this folder, or one inside it, to LCS as a comics folder, so LCS doesn't rename it."
)

const (
	diskFull   Refusal = "The disk is full, so nothing was renamed. Make some room and try again."
	notAllowed Refusal = "LCS isn't allowed to change names in that folder. Check who can write to it."
)

// plain gives the errors a person can do something about in their words. The
// name on disk and the library are as they were.
func plain(err error) error {
	switch {
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT), store.DiskFull(err):
		return diskFull
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		return notAllowed
	}
	return err
}

var osRename = os.Rename // tests make it fail

// Batch is one press of a button: everything it renames is undone together.
type Batch struct {
	st       *store.Store
	dirs     []string // the folders added to LCS
	coverDir string
	what     string
	id       int64 // 0 until something is renamed
}

// Start begins a batch. what says what it is, for the person who may undo it.
func Start(st *store.Store, dirs []string, coverDir, what string) *Batch {
	Recover(st, coverDir)
	return &Batch{st: st, dirs: dirs, coverDir: coverDir, what: what}
}

func rootOf(folder string) string {
	folder = store.DiskFolder(filepath.Clean(folder))
	if root, ok := store.RootOf(folder); ok {
		return root
	}
	return filepath.Dir(folder)
}

func (b *Batch) begin(r store.Rename) (int64, error) {
	if b.id == 0 {
		id, err := b.st.NewRenameBatch(b.what, time.Now())
		if err != nil {
			return 0, err
		}
		b.id = id
	}
	r.Batch = b.id
	return b.st.StartRename(r)
}

// there reports whether something is at path. One it can't tell about counts
// as there, so nothing is taken for lost.
func there(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// do renames was to now on disk, then runs finish, which changes the rows. When
// that fails the disk goes back, so the two never part.
func do(st *store.Store, id int64, was, now string, back store.RenameState, finish func() error) error {
	settle := func() {
		var err error
		if back == "" {
			err = st.ForgetRename(id)
		} else {
			err = st.SetRenameState(id, back)
		}
		if err != nil { // Recover sees to it
			log.Printf("moves: noting that %s kept its name: %v", was, err)
		}
	}
	if err := osRename(was, now); err != nil {
		settle()
		return err
	}
	if err := finish(); err != nil {
		if rerr := osRename(now, was); rerr != nil {
			// Still noted as under way: Recover finishes it.
			log.Printf("moves: %s is %s on disk and not in the library, will try again: %v", was, now, rerr)
			return err
		}
		settle()
		return err
	}
	return nil
}

// Comic gives a comic another file name in its folder, and returns its new id.
func (b *Batch) Comic(id, filename string) (newID string, err error) {
	return b.comic(id, "", filename)
}

// ToSeries moves a comic to the folder of another series, keeping its name.
func (b *Batch) ToSeries(id, seriesID string) (newID string, err error) {
	return b.comic(id, seriesID, "")
}

// Unlisted is Comic for a file at path, below the library folder root, that the
// library doesn't list yet.
func (b *Batch) Unlisted(root, path, filename string) (newID string, err error) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", err
	}
	return b.file(store.PathToID(rel), store.ComicFile{Root: root, Dir: filepath.Dir(path), Filename: filepath.Base(path)}, "", filename)
}

func (b *Batch) comic(id, seriesID, filename string) (string, error) {
	f, err := b.st.ComicFile(id)
	if err != nil {
		return "", err
	}
	return b.file(id, f, seriesID, filename)
}

func (b *Batch) file(id string, f store.ComicFile, seriesID, filename string) (string, error) {
	root, dir := f.Root, f.Dir
	if filename == "" {
		filename = f.Filename
	}
	if seriesID != "" {
		to, err := b.st.GetSeries(seriesID)
		if err != nil {
			return "", err
		}
		root, dir = rootOf(to.FolderPath), store.DiskFolder(to.FolderPath)
		if !there(dir) {
			return "", folderGone
		}
	}
	was, now := filepath.Join(f.Dir, f.Filename), filepath.Join(dir, filename)
	if was == now {
		return id, nil
	}
	if !there(was) {
		return "", fileGone
	}
	if !rename.Free(was, now) {
		return "", fileTaken
	}
	rel, err := filepath.Rel(root, now)
	if err != nil {
		return "", err
	}
	newID := store.PathToID(rel)
	if newID != id && b.st.ComicExists(newID) {
		return "", listed
	}
	n, err := b.begin(store.Rename{Root: root, Was: was, Now: now})
	if err != nil {
		return "", plain(err)
	}
	if err := do(b.st, n, was, now, "", func() error {
		return b.st.FinishComicRename(store.ComicRename{Rename: n, Old: id, New: newID, Filename: filename, Series: seriesID})
	}); err != nil {
		return "", plain(err)
	}
	forgetPictures(b.coverDir, id, newID)
	log.Printf("moves: %s is %s now", was, now)
	return newID, nil
}

// Folder gives a series' folder another name where it is, and returns the
// series' id and name after. The series in folders inside it go along.
func (b *Batch) Folder(seriesID, name string) (newID, newName string, err error) {
	s, err := b.st.GetSeries(seriesID)
	if err != nil {
		return "", "", err
	}
	was := filepath.Clean(s.FolderPath)
	now := filepath.Join(filepath.Dir(was), name)
	if was == now {
		return s.ID, s.Name, nil
	}
	if slices.ContainsFunc(b.dirs, func(d string) bool {
		d = filepath.Clean(d)
		return d == was || strings.HasPrefix(d, was+string(filepath.Separator))
	}) {
		return "", "", addedFolder
	}
	if !there(was) {
		return "", "", folderGone
	}
	if !rename.Free(was, now) {
		return "", "", folderTaken
	}
	root := rootOf(was)
	plan, err := b.st.PlanFolderRename(root, was, now, nil)
	if errors.Is(err, store.ErrListed) {
		return "", "", seriesTaken
	} else if err != nil {
		return "", "", err
	}
	n, err := b.begin(store.Rename{IsFolder: true, Root: root, Was: was, Now: now})
	if err != nil {
		return "", "", plain(err)
	}
	if err := do(b.st, n, was, now, "", func() error { return b.st.FinishFolderRename(n, false, plan) }); err != nil {
		return "", "", plain(err)
	}
	movePictures(b.coverDir, plan)
	log.Printf("moves: %s is %s now", was, now)
	for _, in := range plan.Series {
		if in.WasID == seriesID {
			return in.NowID, in.NowName, nil
		}
	}
	return seriesID, s.Name, nil
}

// PageThumbName is what the folder with a comic's page thumbnails is called, in
// CoverDir/page_thumbs. A comic id can be too long for a file name.
func PageThumbName(comicID string) string {
	sum := sha256.Sum256([]byte(comicID))
	return hex.EncodeToString(sum[:])
}

// forgetPictures drops the saved pictures of comic ids: those under the old id
// are of no use, and those under the new one can be another comic's, from before.
func forgetPictures(coverDir string, ids ...string) {
	if coverDir == "" {
		return
	}
	for _, id := range ids {
		os.Remove(filepath.Join(coverDir, store.CoverFile("comic", id)))
		os.RemoveAll(filepath.Join(coverDir, "page_thumbs", PageThumbName(id)))
	}
}

// movePictures gives the series' covers their new names; the comics' are made
// again when asked for.
func movePictures(coverDir string, plan store.FolderRename) {
	if coverDir == "" {
		return
	}
	for _, s := range plan.Series {
		if s.WasID != s.NowID {
			from, to := filepath.Join(coverDir, store.CoverFile("series", s.WasID)), filepath.Join(coverDir, store.CoverFile("series", s.NowID))
			os.Remove(to)
			os.Rename(from, to)
		}
	}
	for _, c := range plan.Comics {
		if c.Old != c.New {
			forgetPictures(coverDir, c.Old, c.New)
		}
	}
}

// Report is what an undo did.
type Report struct {
	Undone int
	Errors []string // one line for each that couldn't be
}

// UndoLast is Undo for the latest batch, which must be the one with this id: a
// second press, or another rename meanwhile, must not take back another.
func UndoLast(st *store.Store, coverDir string, id int64) (Report, error) {
	last, err := st.LastRenameBatch()
	if err != nil {
		return Report{}, err
	}
	if last == nil || last.ID != id {
		return Report{}, Refusal("That was undone already, or something else was renamed since. Nothing was changed.")
	}
	return Undo(st, coverDir, id)
}

// Undo takes back a batch, the last rename first. What can't be taken back now
// (its old name is in use) stays in the batch, for another try; what isn't there
// any more under the name LCS gave it is dropped from it.
func Undo(st *store.Store, coverDir string, batch int64) (Report, error) {
	var rep Report
	Recover(st, coverDir)
	list, err := st.RenamesToUndo(batch)
	if err != nil {
		return rep, err
	}
	for _, r := range list {
		if store.RootOffline(r.Root) || !there(r.Root) {
			return rep, Refusal(fmt.Sprintf("The comics folder %s isn't connected. Connect it and try again.", r.Root))
		}
	}
	for _, r := range list {
		err := plain(undo(st, coverDir, r))
		var no Refusal
		switch {
		case err == nil:
			rep.Undone++
		case errors.As(err, &no):
			rep.Errors = append(rep.Errors, fmt.Sprintf("%s: %s", filepath.Base(r.Now), no))
		default:
			log.Printf("moves: undoing %s -> %s: %v", r.Was, r.Now, err)
			rep.Errors = append(rep.Errors, fmt.Sprintf("%s: %v", filepath.Base(r.Now), err))
		}
	}
	return rep, nil
}

// converted is the .cbz a comic that wasn't one became since (LCS does that to
// write details into it): the names it has now and should have.
func converted(r store.Rename) (was, now string, ok bool) {
	ext := strings.ToLower(filepath.Ext(r.Now))
	if r.IsFolder || !slices.Contains([]string{".cbr", ".cb7", ".cbt", ".rar"}, ext) {
		return "", "", false
	}
	cbz := func(p string) string { return strings.TrimSuffix(p, filepath.Ext(p)) + ".cbz" }
	return cbz(r.Was), cbz(r.Now), there(cbz(r.Now))
}

func undo(st *store.Store, coverDir string, r store.Rename) error {
	if !there(r.Now) {
		was, now, ok := converted(r)
		if !ok {
			if err := st.ForgetRename(r.ID); err != nil {
				return err
			}
			return Refusal("it was renamed, moved or deleted since")
		}
		r.Was, r.Now = was, now
	}
	if !rename.Free(r.Now, r.Was) {
		return Refusal(fmt.Sprintf("something else is called %s now", filepath.Base(r.Was)))
	}
	finish, err := takeBack(st, coverDir, r)
	if errors.Is(err, store.ErrListed) {
		return listed
	} else if err != nil {
		return err
	}
	// Its folder can be gone when nothing was left in it.
	if err := os.MkdirAll(filepath.Dir(r.Was), 0o755); err != nil {
		return err
	}
	if err := st.SetRenameState(r.ID, store.RenameUndoing); err != nil {
		return err
	}
	if err := do(st, r.ID, r.Now, r.Was, store.RenameDone, finish); err != nil {
		return err
	}
	log.Printf("moves: %s is %s again", r.Now, r.Was)
	return nil
}

// takeBack works out what an undo changes in the library, and returns what does
// it once the disk is back.
func takeBack(st *store.Store, coverDir string, r store.Rename) (func() error, error) {
	if r.IsFolder {
		plan, err := st.PlanFolderRename(r.Root, r.Now, r.Was, r.Series)
		return func() error {
			err := st.FinishFolderRename(r.ID, true, plan)
			if err == nil {
				movePictures(coverDir, plan)
			}
			return err
		}, err
	}
	c, err := comicRename(r, r.Now, r.Was, rootOf(filepath.Dir(r.Now)))
	if err != nil {
		return nil, err
	}
	c.Undo = true
	if c.Old != c.New && st.ComicExists(c.New) && st.ComicExists(c.Old) {
		return nil, store.ErrListed
	}
	return func() error { return finishComic(st, coverDir, c, r.Now, r.Was) }, nil
}

// comicRename is what giving the comic at from the path to changes. fromRoot is
// the library folder it is in now.
func comicRename(r store.Rename, from, to, fromRoot string) (store.ComicRename, error) {
	a, err := filepath.Rel(fromRoot, from)
	if err != nil {
		return store.ComicRename{}, err
	}
	b, err := filepath.Rel(rootOf(filepath.Dir(to)), to)
	if err != nil {
		return store.ComicRename{}, err
	}
	return store.ComicRename{Rename: r.ID, Old: store.PathToID(a), New: store.PathToID(b), Filename: filepath.Base(to)}, nil
}

func finishComic(st *store.Store, coverDir string, c store.ComicRename, from, to string) error {
	if dir := filepath.Dir(to); dir != filepath.Dir(from) && st.ComicExists(c.Old) {
		id, err := st.SeriesAt(dir)
		if err != nil {
			return err
		}
		if id == "" { // it left the library when it was empty
			rel, err := filepath.Rel(rootOf(dir), dir)
			if err != nil {
				return err
			}
			id = store.FolderSeriesID(rel)
			if err := st.UpsertSeries(store.Series{ID: id, Name: store.SeriesName(filepath.Base(dir)), FolderPath: dir}); err != nil {
				return err
			}
		}
		c.Series = id
	}
	if err := st.FinishComicRename(c); err != nil {
		return err
	}
	forgetPictures(coverDir, c.Old, c.New)
	return nil
}

// called reports whether path is on disk under exactly this name. A Mac's disk
// finds "batman" when asked for "Batman".
func called(path string) (bool, error) {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == filepath.Base(path) }), nil
}

// Recover brings the library in line with the disk after a rename that was cut
// off in the middle: by a crash, or by a disk that went away before the name
// could be put back.
func Recover(st *store.Store, coverDir string) {
	list, err := st.InterruptedRenames()
	if err != nil {
		log.Printf("moves: reading what was under way: %v", err)
		return
	}
	for _, r := range list {
		if store.RootOffline(r.Root) || !there(r.Root) {
			continue // later
		}
		if err := recover1(st, coverDir, r); err != nil {
			log.Printf("moves: %s -> %s was cut off, and can't be finished yet: %v", r.Was, r.Now, err)
		}
	}
}

func recover1(st *store.Store, coverDir string, r store.Rename) error {
	was, err := called(r.Was)
	if err != nil {
		return err
	}
	now, err := called(r.Now)
	if err != nil {
		return err
	}
	if r.State == store.RenameUndoing {
		if !was || now { // not back on disk
			return st.SetRenameState(r.ID, store.RenameDone)
		}
		finish, err := takeBack(st, coverDir, r)
		if err != nil {
			return err
		}
		return finish()
	}
	if was || !now { // it never happened
		return st.ForgetRename(r.ID)
	}
	log.Printf("moves: finishing %s -> %s, which was cut off", r.Was, r.Now)
	if r.IsFolder {
		plan, err := st.PlanFolderRename(r.Root, r.Was, r.Now, nil)
		if err != nil {
			return err
		}
		if err := st.FinishFolderRename(r.ID, false, plan); err != nil {
			return err
		}
		movePictures(coverDir, plan)
		return nil
	}
	c, err := comicRename(r, r.Was, r.Now, rootOf(filepath.Dir(r.Was)))
	if err != nil {
		return err
	}
	return finishComic(st, coverDir, c, r.Was, r.Now)
}
