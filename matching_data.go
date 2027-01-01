package main

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/arcsync"
	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/creators"
	"github.com/rthaines211/gutter-server/match"
	"github.com/rthaines211/gutter-server/match/gcd"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/metron"
	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// matchingData is the matching data file and all that reads it.
type matchingData struct {
	cfg    *config.Config
	db     *store.Store
	srv    *server.Server
	vine   *comicvine.Client
	metron *metron.Client       // nil without an account
	arcs   *arcsync.CVRebuilder // works without the file too

	mu     sync.Mutex
	cv     *localcv.DB
	gcd    *gcd.DB // only when it is all there is
	index  *creators.Index
	closed []func() // what to do at the end, the last first
}

func (d *matchingData) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := len(d.closed) - 1; i >= 0; i-- {
		d.closed[i]()
	}
}

// path is the file to match with, "" when none is chosen: a ComicVine file, or the Grand
// Comics Database's, in either setting.
func (d *matchingData) path() string {
	if d.cfg.LocalCVDBPath != "" {
		return d.cfg.LocalCVDBPath
	}
	return d.cfg.GCDDBPath
}

// open opens the file and starts what works with it.
func (d *matchingData) open() (*match.Runner, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cvDB, err := localcv.Open(d.path())
	if errors.Is(err, localcv.ErrNotData) {
		if r, gerr := d.openGCDAlone(); !errors.Is(gerr, localcv.ErrNotData) {
			return r, gerr
		}
	}
	if err != nil {
		return nil, err
	}
	d.cv = cvDB
	d.closed = append(d.closed, func() { cvDB.Close() })
	d.openIndex()

	// Stopped before the file closes, and it reads no more of it once it is.
	d.arcs.SetData(cvDB)
	d.arcs.Start()
	d.closed = append(d.closed, d.arcs.Stop)
	log.Printf("arcsync: comicvine arc rebuilder started")

	runner := match.NewRunner(d.db, cvDB, d.cfg.Snapshot().ComicDirs, func() int64 { return time.Now().UnixMilli() })
	if d.vine != nil {
		runner.SetLive(d.vine)
		log.Printf("match: enabled (%s) with live ComicVine fill", d.cfg.LocalCVDBPath)
	} else {
		log.Printf("match: enabled (%s), live fill off (no comicvine_api_key)", d.cfg.LocalCVDBPath)
	}

	if d.metron != nil {
		runner.SetMetron(d.metron)
	}

	if d.cfg.GCDDBPath != "" {
		gcdDB, err := gcd.Open(d.cfg.GCDDBPath)
		if err != nil {
			log.Printf("gcd: disabled (opening %s: %v)", d.cfg.GCDDBPath, err)
		} else {
			d.closed = append(d.closed, func() { gcdDB.Close() })
			runner.SetGCD(gcdDB)
			log.Printf("gcd: fallback enabled (%s)", d.cfg.GCDDBPath)
		}
	} else {
		log.Printf("gcd: disabled (gcd_db_path not set)")
	}
	return runner, nil
}

// openGCDAlone matches with the Grand Comics Database and nothing else: by name, year and
// number. The caller has mu.
func (d *matchingData) openGCDAlone() (*match.Runner, error) {
	g, err := gcd.Open(d.path())
	if err != nil {
		return nil, err
	}
	if d.vine != nil {
		g.Close()
		return nil, admin.ErrKeyFirst
	}
	none, err := localcv.Empty()
	if err != nil {
		g.Close()
		return nil, err
	}
	d.gcd = g
	d.closed = append(d.closed, func() { g.Close(); none.Close() })
	runner := match.NewRunner(d.db, none, d.cfg.Snapshot().ComicDirs, func() int64 { return time.Now().UnixMilli() })
	runner.SetGCD(g)
	if d.metron != nil {
		runner.SetMetron(d.metron)
	}
	log.Printf("match: enabled with the Grand Comics Database alone (%s)", d.path())
	return runner, nil
}

// openIndex opens the index of who made what, and builds it in the background. The
// caller has mu.
func (d *matchingData) openIndex() {
	x, err := creators.OpenIndex(filepath.Join(filepath.Dir(d.cfg.LocalCVDBPath), "creators_index.db"), d.cfg.LocalCVDBPath)
	if err != nil {
		log.Printf("creators: index disabled (opening: %v)", err)
		return
	}
	d.index = x
	d.closed = append(d.closed, func() { x.Close() })
	d.srv.SetCreators(x)
	go func() {
		if err := x.Build(context.Background()); err != nil {
			log.Printf("creators: index build failed: %v", err)
		}
	}()
	log.Printf("creators: index build started")
}

// reopen takes up another file at the path of the one that is open.
func (d *matchingData) reopen() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.gcd != nil {
		return d.gcd.Reopen()
	}
	if err := d.cv.Reopen(); err != nil {
		return err
	}
	if d.index == nil {
		d.openIndex()
		return nil
	}
	x := d.index
	go func() {
		if err := x.Reload(context.Background()); err != nil {
			log.Printf("creators: index build failed: %v", err)
		}
	}()
	return nil
}

// metronFor is the one client of someone's Metron account, nil without an account: its
// limits count for all that asks.
func metronFor(cfg *config.Config) *metron.Client {
	login := metron.Login{Token: cfg.MetronToken, User: cfg.MetronUser, Pass: cfg.MetronPass}
	if !login.Set() {
		return nil
	}
	dir := filepath.Join(filepath.Dir(cfg.CoverDir), "metron_cache")
	log.Printf("metron: on (cache: %s)", dir)
	return metron.New(login, dir)
}
