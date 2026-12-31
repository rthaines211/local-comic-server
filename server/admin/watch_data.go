package admin

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/match"
	"github.com/rthaines211/gutter-server/store"
)

// lateData is what came after the start: Match and DataFile are how things were then.
type lateData struct {
	match atomic.Pointer[match.Runner]
	file  atomic.Pointer[DataFile]
}

// matcher matches with the matching data file, nil without one. Once there is one it
// stays, also while its file is away.
func (a *Admin) matcher() *match.Runner {
	if a.Match != nil {
		return a.Match
	}
	return a.late.match.Load()
}

// MatchesFromFile is whether a matching data file is in use.
func (a *Admin) MatchesFromFile() bool { return a.matcher() != nil }

func (a *Admin) dataFile() DataFile {
	if d := a.late.file.Load(); d != nil {
		return *d
	}
	return a.DataFile
}

// ShareMatches has a ComicVine key and a matching data file tell one story: what w finds
// is the series' match too, unless the file has another idea.
func (a *Admin) ShareMatches(w *enrichment.Worker) {
	w.Rival = func(seriesID string, volumeID int) bool {
		if a.matcher() == nil {
			return false
		}
		m, err := a.Store.GetSeriesMatch(seriesID)
		return err == nil && m.VolumeID != "" && m.VolumeID != strconv.Itoa(volumeID) &&
			(m.Source == store.SourceComicVine || m.Method == match.MethodHumanVolume)
	}
	w.FromFile = a.MatchesFromFile
	w.Found = func(string) {
		m := a.matcher()
		if m == nil {
			return
		}
		// Not at once: w is still saving, and a person who waits for that may keep the
		// matcher waiting.
		go func() {
			err := m.Alone(context.Background(), func(context.Context) error {
				return a.Store.TakeOverVineMatches(time.Now().UnixMilli())
			})
			if err != nil {
				log.Printf("match: %v", err)
			}
		}()
	}
}

// DataOpener opens the matching data file. Open is for the first time, and Reopen for
// another file at its path, or the same one once its drive is back.
type DataOpener struct {
	Open   func() (*match.Runner, error)
	Reopen func() error
}

// lookAtData is how often LCS looks whether the matching data file is another one.
const lookAtData = 10 * time.Second

// WatchDataFile takes up a matching data file that is replaced, or whose drive comes
// back, without a restart.
func (a *Admin) WatchDataFile(o DataOpener) {
	if a.DataFile.Path == "" {
		return
	}
	go func() {
		w := dataWatch{a: a, open: o}
		for range time.Tick(lookAtData) {
			w.look()
		}
	}()
}

type dataWatch struct {
	a    *Admin
	open DataOpener
	seen string // the stamp at the last look
	away bool
}

func (w *dataWatch) look() {
	now := w.a.dataFile()
	stamp, err := stampOf(now.Path)
	if err != nil {
		w.seen = ""
		if errors.Is(err, fs.ErrNotExist) && !w.away {
			w.away = true
			if now.Problem != "missing" {
				log.Printf("match: %s is gone", now.Path)
			}
			w.a.late.file.Store(&DataFile{Path: now.Path, Problem: "missing", stamp: now.stamp})
		}
		return
	}
	if !w.away && now.Problem == "" && stamp == now.stamp {
		return
	}
	if stamp != w.seen {
		w.seen = stamp // it may still be being copied
		return
	}
	if w.a.matcher() != nil {
		err = w.open.Reopen()
	} else {
		var m *match.Runner
		if m, err = w.open.Open(); err == nil {
			w.a.late.match.Store(m)
		}
	}
	d := DataFileFrom(now.Path, err)
	w.away = false
	if err != nil && (d.Problem != now.Problem || stamp != now.stamp) {
		log.Printf("match: opening %s: %v", now.Path, err)
	}
	w.a.late.file.Store(&d)
	if err != nil {
		return
	}
	log.Printf("match: %s is in use now", now.Path)
	if m := w.a.matcher(); m != nil {
		m.DataChanged()
	}
	w.a.againMu.Lock()
	kick := w.a.keepKick
	w.a.againMu.Unlock()
	if kick != nil {
		kick()
	}
}
