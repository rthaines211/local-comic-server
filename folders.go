package main

import (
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
			if !slices.Contains(dirs, m.To) || slices.Contains(off, m.To) || slices.Contains(dirs, m.From) {
				continue
			}
			if err := db.MoveLibraryFolder(m.From, m.To); err != nil {
				log.Printf("comics folders: %s is %s now: %v", m.From, m.To, err) // the scan finds its comics
			}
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
