package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/store"
)

// Why a file or a folder isn't in the library, besides what can be wrong with
// the comic itself (problems.go). The codes are part of the API: see
// docs/CONFIG.md, "Why a comic isn't in the library".
const (
	whyListed      = "listed"
	whyOutside     = "outside"
	whyHidden      = "hidden"
	whyBin         = "bin"
	whyIgnored     = "ignored" // someone put an .lcsignore in the folder
	whyInCloud     = "in_cloud"
	whyUnfinished  = "unfinished"
	whyPacked      = "packed"   // a 7z or tar by its own name
	whyNoComic     = "no_comic" // an archive with no comic in it
	whyPiece       = "piece"    // of a RAR that was cut up
	whyDocument    = "document" // a PDF that is no comic
	whyPicture     = "picture"  // a page, not a comic
	whyEbook       = "ebook"
	whyAlias       = "alias" // from the Finder
	whyWrongKind   = "wrong_kind"
	whyNovel       = "novel"
	whyBetterCopy  = "better_copy" // the same comic in a better kind of file, beside it
	whySameIssue   = "same_issue"
	whySameFile    = "same_file"
	whyExactCopy   = "exact_copy"
	whyOtherRun    = "other_run"
	whyCopying     = "copying"
	whyScanning    = "scanning"
	whyNotScanned  = "not_scanned"
	whyEmptyFolder = "empty_folder"

	whyHiddenSeries = "hidden_series" // the user hid it
)

// notListed is the answer to "why isn't this in the library?".
type notListed struct {
	Path string `json:"path"`
	// Listed: it is in the library, in the series named. Text then says what is
	// wrong with it, if anything.
	Listed   bool   `json:"listed"`
	Code     string `json:"code"`
	Text     string `json:"text"`
	SeriesID string `json:"series_id,omitempty"`
	ComicID  string `json:"comic_id,omitempty"` // when it is in the library
	Series   string `json:"series,omitempty"`
	Instead  string `json:"instead,omitempty"` // the file that is listed for it
}

const comicKinds = "LCS lists CBZ, CBR, CB7, CBT, ZIP, RAR and PDF files, and ePUBs whose pages are pictures."

// kindOf says what a file that isn't a comic by its name is.
func kindOf(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".crdownload", ".download", ".part", ".partial", ".tmp", ".opdownload", ".!ut", ".aria2":
		return whyUnfinished
	case ".7z", ".tar":
		return whyPacked
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif", ".heic", ".tif", ".tiff", ".bmp":
		return whyPicture
	case ".mobi", ".azw", ".azw3", ".kfx", ".prc", ".lit", ".fb2", ".djvu":
		return whyEbook
	}
	return whyWrongKind
}

// comicEnding is what a plain archive should be called to be a comic.
func comicEnding(name string) string {
	if strings.EqualFold(filepath.Ext(name), ".tar") {
		return ".cbt"
	}
	return ".cb7"
}

func wrongKindText(kind, name string) string {
	switch kind {
	case whyUnfinished:
		return "This download isn't finished. Let it finish, then scan again."
	case whyPacked:
		return fmt.Sprintf("LCS goes by the end of the name. If there are comic pages in this file, rename it to end in %s and scan again.", comicEnding(name))
	case whyPicture:
		return "This is a single picture. Put the pages of a comic in a ZIP file, rename that to end in .cbz and scan again."
	case whyEbook:
		return "LCS can't open this kind of e-book. " + comicKinds
	}
	return "This isn't a kind of file LCS knows as a comic. " + comicKinds
}

// inLibrary returns path as the library has it, and the library folder it is in.
// Someone can come by another way, such as a linked folder.
func inLibrary(path string) (at, root string, ok bool) {
	at = filepath.Clean(path)
	if root, ok := store.RootOf(at); ok {
		return at, root, true
	}
	real, err := filepath.EvalSymlinks(at)
	if err != nil {
		return at, "", false
	}
	for _, root := range store.LibraryRoots() {
		if store.RootOffline(root) {
			continue
		}
		if r, err := filepath.EvalSymlinks(root); err == nil && inside(real, r) {
			if rel, err := filepath.Rel(r, real); err == nil && filepath.IsLocal(rel) {
				return filepath.Join(root, rel), root, true
			}
		}
	}
	return at, "", false
}

// whyNotListed says why the file or folder at path isn't in the library, or
// where in it it is. It changes nothing, and tells nothing of a file outside the
// library folders.
func (s *Server) whyNotListed(ctx context.Context, path string) (notListed, error) {
	path, root, ok := inLibrary(path)
	because := func(code, text string) (notListed, error) {
		return notListed{Path: path, Code: code, Text: text}, nil
	}
	if !ok {
		return because(whyOutside, "This isn't in one of your comics folders. Move it into one, or add the folder it is in to LCS.")
	}
	if s.away(path) {
		return because(driveAway, "The drive this is on isn't connected. Connect it, then scan again.")
	}
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return because(missing, "There is nothing here any more. It was moved, renamed or deleted.")
	case errors.Is(err, fs.ErrPermission):
		return because(noAccess, folderText(noAccess, err))
	case err != nil:
		return notListed{}, err
	}
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." {
		parts := strings.Split(rel, string(filepath.Separator))
		for i, name := range parts {
			last := i == len(parts)-1
			if last && !fi.IsDir() {
				if strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".icloud") {
					return because(whyInCloud, whyInCloudText("This file is", path))
				}
				if strings.HasPrefix(name, ".") {
					return because(whyHidden, "Its name starts with a dot, which hides a file. Rename it, then scan again.")
				}
			} else if strings.HasPrefix(name, ".") {
				return because(whyHidden, fmt.Sprintf("The folder %s is hidden, because its name starts with a dot. LCS doesn't look into those.", name))
			} else if leftOutFolder(name) {
				return because(whyBin, fmt.Sprintf("The folder %s belongs to your drive or its trash, so LCS doesn't look into it. Move the comic to another folder.", name))
			}
		}
	}
	if by := leftOutBy(root, path); by != "" {
		return because(whyIgnored, fmt.Sprintf("There is a file named %s in the folder %s, which tells LCS to leave that folder out. Delete that file, then scan again.", filepath.Base(by), filepath.Base(filepath.Dir(by))))
	}
	if fi.IsDir() {
		return s.whyFolderNotListed(ctx, path, root)
	}
	return s.whyComicNotListed(path, root)
}

func (s *Server) whyComicNotListed(path, root string) (notListed, error) {
	dir, name := filepath.Dir(path), filepath.Base(path)
	id := comicFile{root: root, dir: dir, name: name}.id()
	out := notListed{Path: path}
	seriesID, err := s.Store.SeriesIDForComic(id)
	if err == nil {
		out.Listed, out.Code, out.SeriesID, out.ComicID = true, whyListed, seriesID, id
		out.Series = s.shownName(seriesID)
		out.Text = fmt.Sprintf("This is in the library, in %s.", out.Series)
		hidden, err := s.Store.HiddenSeriesIDs()
		if err != nil {
			return out, err
		}
		if hidden[seriesID] {
			out.Listed, out.Code = false, whyHiddenSeries
			out.Text = fmt.Sprintf("This is in %s, a series you hid. Show it again under Hidden, in the sidebar of LCS.", out.Series)
			return out, nil
		}
		_, problem, err := s.Store.FileRead(id)
		if incloud.Only(path) {
			problem, err = whyInCloud, nil // now, whatever a scan found
		}
		if err == nil && problem != "" {
			out.Code = problem
			out.Text = fmt.Sprintf("This is in the library, in %s, but it can't be opened. %s", out.Series, problemText(problem, path))
			if problem == whyInCloud {
				out.Text = fmt.Sprintf("This is in the library, in %s. %s", out.Series, whyInCloudText("Its file is", path))
			}
			if problem == archive.Incomplete {
				out.Text = fmt.Sprintf("This is in the library, in %s. %s", out.Series, problemText(problem, path))
			}
		}
		return out, nil
	}
	because := func(code, text string) (notListed, error) {
		out.Code, out.Text = code, text
		return out, nil
	}
	if !isComicName(name) {
		if maybeAlias(name) && isAlias(path) {
			return because(whyAlias, s.aliasText(path))
		}
		kind := kindOf(name)
		return because(kind, wrongKindText(kind, name))
	}
	if mustLookInto(name) && incloud.Only(path) {
		return because(whyInCloud, whyInCloudText("This file is", path))
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return because(noAccess, "LCS isn't allowed to read this file. Give yourself permission to read it, then scan again.")
		}
		return out, err
	}
	f.Close()
	if archive.IsEPUB(name) {
		switch err := archive.CheckEPUB(path); {
		case errors.Is(err, archive.ErrEPUBLocked):
			return because(archive.Locked, problemText(archive.Locked, path))
		case errors.Is(err, archive.ErrEPUBText):
			return because(whyNovel, "This is a book of text. LCS lists only ePUBs whose pages are pictures.")
		case errors.Is(err, archive.ErrEPUB):
			return because(archive.Unsupported, "LCS can't show this ePUB: it found no comic pages in it.")
		}
	}
	fi, err := os.Stat(path)
	if err != nil {
		return out, err
	}
	looks, err := s.Store.FileLooks()
	if err != nil {
		return out, err
	}
	look, looked := looks[path] // what the last scan found inside
	looked = looked && look.Stamp == stampOf(fi)
	if other := s.listedBeside(root, dir, name); other != "" && (looked || comicRank(name) < archiveRank) {
		out.Instead = filepath.Join(dir, other)
		return because(whyBetterCopy, fmt.Sprintf("The same comic is beside it as %s, and LCS lists that one.", other))
	}
	switch {
	case archive.IsRARPart(name):
		return because(whyPiece, "This is one piece of a RAR that was cut up. Unpack the pieces together, put the pages in one ZIP file and scan again.")
	case looked && look.LeftOut && archive.IsPDF(name) && !listAllPDFs:
		return because(whyDocument, "The pages of this PDF are text, like those of a bill or a manual, so LCS doesn't list it. To list every PDF, set list_all_pdfs to true in config.yaml.")
	case looked && look.LeftOut && !archive.IsPDF(name):
		return because(whyNoComic, "LCS looked into this file, and it doesn't hold the pages of one comic. If there are comics in it, unpack it and scan again.")
	case looked && look.Pages < 0 && packedExts[strings.ToLower(filepath.Ext(name))]:
		return because(archive.Damaged, "This file can't be read, so LCS can't tell whether it is a comic. Replace it with a good copy.")
	}
	left, err := s.Store.ListLeftOut()
	if err != nil {
		return out, err
	}
	for _, l := range left {
		if l.Path != path && !inside(dir, l.Path) {
			continue
		}
		if _, err := os.Stat(l.Instead); err != nil {
			continue // not any more
		}
		out.Instead = l.Instead
		return because(l.Why, leftOutText(l))
	}
	if s.Admin != nil && s.Admin.ScanState != nil && s.Admin.ScanState.IsScanning() {
		return because(whyScanning, "LCS is looking through your comics folders now. Look again when it is done.")
	}
	if !allThere(path) {
		return because(whyCopying, "This comic isn't complete yet. If it is still being copied, LCS lists it by itself soon after. If not, replace it with a complete copy.")
	}
	return because(whyNotScanned, "LCS hasn't listed this comic yet. Scan again, and it should appear.")
}

// listedBeside is the listed file in dir that is the same comic as name in a
// better kind of file.
func (s *Server) listedBeside(root, dir, name string) string {
	files, _, err := listFiles(dir)
	if err != nil {
		return ""
	}
	for _, f := range files {
		if comicStem(f) == comicStem(name) && comicRank(f) > comicRank(name) && s.Store.ComicExists(comicFile{root: root, dir: dir, name: f}.id()) {
			return f
		}
	}
	return ""
}

func leftOutText(l store.LeftOut) string {
	switch l.Why {
	case whyExactCopy:
		return fmt.Sprintf("This is an exact copy of %s, and LCS lists the comic once. You can delete this copy.", l.Instead)
	case whySameFile:
		return fmt.Sprintf("There are two files with this name and size, and LCS lists the other one: %s.", l.Instead)
	case whyOtherRun:
		return fmt.Sprintf("Its folder has the same name as %s, which is another run of the series, so LCS can't tell the two apart. Add the year to the folder's name, then scan again.", l.Instead)
	}
	return fmt.Sprintf("LCS lists the same issue from another file: %s.", l.Instead)
}

// shownName is the name of the series that seriesID is shown in.
func (s *Server) shownName(seriesID string) string {
	if in, err := s.Store.AnnualParents(); err == nil && in[seriesID] != "" {
		seriesID = in[seriesID]
	}
	sr, err := s.Store.GetSeries(seriesID)
	if err != nil {
		return "a series"
	}
	return sr.Name
}

// A folder is looked through until it is clear what is in it.
const (
	whyFolderFiles = 20000
	whyFolderTime  = 8 * time.Second
)

// whyFolderNotListed says why no comic of the folder dir is listed, by what is in it.
func (s *Server) whyFolderNotListed(ctx context.Context, dir, root string) (notListed, error) {
	out := notListed{Path: dir}
	because := func(code, text string) (notListed, error) {
		out.Code, out.Text = code, text
		return out, nil
	}
	n, hidden, err := s.listedIn(dir)
	if err != nil {
		return out, err
	}
	if n == 0 && hidden > 0 {
		return because(whyHiddenSeries, fmt.Sprintf("%s here, in series you hid. Show them again under Hidden, in the sidebar of LCS.", isAre(hidden, "comic")))
	}
	if n > 0 {
		out.Listed = true
		return because(whyListed, fmt.Sprintf("LCS lists %s from this folder.", counted(n, "comic")))
	}
	if _, err := readComicDir(dir); err != nil {
		return because(folderProblem(err), folderText(folderProblem(err), err))
	}
	ctx, cancel := context.WithTimeout(ctx, whyFolderTime)
	defer cancel()
	count, example := map[string]int{}, map[string]string{}
	files := 0
	var unread error
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil || files >= whyFolderFiles {
			return fs.SkipAll
		}
		if err != nil {
			unread = err
			return fs.SkipDir
		}
		name := d.Name()
		if d.IsDir() {
			if path != dir && leftOutFolder(name) {
				count[whyHidden]++
				return fs.SkipDir
			}
			if path != dir && leftOutBy(path, path) != "" {
				count[whyIgnored]++
				return fs.SkipDir
			}
			return nil
		}
		kind := ""
		switch {
		case strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".icloud"):
			kind = whyInCloud
		case strings.HasPrefix(name, "."):
			return nil // .DS_Store and the like
		case isComicName(name):
			kind = "comic"
		default:
			kind = kindOf(name)
		}
		files++
		if count[kind]++; example[kind] == "" {
			example[kind] = path
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	switch {
	case count["comic"] > 0:
		one, err := s.whyComicNotListed(example["comic"], root)
		if err != nil {
			return out, err
		}
		if one.Code == whyNotScanned || one.Code == whyScanning {
			return because(one.Code, strings.Replace(one.Text, "this comic", "the comics in this folder", 1))
		}
		out.Instead = one.Instead
		return because(one.Code, fmt.Sprintf("None of the files here is listed. For %s: %s", filepath.Base(one.Path), one.Text))
	case count[whyInCloud] > 0:
		return because(whyInCloud, whyInCloudText("The files here are", dir))
	case unread != nil:
		return because(folderProblem(unread), "LCS couldn't look into every folder in here. "+folderText(folderProblem(unread), unread))
	case count[whyPacked] > 0:
		name := filepath.Base(example[whyPacked])
		return because(whyPacked, fmt.Sprintf("LCS goes by the end of a name, and there are %s here, such as %s. Rename the ones that hold comics to end in %s and scan again.",
			counted(count[whyPacked], "7Z or TAR file"), name, comicEnding(name)))
	case count[whyUnfinished] > 0:
		return because(whyUnfinished, "The downloads here aren't finished. Let them finish, then scan again.")
	case count[whyPicture] > 0 && count[whyPicture] >= count[whyWrongKind]+count[whyEbook]:
		return because(whyPicture, "There are loose pictures here and no comics. Put the pages of each comic in a ZIP file, rename that to end in .cbz and scan again.")
	case count[whyEbook] > 0:
		return because(whyEbook, "The e-books here are of a kind LCS can't open. "+comicKinds)
	case files > 0:
		return because(whyWrongKind, fmt.Sprintf("There are no comics here, only other files, such as %s. %s", filepath.Base(example[whyWrongKind]), comicKinds))
	case count[whyIgnored] > 0:
		return because(whyIgnored, "The folders here have a file named .lcsignore in them, which tells LCS to leave them out. Delete that file, then scan again.")
	case count[whyHidden] > 0:
		return because(whyHidden, "There are only hidden folders here, and LCS doesn't look into those.")
	}
	return because(whyEmptyFolder, "This folder is empty. Put comics in it, then scan again.")
}

func whyInCloudText(what, path string) string {
	return fmt.Sprintf("%s only in %s. Right-click it in Finder and choose Download Now or Keep Downloaded, then scan again.", what, incloud.Name(path))
}

func counted(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func isAre(n int, what string) string {
	if n == 1 {
		return "There is 1 " + what
	}
	return "There are " + counted(n, what)
}

// listedIn counts the comics in the library that are in dir, those of hidden series
// apart.
func (s *Server) listedIn(dir string) (n, hidden int, err error) {
	hides, err := s.Store.HiddenSeriesIDs()
	if err != nil {
		return 0, 0, err
	}
	all, err := s.Store.ListSeries()
	if err != nil {
		return 0, 0, err
	}
	issues, err := s.Store.ListIssueFiles()
	if err != nil {
		return 0, 0, err
	}
	for _, sr := range all {
		for _, iss := range issues[sr.ID] {
			if inside(store.IssueDir(sr.FolderPath, iss.ID, iss.Filename, iss.Root), dir) {
				if hides[sr.ID] {
					hidden++
				} else {
					n++
				}
			}
		}
	}
	return n, hidden, nil
}

// HandleWhyNotListed serves GET /library/why?path=: see whyNotListed.
func (s *Server) HandleWhyNotListed(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if !filepath.IsAbs(path) {
		writeJSONError(w, http.StatusBadRequest, "path must be the full path of a file or folder")
		return
	}
	why, err := s.whyNotListed(r.Context(), path)
	if err != nil {
		log.Printf("why isn't %s listed: %v", path, err)
		writeInternalError(w, err)
		return
	}
	writeJSON(w, why)
}
