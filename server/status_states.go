package server

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"runtime"
	"strings"
	"sync"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// statusState is one thing the web page tells: what is so, and the one thing to
// do next. Each is for someone who has never seen LCS before.
type statusState struct {
	Kind  string // "good", "busy" or "stop", for its color
	Title string
	Text  string
	Next  string
	Scan  bool // with a button that scans

	Scanned, Total int // while a scan runs
}

const thenScan = "then press Scan Again."

// statusStates is what the page says, the most important first. There is always
// one. Guests get none of the folders' names and nothing to repair.
func (s *Server) statusStates(r *http.Request) []statusState {
	count, tucked := 0, 0
	if s.Store != nil {
		count, _ = s.Store.SeriesCount()
		tucked, _ = s.Store.TuckedAnnuals()
	}
	if l := lentTo(r); l != nil || isGuest(r) {
		if l != nil {
			count = len(l.series)
		} else {
			count -= tucked
		}
		return []statusState{{
			Kind:  "good",
			Title: "These comics are shared with you",
			Text:  manySeries(count) + " to read.",
			Next:  "Get SpinRack on your iPad or iPhone, then add the address below.",
		}}
	}

	var snap admin.ScanSnapshot
	var dirs []string
	if s.Admin != nil {
		dirs = s.chosenDirs()
		if s.Admin.ScanState != nil {
			snap = s.Admin.ScanState.Snapshot()
		}
	}
	if snap.IsScanning {
		return []statusState{{
			Kind: "busy", Title: "LCS is reading your comics", Text: scanProgress(snap.Scanned, snap.Total),
			Next:    "Connect your iPad or iPhone below. You don't have to wait for this to end.",
			Scanned: snap.Scanned, Total: snap.Total,
		}}
	}

	var all []statusState
	if snap.LastScanError != "" {
		all = append(all, statusState{
			Kind: "stop", Title: "LCS couldn't finish looking through your comics",
			Text: snap.LastScanError, Next: "Press Scan Again once that is done.", Scan: true,
		})
	}
	told := func(dir string) bool { return strings.Contains(snap.LastScanError, dir) }
	away := map[string]bool{}
	for i, err := range s.foldersNow(dirs) {
		if err == nil || told(dirs[i]) {
			continue
		}
		away[dirs[i]] = true
		all = append(all, folderState(dirs[i], err))
	}
	for _, f := range snap.SkippedFolders {
		if away[f.Path] || told(f.Path) {
			continue
		}
		all = append(all, skippedState(f))
	}
	switch {
	case len(all) > 0:
	case s.Admin != nil && len(dirs) == 0:
		all = append(all, statusState{
			Kind: "stop", Title: "LCS doesn't know where your comics are",
			Text: "No comics folder is chosen yet.", Next: s.chooseFolder(),
		})
	case count == 0:
		next := "Put each series in a folder of its own in there, " + thenScan
		if inContainer() {
			next = "Check that Docker gives LCS the folder with your comics, with one folder for each series in it, " + thenScan
		}
		all = append(all, statusState{
			Kind: "stop", Title: "No comics found yet",
			Text: "LCS looked in " + strings.Join(dirs, ", ") + ". It lists CBZ, CBR, PDF and comic ePUB files.",
			Next: next, Scan: true,
		})
	default:
		text := manySeries(count) + "."
		if tucked > 0 {
			text = fmt.Sprintf("%s, %d of them annuals and specials shown inside others.", manySeries(count), tucked)
		}
		all = append(all, statusState{
			Kind: "good", Title: "Your comics are ready", Text: text,
			Next: "Connect your iPad or iPhone below.",
		})
	}
	return all
}

func manySeries(n int) string {
	if n == 1 {
		return "1 series"
	}
	return fmt.Sprintf("%d series", n)
}

// scanProgress has a twin in status_page.html.
func scanProgress(scanned, total int) string {
	if total == 0 {
		return "It has just begun."
	}
	return fmt.Sprintf("%d of %d series so far.", scanned, total)
}

func (s *Server) chooseFolder() string {
	switch {
	case s.AppKey != "":
		return "Open LCS on the Mac and choose Settings, then Folders, then Add Folder."
	case inContainer():
		return "Give LCS your comics folder as /comics in Docker's settings, then start it again."
	}
	return "Write your comics folder under comic_dirs in config.yaml, then start LCS again."
}

// foldersNow asks each folder whether it is there, all at once: one on a drive
// that hangs is given up on. In the quiet hours only what is known already counts,
// because asking wakes a drive.
func (s *Server) foldersNow(dirs []string) []error {
	errs := make([]error, len(dirs))
	quiet := s.quiet()
	var wg sync.WaitGroup
	for i, dir := range dirs {
		if store.RootOffline(dir) {
			errs[i] = errRootOffline
		} else if !quiet {
			wg.Go(func() { errs[i] = folderAnswers(dir) })
		}
	}
	wg.Wait()
	return errs
}

// folderState is a comics folder that can't be used right now.
func folderState(dir string, err error) statusState {
	if errors.Is(err, fs.ErrPermission) {
		return skippedState(skippedFolder(dir, err))
	}
	next := "Connect that drive or share, " + thenScan
	if inContainer() {
		next = "Connect it on the computer that runs Docker, start LCS's container again, " + thenScan
	}
	return statusState{
		Kind: "stop", Title: "A comics folder isn't there right now",
		Text: dir + " is on a drive or network share that isn't connected, or it was moved. Its comics stay in your library.",
		Next: next, Scan: true,
	}
}

// skippedState is a folder the last scan couldn't read. Its text is for a Mac;
// elsewhere there is no Finder.
func skippedState(f admin.SkippedFolder) statusState {
	st := statusState{
		Kind: "stop", Title: "LCS couldn't read a folder", Scan: true,
		Text: f.Path + " was left out of the last scan. Its comics stay in your library.",
		Next: f.Text,
	}
	if runtime.GOOS != "darwin" {
		switch f.Code {
		case noAccess:
			st.Next = "Give the user that runs LCS permission to read it, " + thenScan
		case unreadable:
			st.Next = "Look at the folder on its drive for damage, " + thenScan
		}
	}
	return st
}
