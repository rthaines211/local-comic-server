package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/arcsync"
	"github.com/rthaines211/gutter-server/cache"
	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/macbridge"
	"github.com/rthaines211/gutter-server/match"
	"github.com/rthaines211/gutter-server/mcpserver"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/moves"
	"github.com/rthaines211/gutter-server/notify"
	"github.com/rthaines211/gutter-server/push"
	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
	"github.com/rthaines211/gutter-server/tagger"
	"github.com/rthaines211/gutter-server/writeback"
)

func main() {
	// Tee the logger into a ring the admin API serves; before config.Load so
	// startup lines are captured.
	serverLog := admin.NewLineRing(1000)
	log.SetOutput(io.MultiWriter(admin.Stderr, serverLog))

	configPath := flag.String("config", "config.yaml", "path to config file")
	var bookmarks stringList
	flag.Var(&bookmarks, "bookmark", "macOS: file with bookmark data for a comics folder (repeat for each folder)")
	var offline stringList
	flag.Var(&offline, "offline", "absolute `path` of a comics folder that is offline: its series are kept and it is never opened (repeat for each folder)")
	mcpMode := flag.Bool("mcp", false, "answer an AI app over standard input and output, reading the server in LCS_READING_URL")
	backup := flag.String("backup", "", "write a copy of the library to this `file` and stop; the server may be running")
	restore := flag.String("restore", "", "put this `file`, made with -backup, in the place of the library and stop; the server may not be running. The library it replaces is kept")
	backupPlaces := flag.Bool("backup-places", false, "with -restore: go back to the backup's reading places too, also where newer ones are known")
	unpack := flag.String("unpack", "", "put the pages of this comic `file` in the folder that comes after it, and stop; no library is needed")
	version := flag.Bool("version", false, "say which version this is and stop")
	health := flag.Bool("health", false, "ask the server that runs here how it is and stop; for Docker's health check")
	flag.Parse()
	if *version {
		fmt.Println(admin.Version)
		return
	}
	if *health {
		if err := askHealth(*configPath, os.Stdout); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}

	if *mcpMode {
		// Before anything loads a config, opens a database or listens:
		// standard output is the protocol, the log goes to standard error.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		cfg := mcpserver.ConfigFromEnv()
		err := mcpserver.Run(ctx, cfg)
		stop()
		if err != nil && !errors.Is(err, context.Canceled) {
			msg := err.Error()
			if cfg.Password != "" {
				msg = strings.ReplaceAll(msg, cfg.Password, "***")
			}
			fmt.Fprintln(os.Stderr, "mcp:", msg)
			os.Exit(1)
		}
		return
	}

	store.ProgramVersion = admin.Version
	limitMemory()
	if *unpack != "" {
		log.SetOutput(admin.Stderr)
		if err := unpackComic(*unpack, flag.Arg(0), os.Stdout); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}
	go giveMemoryBack()

	cfg, err := config.Load(*configPath)
	if err != nil {
		stop(reasonSettings, "failed to load config", err)
	}
	inApp := os.Getenv("LCS_APP") == "1"
	if inApp {
		admin.Stderr.KeepSmall(filepath.Join(cfg.Dir(), "helper.log")) // where the app puts what this says
	}
	if err := runAsChosen(cfg); err != nil {
		log.Print(stopPrefix + "LCS can't run as the user you chose: " + err.Error() + ".")
		os.Exit(1)
	}
	if *backup != "" || *restore != "" {
		said, err := runBackup(cfg, *backup, *restore, *backupPlaces, time.Now())
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println(said)
		return
	}
	if err := incloud.DownloadNothing(); err != nil {
		log.Printf("iCloud: a comic that is only there may be downloaded: %v", err)
	}
	if len(bookmarks)+len(offline) > 0 {
		dirs, off, err := launchDirs(bookmarks, offline, openBookmark)
		if err != nil {
			// Fatal, not skipped: a dropped root would scan as complete
			// and prune every series in it.
			stop(reasonFolder, "macbridge", err)
		}
		cfg.ComicDirs = dirs
		store.SetOfflineRoots(off)
		if len(off) > 0 {
			log.Printf("offline folders, series kept: %v", off)
		}
		// Launched by the Mac app: exit when it does (a crash or force quit
		// would otherwise leave us holding the port; the sandbox stops the
		// relaunched app from signalling an orphan).
		go func() {
			parentEnd()
			log.Print("macbridge: parent app exited, stopping")
			appGone <- struct{}{}
			time.Sleep(5 * time.Second) // still starting, or stuck
			appCrashed.Store(true)
			reopenApp()
			os.Exit(0)
		}()
	}
	if err := cfg.Validate(); err != nil {
		stop("The server has no password yet, or still the example one. Set your own.", "config", err)
	}
	if cfg.LookOnly {
		log.Printf("look only: everyone can read, and nobody can change anything, with the full password neither")
	}
	if cfg.AuthOff && !cfg.LookOnly {
		log.Printf("WARNING: auth is OFF (GUTTER_AUTH=off) — anyone who can reach this port can read and change your library")
	}

	if cfg.GuestPassword != "" && cfg.GuestPassword == cfg.Password {
		log.Printf("WARNING: the guest password is the same as the full one, so guests can change the library: use another")
	}

	// Before anything of the library is read: a second LCS on the same one must
	// leave before it touches the data of the first.
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		stopPort(cfg.Port, err)
	}
	if server.InContainer() {
		notePort(cfg.Port)
	}
	ready := answerStarting(listener)

	// Skip directory validation — NAS may be slow/offline.
	// The scanner will handle missing dirs gracefully.

	db, err := openLibrary(cfg, time.Now())
	if err != nil {
		stop(reasonLibrary, "failed to open database", orNoRights(filepath.Dir(cfg.DBPath), err))
	}
	defer db.Close()
	db.KeepCopiesIn(cfg.BackupDir)
	go db.KeepNightlyCopies(cfg.DBPath)
	if len(bookmarks)+len(offline) == 0 {
		foldersAfterDamage(cfg, db)
	}
	movedBefore(db, os.Getenv("LCS_MOVED"), cfg.ComicDirs, offline)
	go server.RecordRootDevices(db, cfg.ComicDirs) // a stat on a slow NAS must not hold the start
	if err := db.UseLibraryRoots(cfg.ComicDirs); err != nil {
		stop(reasonLibrary, "failed to read the library", err)
	}
	if err := db.RebaseSeries(); err != nil {
		log.Printf("library folders: %v", err) // each scan tries again
	}

	if err := os.MkdirAll(cfg.CoverDir, 0755); err != nil {
		stop(reasonCovers, "failed to create cover directory", err)
	}

	// Set up the page cache (unpacked CBRs, drawn PDF pages) alongside covers
	cbrCacheDir := filepath.Join(filepath.Dir(cfg.CoverDir), "cbr_cache")
	if err := os.MkdirAll(cbrCacheDir, 0755); err != nil {
		stop(reasonCovers, "failed to create CBR cache directory", err)
	}
	archive.SetCBRCacheDir(cbrCacheDir)
	archive.SetCBRCacheMaxGB(cfg.CBRCacheMaxGB)
	server.SetListAllPDFs(cfg.ListAllPDFs)
	server.SetScanFileDelay(time.Duration(cfg.ScanFileDelayMs) * time.Millisecond)
	archive.StartCBRCacheEvictor(time.Hour)

	leaveOutOfBackups(cfg.CoverDir, cbrCacheDir)

	srv := server.NewServer(cfg.ComicDirs, db, cache.NewLRU(cfg.CacheMaxItems))
	srv.CoverDir = cfg.CoverDir
	if readingDir := filepath.Join(filepath.Dir(cfg.CoverDir), "reading"); cfg.ReadingCopiesGB > 0 {
		srv.Reading = server.NewReadingCopies(readingDir, int64(cfg.ReadingCopiesGB*(1<<30)))
		go srv.Reading.Sweep()
		leaveOutOfBackups(readingDir)
	} else {
		os.RemoveAll(readingDir)
	}
	srv.BubblesDir = cfg.BubblesDir
	srv.Password, srv.APIKey, srv.AuthOff = cfg.Password, cfg.APIKey, cfg.AuthOff
	srv.GuestPassword, srv.LookOnly = cfg.GuestPassword, cfg.LookOnly
	if !cfg.AuthOff {
		if err := srv.UseDeviceKeys(filepath.Join(filepath.Dir(cfg.DBPath), "device_keys.json")); err != nil {
			log.Printf("WARNING: devices with a key of their own can't connect until this is put right: %v", err)
		}
	}

	// One shared client so enrichment and live matching draw on the same
	// hourly budgets — two limiters would overrun ComicVine's real limit.
	var cvClient *comicvine.Client
	if cfg.ComicVineAPIKey != "" {
		enrichCacheDir := filepath.Join(filepath.Dir(cfg.CoverDir), "enrichment_cache")
		if err := os.MkdirAll(enrichCacheDir, 0755); err != nil {
			stop(reasonCovers, "failed to create enrichment cache directory", err)
		}
		cvClient = comicvine.New(cfg.ComicVineAPIKey, enrichCacheDir)
		srv.Enrichment = enrichment.NewWorker(db, cvClient) // started below
		log.Printf("enrichment: on (cache: %s)", enrichCacheDir)
	} else {
		log.Printf("enrichment: disabled (no GUTTER_COMICVINE_KEY / comicvine_api_key)")
	}

	if code := strings.ToLower(strings.TrimSpace(cfg.ReadingLanguage)); code == "" || metadata.KnownLanguage(code) {
		db.SetReads(code)
	} else {
		log.Printf("LCS doesn't know the reading_language %q, so it looks for the originals", cfg.ReadingLanguage)
	}

	metronClient := metronFor(cfg)
	if metronClient != nil && srv.Enrichment != nil {
		srv.Enrichment.Metron = metronClient
	}

	if cfg.MylarURL != "" {
		arcWorker := arcsync.New(db, cfg.MylarURL)
		arcWorker.Start()
		log.Printf("arcsync: worker started (mylar: %s)", cfg.MylarURL)
	} else {
		log.Printf("arcsync: disabled (no mylar_url)")
	}

	if cfg.TaggerEnabled {
		tw := tagger.NewWorker(db, srv, tagger.Options{
			MinPages:     cfg.TaggerMinPages,
			QuietHours:   cfg.TaggerQuietHours,
			PauseBetween: time.Duration(cfg.TaggerPauseBetweenS) * time.Second,
		})
		tw.Start()
		log.Printf("tagger: worker started (min_pages=%d quiet=%q pause=%ds)",
			cfg.TaggerMinPages, cfg.TaggerQuietHours, cfg.TaggerPauseBetweenS)
	} else {
		log.Printf("tagger: disabled (tagger_enabled: false)")
	}

	arcs := arcsync.NewCVRebuilder(db, nil)
	data := matchingData{cfg: cfg, db: db, srv: srv, vine: cvClient, metron: metronClient, arcs: arcs}
	defer data.close()
	defer arcs.Stop()
	if cvClient != nil {
		arcs.SetDescriptionSource(cvClient)
		srv.Enrichment.Stories = arcs.Kick
	}
	var matchRunner *match.Runner
	var dataFile admin.DataFile
	if path := data.path(); path != "" {
		var err error
		matchRunner, err = data.open()
		dataFile = admin.DataFileFrom(path, err)
		if err != nil {
			log.Printf("match: disabled for now (opening %s: %v)", path, err)
		}
	} else {
		log.Printf("match: disabled (no localcv_db_path or gcd_db_path)")
	}

	if cvClient != nil {
		arcs.Start() // with the file, when there is one
	}

	reqLog := admin.NewRequestLog(200)
	scanState := admin.NewScanState()
	if at, err := db.LastScan(); err != nil {
		log.Printf("scan: when the last one was: %v", err)
	} else {
		scanState.SetLastScan(at)
	}
	scanState.OnScanned = func(at time.Time) {
		if err := db.SetLastScan(at); err != nil {
			log.Printf("scan: noting the time: %v", err)
		}
	}
	adm, err := admin.New(db, srv.Cache, cfg.ComicDirs, cfg.CoverDir, cfg.DBPath, cfg.Port, reqLog, scanState)
	if err != nil {
		log.Fatalf("failed to initialize admin console: %v", err)
	}
	srv.Admin = adm
	if cut, err := db.InterruptedRenames(); err == nil && len(cut) > 0 {
		go func() { // a slow NAS must not hold the start
			for !adm.BeginRename() {
				time.Sleep(time.Second)
			}
			defer adm.EndRename()
			moves.Recover(db, cfg.CoverDir)
		}()
	}
	scanState.Events = adm.Events
	adm.Config = cfg
	adm.InApp = inApp
	adm.ServerLog = serverLog
	adm.Match = matchRunner
	adm.DataFile = dataFile
	adm.Vine = srv.Enrichment
	adm.NewWritebackWorker = func() admin.WritebackRunner {
		snap := cfg.Snapshot() // the console's folder handlers edit cfg live
		return writeback.New(db, db.WithAliases(snap.ComicDirs), snap.CoverDir, 500*time.Millisecond, adm)
	}

	// Local, not cfg: a console Save must never persist the read-only probe.
	if len(cfg.ComicDirs) == 0 {
		log.Printf("writeback: worker not started (no comic_dirs configured)")
	} else if cfg.WritebackDisabled {
		log.Printf("writeback: off (opt in with GUTTER_WRITEBACK=true and a read-write mount)")
	} else if err := adm.SetWritebackEnabled(true, false); errors.Is(err, admin.ErrReadOnly) {
		log.Printf("writeback: off (library is read-only)")
	} else if err != nil {
		log.Printf("writeback: off (%v)", err)
	} else {
		log.Printf("writeback: worker started (library_roots=%v)", cfg.ComicDirs)
	}
	defer adm.SetWritebackEnabled(false, false)
	// Push stays off unless the config carries a full push: block, so dev
	// and staging never notify the real devices.
	var notifier *notify.Notifier
	if !cfg.PushEnabled() {
		log.Printf("push: disabled (no push block)")
	} else if client, err := push.New(push.Config{
		KeyPath: cfg.PushKeyPath(), KeyID: cfg.Push.KeyID, TeamID: cfg.Push.TeamID, BundleID: cfg.Push.BundleID,
	}); err != nil {
		log.Printf("push: disabled (%v)", err)
	} else {
		notifier = &notify.Notifier{Store: db, Send: client.Send,
			DevicesPath: filepath.Join(cfg.Dir(), "push_devices.json"), Now: time.Now}
		if err := notifier.SyncDevices(); err != nil {
			log.Printf("push: syncing device mirror: %v", err)
		}
		adm.OnRun = notifier.PipelineRun
		srv.PushSecret = cfg.Push.RegisterSecret
		srv.Notifier = notifier
		log.Printf("push: enabled (key %s)", cfg.Push.KeyID)
	}
	log.Printf("pipeline: auto_pipeline=%v scan_interval=%s", cfg.AutoPipeline, cfg.ScanInterval)
	if _, err := config.ReadQuietHours(cfg.ScanQuietHours); err != nil {
		log.Printf("WARNING: scan_quiet_hours isn't used: %v", err)
	}
	inQuietHours := func() bool { return cfg.Snapshot().QuietHours.In(time.Now()) }
	// Someone who scans by hand in the quiet hours has woken the drive, and wants
	// what follows a scan too: details, covers, matches.
	var askedAt atomic.Int64
	asked := func() { askedAt.Store(time.Now().UnixNano()) }
	srv.Quiet = func() bool { return inQuietHours() && time.Since(time.Unix(0, askedAt.Load())) > time.Hour }
	// One guard for every caller: the scheduler, the first-run scan and
	// POST /library/refresh (srv.Rescan) all route through scanFn.
	var scanMu sync.Mutex
	keepMatched := func() {}
	details := server.StartDetailsReader(db, scanState.IsScanning, srv.Quiet, func() {
		if srv.Enrichment != nil {
			srv.Enrichment.Kick() // it waited for these
		}
	})
	srv.Details = details
	// From the start of a scan until the reader knows of what it found, so that
	// the worker never sees a gap between them.
	var scanned atomic.Bool
	reading := func() bool { return scanned.Load() || details.Busy() }
	if w := srv.Enrichment; w != nil {
		w.Reading, w.Pages = reading, server.PagesOf
		adm.ShareMatches(w)
		w.Start()
	}
	if !cfg.AutoPipeline { // which matches what a scan finds itself
		keepMatched = adm.StartKeepMatched(reading)
	}
	adm.WatchDataFile(admin.DataOpener{Open: data.open, Reopen: data.reopen})
	covers := server.StartCoverKeeper(srv, scanState.IsScanning)
	server.KeepSwept(srv, func() []string { return db.WithAliases(cfg.Snapshot().ComicDirs) }, scanState.IsScanning)
	var again *server.FollowUp
	// afterLock scans the library, or only the series id, or only one comics
	// folder. The caller has scanMu.
	afterLock := func(id, folder string) {
		log.Println("scheduled scan starting...")
		scanned.Store(true)
		defer func() {
			details.Wake()
			scanned.Store(false)
		}()
		defer covers.Wake()
		if cfg.AutoPipeline {
			// Spans scan + pipeline so status polls never see an idle gap between them.
			scanState.SetPipelineRunning(true)
			defer scanState.SetPipelineRunning(false)
		}
		var err error
		if id == "" && folder == "" { // one series or folder says nothing of the rest
			ended := srv.Changes.Scanning()
			defer func() { ended(err == nil) }()
		}
		if id != "" {
			err = server.RescanSeries(cfg.Snapshot().ComicDirs, db, cfg.CoverDir, scanState, id)
		} else if folder != "" {
			err = server.RescanFolder(cfg.Snapshot().ComicDirs, db, cfg.CoverDir, scanState, folder)
		} else {
			err = server.ScanLibrary(cfg.Snapshot().ComicDirs, db, cfg.CoverDir, scanState)
		}
		if errors.Is(err, server.ErrFoldersChanged) {
			log.Println("scan stopped: the comics folders change")
			return
		}
		if errors.Is(err, server.ErrScanStopped) {
			log.Println("scan stopped, as asked")
			return
		}
		if err != nil {
			log.Printf("scheduled scan failed: %v", err)
			notifier.ScanFailed(err)
			return // a failed scan (drive gone) must not drive the pipeline
		}
		if left := scanState.Copying(); left > 0 || id == "" && folder == "" {
			again.After(left) // one series or folder says nothing of copies elsewhere
		}
		log.Println("scheduled scan complete")
		details.Wake() // before the worker looks up what's new
		scanned.Store(false)
		if srv.Enrichment != nil {
			srv.Enrichment.Kick() // look up what's new now, not at the next poll
		}
		keepMatched()
		if cfg.AutoPipeline {
			if err := adm.RunPipeline(context.Background()); err != nil {
				log.Printf("pipeline: %v", err)
			}
			// What was just matched may say when a series ran.
			if err := server.LinkAnnuals(db); err != nil {
				log.Printf("annuals: %v", err)
			}
		}
	}
	tryScan := func() bool {
		if !scanMu.TryLock() {
			return false
		}
		defer scanMu.Unlock()
		afterLock("", "")
		return true
	}
	scanFn := func() {
		if !tryScan() {
			log.Printf("scan: already running, skipped")
		}
	}
	again = server.NewFollowUp(func() {
		if srv.Quiet() {
			log.Printf("scan: quiet hours, waiting until they are over")
			again.After(1) // there may be no scan by the clock after them
			return
		}
		scanFn()
	})
	srv.Rescan = func() { asked(); scanFn() }
	srv.RescanSeries = func(id string) bool {
		if scanState.IsOrganizeRunning() || !scanMu.TryLock() {
			return false
		}
		asked()
		scanState.SetSeriesScan(admin.SeriesScan{SeriesID: id, Running: true})
		go func() {
			defer scanMu.Unlock()
			afterLock(id, "")
		}()
		return true
	}
	srv.RescanFolder = func(folder string) bool {
		if scanState.IsOrganizeRunning() || !scanMu.TryLock() {
			return false
		}
		asked()
		scanState.SetFolderScan(admin.FolderScan{Path: folder, Running: true})
		go func() {
			defer scanMu.Unlock()
			afterLock("", folder)
		}()
		return true
	}
	srv.Changes = server.NewChangeWatch(
		// A rename of whole folders tells of itself, and a scan then does nothing.
		func() bool { return !scanState.IsOrganizeRunning() && tryScan() },
		func() bool { return cfg.Snapshot().ScanInterval != "off" && !inQuietHours() })
	if len(bookmarks)+len(offline) > 0 {
		srv.AppKey = os.Getenv("LCS_APP_KEY")
		srv.UseFolders = func(c server.FolderChange) error {
			return useFolders(c, cfg, db, adm, &scanMu, scanFn)
		}
	}
	scheduler := admin.NewScheduler(scanFn)
	scheduler.LastScan = scanState.LastScan
	scheduler.Quiet = func() config.QuietHours { return cfg.Snapshot().QuietHours }
	if inApp {
		scheduler.OnBattery = macbridge.OnBattery
		// The app has macOS tell of every change on this Mac's own disks.
		scheduler.Unchanged = func() bool {
			if srv.Changes.Unseen() || scanState.Elsewhere() || scanState.Copying() > 0 {
				return false
			}
			for _, dir := range cfg.Snapshot().ComicDirs {
				if store.RootOffline(dir) || !macbridge.OwnDisk(dir) {
					return false
				}
			}
			return true
		}
	}
	scheduler.Start(cfg.ScanInterval)
	adm.Scheduler = scheduler
	adm.RouteCount = len(server.RouteRegistry)
	for _, r := range server.RouteRegistry {
		adm.Routes = append(adm.Routes, admin.EndpointInfo{
			Method: r.Method, Path: r.Path, Group: r.Group, Description: r.Description,
		})
	}

	// One-time: move stored page numbers to natural page order (no-op once done).
	go srv.MigratePageOrder()

	count, _ := db.SeriesCount()
	if count == 0 {
		log.Printf("first run: empty library, scanning now")
		asked()
		go scanFn()
	} else {
		log.Printf("serving %d series from database ", count)
		if cfg.ScanInterval != "off" {
			log.Printf("scan: every %s, last one %s", cfg.ScanInterval, lastScanText(scanState.LastScan()))
		}
	}

	log.Printf("LCS %s starting on :%d", admin.Version, cfg.Port)
	log.Printf("serving comics from: %v", cfg.ComicDirs)

	httpServer := &http.Server{
		Handler:      srv.NewRouter(),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 5 * time.Minute, // large comic pages/downloads
		IdleTimeout:  120 * time.Second,
	}
	ready()
	if err := serve(httpServer, listener, db); err != nil {
		stopPort(cfg.Port, err)
	}
	reopenApp()
	os.Exit(0) // not the defers: they wait for work that the next start goes on with
}

// leaveOutOfBackups has Time Machine skip what LCS makes again by itself: it
// changes all the time, and can be many times the size of the library.
func leaveOutOfBackups(dirs ...string) {
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			continue
		}
		if err := macbridge.LeaveOutOfBackups(dir); err != nil {
			log.Print(err)
		}
	}
}

func lastScanText(at time.Time) string {
	if at.IsZero() {
		return "never"
	}
	return at.Format(time.RFC3339)
}
