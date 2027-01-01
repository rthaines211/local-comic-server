package admin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/rthaines211/gutter-server/match"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/store"
)

// DataFile is the matching data file someone chose.
type DataFile struct {
	Path string `json:"path"` // "" when none is chosen
	// Problem is why it can't be used: "missing", "no_access", "not_data" (another
	// kind of file), "damaged", "unreadable" or "key_first"; "" when it's in use.
	Problem string `json:"problem,omitempty"`
	stamp   string // changes when the file does
}

// ErrKeyFirst is for the Grand Comics Database beside a ComicVine key: the key's answers say
// more, and a series has one source.
var ErrKeyFirst = errors.New("the ComicVine key is used instead of the Grand Comics Database")

// DataFileFrom is the file at path, and why it couldn't be opened if err says so.
func DataFileFrom(path string, err error) DataFile {
	d := DataFile{Path: path}
	switch {
	case path == "" || err == nil:
	case errors.Is(err, ErrKeyFirst):
		d.Problem = "key_first"
	case errors.Is(err, localcv.ErrMissing):
		d.Problem = "missing"
	case errors.Is(err, localcv.ErrNotData):
		d.Problem = "not_data"
	case errors.Is(err, localcv.ErrDamaged):
		d.Problem = "damaged"
	case errors.Is(err, fs.ErrPermission):
		d.Problem = "no_access"
	default:
		d.Problem = "unreadable"
	}
	d.stamp, _ = stampOf(path)
	return d
}

func stampOf(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s|%d|%d", path, fi.Size(), fi.ModTime().UnixMilli()), nil
}

// sentence says the problem to a person.
func (d DataFile) sentence() string {
	name := filepath.Base(d.Path)
	switch d.Problem {
	case "missing":
		return fmt.Sprintf("The matching data file %q isn't where it was. If it's on a drive, connect the drive, or choose the file again.", name)
	case "no_access":
		return fmt.Sprintf("LCS isn't allowed to read the matching data file %q. Choose it again.", name)
	case "not_data":
		return fmt.Sprintf("%q isn't a matching data file. Choose another file.", name)
	case "key_first":
		return fmt.Sprintf("LCS looks your comics up with your ComicVine key, so it doesn't use %q. To match with the file instead, remove the key.", name)
	case "damaged":
		return fmt.Sprintf("The matching data file %q is damaged. Choose another copy.", name)
	}
	return fmt.Sprintf("LCS can't read the matching data file %q. Choose it again.", name)
}

func (a *Admin) apiMatchData(w http.ResponseWriter, r *http.Request) {
	out := struct {
		DataFile
		Text string `json:"text,omitempty"`
	}{DataFile: a.dataFile()}
	if out.Problem != "" {
		out.Text = out.sentence()
	}
	apiJSON(w, out)
}

// matchRetry is when a match run that had to give way is tried again.
const matchRetry = 5 * time.Minute

// StartKeepMatched matches the library with the matching data file by itself: all
// of it once with a new file, and after that what scans find. It only makes
// guesses, for a person to accept, and fills in series that are matched: no file
// is renamed, moved or organized, which only the pipeline does. busy says whether
// comics are still being scanned or read. The kick it returns is for after a scan.
func (a *Admin) StartKeepMatched(busy func() bool) (kick func()) {
	wake := make(chan struct{}, 1)
	kick = func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	a.againMu.Lock()
	a.keepKick = kick
	a.againMu.Unlock()
	go func() {
		for range wake {
			for busy() {
				time.Sleep(time.Second)
			}
			if err := a.keepMatched(context.Background()); err != nil {
				log.Printf("match: %v", err)
				time.AfterFunc(matchRetry, kick)
			}
		}
	}()
	kick()
	return kick
}

// MatchAgain has a series matched with the matching data file once more, after
// someone typed its name or its year.
func (a *Admin) MatchAgain(seriesID string) {
	a.againMu.Lock()
	kick := a.keepKick
	if kick != nil {
		if a.again == nil {
			a.again = map[string]bool{}
		}
		a.again[seriesID] = true
	}
	a.againMu.Unlock()
	if kick != nil {
		kick()
	}
}

// takeAgain is what MatchAgain named since the last time.
func (a *Admin) takeAgain() map[string]bool {
	a.againMu.Lock()
	defer a.againMu.Unlock()
	again := a.again
	a.again = nil
	return again
}

var errBusy = errors.New("other work on the library is going on; trying again later")

func (a *Admin) keepMatched(ctx context.Context) (err error) {
	if a.matcher() == nil {
		return nil // WatchDataFile wakes it when there is a file
	}
	file := a.dataFile()
	again := a.takeAgain()
	defer func() {
		if err == nil {
			return
		}
		a.againMu.Lock() // they are still to do
		defer a.againMu.Unlock()
		if a.again == nil {
			a.again = map[string]bool{}
		}
		for id := range again {
			a.again[id] = true
		}
	}()
	with, last, err := a.Store.MatchedWith()
	if err != nil {
		return err
	}
	started := time.Now().UnixMilli()
	newFile := with != file.stamp
	changed, err := a.Store.ListChangedSince(last)
	if err != nil {
		return err
	}
	if err := a.Store.TakeOverVineMatches(started); err != nil {
		return err
	}
	all, err := a.Store.ListSeries()
	if err != nil {
		return err
	}
	todo := map[string]bool{}
	until := started
	for _, s := range all {
		m, err := a.Store.GetSeriesMatch(s.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		at, isChanged := changed[s.ID]
		if !newFile && !isChanged && !again[s.ID] && m != nil {
			continue
		}
		if store.FolderOffline(s.FolderPath) {
			if isChanged {
				until = min(until, at) // it's still to do when its drive is back
			}
			continue
		}
		theirs, err := a.guessIsTheirs(m)
		if err != nil {
			return err
		}
		if !theirs {
			todo[s.ID] = true
		}
	}
	if len(todo) > 0 {
		if err := a.matchThese(ctx, todo); err != nil {
			return err
		}
	}
	if err := a.Store.SetMatchedWith(file.stamp, until); err != nil {
		return err
	}
	if err := a.applyOnceMore("whole series from the data file", nil); err != nil {
		return err
	}
	if a.Vine == nil { // a key can still come
		return nil
	}
	return a.applyOnceMore("issues newer than the data file", func(seriesID string) (bool, error) {
		bare, err := a.Store.MatchedWithoutDetails(seriesID)
		return len(bare) > 0, err
	})
}

// applyOnceMore gives series matched by an older version what it didn't take from
// the data file or from ComicVine: job is what, and only, unless it's nil, which
// series lack it. It writes to no comic.
func (a *Admin) applyOnceMore(job string, only func(seriesID string) (bool, error)) error {
	if done, err := a.Store.Done(job); err != nil || done {
		return err
	}
	if !a.canStartMatchRun() {
		return errBusy
	}
	defer a.matchRunning.Store(false)
	all, err := a.Store.ListSeries()
	if err != nil {
		return err
	}
	for _, s := range all {
		m, err := a.Store.GetSeriesMatch(s.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if m.State != store.MatchStateConfirmed || m.DontMatch || m.VolumeID == "" || m.Source != store.SourceComicVine {
			continue
		}
		if only != nil {
			if lacks, err := only(s.ID); err != nil {
				return err
			} else if !lacks {
				continue
			}
		}
		if err := a.matcher().Apply(s.ID); err != nil {
			return err
		}
		if err := a.Store.TouchSeries(s.ID); err != nil {
			return err
		}
	}
	return a.Store.MarkDone(job)
}

func (a *Admin) matchThese(ctx context.Context, todo map[string]bool) error {
	if !waitFor(ctx, a.canStartMatchRun, pipelineGateWait) {
		return errBusy
	}
	log.Printf("match: %d series with %s", len(todo), a.dataFile().Path)
	a.Events.Publish("match.started", map[string]any{})
	// Not capped like a run someone starts: a first pass over a large library on a
	// slow share takes its time, and would start anew each time it was cut off.
	step := a.countMatching(todo)
	defer a.matching.Store(nil)
	res, err := a.matcher().RunSome(ctx, func(s *store.Series, m *store.SeriesMatch) bool {
		step(s.ID)
		theirs, err := a.guessIsTheirs(m)
		return todo[s.ID] && !theirs && err == nil
	})
	a.queueWriteback(res.Filled)
	a.matchRunning.Store(false)
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	a.Events.Publish("match.finished", map[string]string{"error": msg})
	return err
}

// guessIsTheirs is whether a person had a hand in a match that isn't confirmed:
// they chose its volume or tied one of its comics. Matching it anew would undo that.
func (a *Admin) guessIsTheirs(m *store.SeriesMatch) (bool, error) {
	if m == nil || m.State == store.MatchStateConfirmed {
		return false, nil
	}
	if m.DontMatch || m.Method == match.MethodHumanVolume {
		return true, nil
	}
	issues, err := a.Store.ListIssueMatchesForSeries(m.SeriesID)
	if err != nil {
		return false, err
	}
	for _, i := range issues {
		if i.Method == match.MethodHumanRepin {
			return true, nil
		}
	}
	return false, nil
}
