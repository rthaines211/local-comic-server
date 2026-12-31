package main

import (
	"encoding/json"
	"errors"
	"log"
	"slices"
	"sync"

	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/macbridge"
	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// openBookmark is a var for tests, which don't run on a Mac.
var openBookmark = macbridge.Open

func sameFolders(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// moveFolder has the library follow a comics folder that was renamed or moved.
func moveFolder(db *store.Store, from, to string, dirs, off []string) {
	if !slices.Contains(dirs, to) || slices.Contains(off, to) || slices.Contains(dirs, from) {
		return
	}
	if err := db.MoveLibraryFolder(from, to); err != nil {
		log.Printf("comics folders: %s is %s now: %v", from, to, err) // the scan finds its comics
	}
}

// movedBefore does so for what the Mac app saw while no server ran: LCS_MOVED is
// {"where it was": "where it is"}.
func movedBefore(db *store.Store, env string, dirs, off []string) {
	if env == "" {
		return
	}
	var moved map[string]string
	if err := json.Unmarshal([]byte(env), &moved); err != nil {
		log.Printf("LCS_MOVED: %v", err)
	}
	for from, to := range moved {
		moveFolder(db, from, to, dirs, off)
	}
}

// useFolders serves the comics folders in c from now on, as a restart with them
// would. Nothing changes when it returns an error. scans is held by every scan,
// and scan begins one.
func useFolders(c server.FolderChange, cfg *config.Config, db *store.Store, adm *admin.Admin, scans *sync.Mutex, scan func()) error {
	dirs, off, err := launchDirs(c.Bookmarks, c.Offline, openBookmark)
	if err != nil {
		return err
	}
	if len(dirs) == 0 {
		return errors.New("there are no folders in it")
	}
	was := cfg.Snapshot()
	stopped, err := server.BetweenScans(scans, func() error {
		// Nor while comics are being renamed or details written into them: those
		// go by the folders they began with too.
		if !adm.BeginRename() {
			return server.ErrFoldersBusy
		}
		defer adm.EndRename()
		for _, m := range c.Moved {
			moveFolder(db, m.From, m.To, dirs, off)
		}
		store.SetOfflineRoots(off)
		cfg.UseComicDirs(dirs)
		return adm.FoldersChanged()
	})
	if stopped || err == nil && (was.ScanInterval != "off" || !sameFolders(was.ComicDirs, dirs)) {
		go scan() // also after a refusal, which can have stopped one
	}
	if err != nil {
		return err
	}
	go server.RecordRootDevices(db, dirs)
	log.Printf("serving comics from: %v, offline: %v", dirs, off)
	return nil
}
