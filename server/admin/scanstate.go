package admin

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

type ScanLogEntry struct {
	Timestamp time.Time
	Level     string
	Message   string
}

type ScanResult struct {
	SeriesCount  int
	NewCount     int
	RemovedCount int
	WarningCount int
	// Comics, in series old and new. One that only got another name or place
	// isn't new.
	NewIssueCount     int
	RemovedIssueCount int
}

// ScanFound is what the last scan changed in the library.
type ScanFound struct {
	NewSeries     int `json:"new_series"`
	NewIssues     int `json:"new_issues"`
	RemovedSeries int `json:"removed_series"`
	RemovedIssues int `json:"removed_issues"`
}

// SkippedFolder is a folder that a scan couldn't read, with why and what to do.
type SkippedFolder struct {
	Path string `json:"path"`
	Code string `json:"code"`
	Text string `json:"text"`
}

// CloudFolder is a folder with comics that iCloud, or another cloud, keeps off
// this disk, with what to do.
type CloudFolder struct {
	Path   string `json:"path"`
	Comics int    `json:"comics"`
	Text   string `json:"text"`
}

// SeriesScan is how the last scan of one series went.
type SeriesScan struct {
	SeriesID string `json:"series_id"`
	Running  bool   `json:"running"`
	Failed   bool   `json:"failed"`
	// WholeLibrary: something was gone, moved or new enough that one series
	// wasn't enough to go by, so all of it was scanned.
	WholeLibrary  bool `json:"whole_library"`
	Gone          bool `json:"gone"` // the series isn't in the library any more
	NewIssues     int  `json:"new_issues"`
	RemovedIssues int  `json:"removed_issues"`
	StillCopying  int  `json:"still_copying"`
}

// FolderScan is how the last scan of one comics folder went.
type FolderScan struct {
	Path    string `json:"path"`
	Running bool   `json:"running"`
	Failed  bool   `json:"failed"`
	Stopped bool   `json:"stopped"`
	// WholeLibrary: a comic was gone, moved or part of a series elsewhere, so all
	// of the library was scanned.
	WholeLibrary bool `json:"whole_library"`
	NewIssues    int  `json:"new_issues"`
}

type ScanSnapshot struct {
	IsScanning      bool           `json:"is_scanning"`
	PipelineRunning bool           `json:"pipeline_running"`
	Scanned         int            `json:"scanned"`
	Total           int            `json:"total"`
	StartedAt       time.Time      `json:"started_at"`
	DurationMs      int64          `json:"duration_ms"`
	LastScanAt      time.Time      `json:"last_scan_at"`
	NewCount        int            `json:"new_count"`
	RemovedCount    int            `json:"removed_count"`
	WarningCount    int            `json:"warning_count"`
	LogEntries      []ScanLogEntry `json:"log_entries"`
	// File names of copy-locked ePUBs that can't be listed; set by the handler.
	LockedEPUBs []string `json:"locked_epubs"`
	// Folders of annuals that are shown inside another series. A scan counts
	// each, the library doesn't; set by the handler.
	TuckedAnnuals int `json:"tucked_annuals"`
	// Comics that can't be read, at most MaxUnreadable of them, and how many
	// there are; set by the handler. A copy-locked ePUB isn't in the library, so
	// it has no id.
	UnreadableComics     []UnreadableComic `json:"unreadable_comics"`
	UnreadableComicCount int               `json:"unreadable_comic_count"`
	// Folders the last scan couldn't read. Their series are kept as they were.
	UnreadableFolders []string        `json:"unreadable_folders"`
	SkippedFolders    []SkippedFolder `json:"skipped_folders"`
	// Folders whose comics the last scan found only in a cloud, so not read.
	CloudFolders []CloudFolder `json:"cloud_folders"`
	// What the last scan found, null when none went well since the start.
	Found *ScanFound `json:"found"`
	// The last scan of one series since the start, else null. It says nothing of
	// the whole library, and what is above is still of the last scan of that.
	SeriesScan *SeriesScan `json:"series_scan"`
	// The same for the last scan of one comics folder.
	FolderScan *FolderScan `json:"folder_scan"`
	// The newest scan ended because someone stopped it. What it had found by then
	// is in the library, and nothing was removed.
	Stopped bool `json:"stopped"`
	// When the next scan starts by itself, null when none does: then scans are
	// only by hand. Set by the handler.
	NextScanAt *time.Time `json:"next_scan_at"`
	// A scan is due and starts once this Mac is plugged in. Set by the handler.
	WaitsForPower bool `json:"waits_for_power"`
	// Comics the last scan left because they were still being copied. There is
	// another scan soon.
	StillCopying int `json:"still_copying"`
	// Why the newest scan stopped before the end, in words for the user, and
	// when; empty after one that went well. LastScanAt is always a scan that
	// did, also from before a restart.
	LastScanError    string     `json:"last_scan_error"`
	LastScanFailedAt *time.Time `json:"last_scan_failed_at,omitempty"`
	// Files LCS found damaged at a start and what it did about them; set by the
	// handler.
	Notices []store.Notice `json:"notices"`
}

// MaxUnreadable keeps the status small: it is asked for every few seconds.
const MaxUnreadable = 200

// UnreadableComic is a comic that can't be read. Code and Text are those a
// device gets when it asks for the comic.
type UnreadableComic struct {
	ID       string `json:"id,omitempty"`
	SeriesID string `json:"series_id,omitempty"`
	Path     string `json:"path"`
	Code     string `json:"code"`
	Text     string `json:"text"`
	// The pages that are damaged, from 1, when every page was read
	// (GET /library/check), 200 at most.
	DamagedPages []int `json:"damaged_pages,omitempty"`
}

type ScanState struct {
	mu               sync.RWMutex
	isScanning       bool
	renaming         bool // a rename has the files; a scan waits for it
	scanned          int
	total            int
	scanStartedAt    time.Time
	lastScanAt       time.Time
	lastScanDuration time.Duration
	newCount         int
	removedCount     int
	warningCount     int
	logEntries       []ScanLogEntry
	skipped          []SkippedFolder
	found            *ScanFound
	seriesScan       *SeriesScan
	folderScan       *FolderScan
	stopped          bool
	copying          int
	inCloud          []CloudFolder
	elsewhere        bool
	failure          string
	failedAt         time.Time

	// OnScanned hears of each scan of the whole library that went from start to
	// end; set by main.
	OnScanned func(at time.Time)

	// organizeRunning mirrors Admin.organizeRunning so the scanner (which has
	// no reference to Admin) can refuse to start while an organize apply is
	// mutating the same folders on disk. See canStartOrganize for the
	// reverse direction of this guard.
	organizeRunning atomic.Bool

	// pipelineRunning is true for the whole matching-pipeline run that
	// follows a scan, so clients keep polling past is_scanning=false.
	pipelineRunning atomic.Bool

	// Events receives scan progress events (set by main); nil publishes nothing.
	Events *EventHub

	lastProgress time.Time // guarded by mu; throttles scan.progress
}

// IsScanning reports whether a scan is currently in progress, without the
// cost of copying log entries the way Snapshot does.
func (ss *ScanState) IsScanning() bool {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	return ss.isScanning
}

// SetOrganizeRunning records whether an organize apply is in flight.
func (ss *ScanState) SetOrganizeRunning(running bool) {
	ss.organizeRunning.Store(running)
}

// IsOrganizeRunning reports whether an organize apply is in flight.
func (ss *ScanState) IsOrganizeRunning() bool {
	return ss.organizeRunning.Load()
}

// SetPipelineRunning records whether the matching pipeline is in flight.
func (ss *ScanState) SetPipelineRunning(running bool) {
	if ss.pipelineRunning.Swap(running) == running {
		return
	}
	typ := "pipeline.finished"
	if running {
		typ = "pipeline.started"
	}
	ss.Events.Publish(typ, map[string]any{})
}

// IsPipelineRunning reports whether the matching pipeline is in flight.
func (ss *ScanState) IsPipelineRunning() bool {
	return ss.pipelineRunning.Load()
}

// beginRename keeps scans from starting, unless one is running.
func (ss *ScanState) beginRename() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.isScanning || ss.renaming {
		return false
	}
	ss.renaming = true
	return true
}

func (ss *ScanState) endRename() {
	ss.mu.Lock()
	ss.renaming = false
	ss.mu.Unlock()
}

func NewScanState() *ScanState {
	return &ScanState{}
}

// SetSeriesScan notes how a scan of one series goes.
func (ss *ScanState) SetSeriesScan(s SeriesScan) {
	ss.mu.Lock()
	ss.seriesScan = &s
	ss.mu.Unlock()
}

// SetFolderScan notes how a scan of one comics folder goes.
func (ss *ScanState) SetFolderScan(f FolderScan) {
	ss.mu.Lock()
	ss.folderScan = &f
	ss.mu.Unlock()
}

// StartScan begins a scan, once a rename that is going on is done.
func (ss *ScanState) StartScan() { ss.start(true) }

// StartSeriesScan begins a scan of one series. What the last whole scan found
// and skipped stays known.
func (ss *ScanState) StartSeriesScan() { ss.start(false) }

// EndSeriesScan ends it.
func (ss *ScanState) EndSeriesScan() {
	ss.mu.Lock()
	ss.isScanning = false
	dur := time.Since(ss.scanStartedAt)
	ss.mu.Unlock()
	ss.Events.Publish("scan.finished", map[string]int64{"new": 0, "removed": 0, "warnings": 0, "duration_ms": dur.Milliseconds()})
}

func (ss *ScanState) start(whole bool) {
	ss.mu.Lock()
	for ss.renaming {
		ss.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		ss.mu.Lock()
	}
	ss.isScanning = true
	ss.stopped = false
	ss.scanStartedAt = time.Now()
	ss.scanned = 0
	ss.total = 0
	ss.logEntries = nil
	if whole {
		ss.skipped = nil
		ss.failure = ""
	}
	ss.copying = 0
	ss.lastProgress = time.Time{}
	ss.mu.Unlock()
	ss.Events.Publish("scan.started", map[string]any{})
}

func (ss *ScanState) SetTotal(n int) {
	ss.mu.Lock()
	ss.total = n
	scanned, total, ok := ss.progressLocked()
	ss.mu.Unlock()
	if ok {
		ss.Events.Publish("scan.progress", map[string]int{"scanned": scanned, "total": total})
	}
}

func (ss *ScanState) IncrScanned() {
	ss.mu.Lock()
	ss.scanned++
	scanned, total, ok := ss.progressLocked()
	ss.mu.Unlock()
	if ok {
		ss.Events.Publish("scan.progress", map[string]int{"scanned": scanned, "total": total})
	}
}

// progressLocked reports whether a scan.progress event is due: at most one per
// 250 ms, but always when the scan is complete. Caller holds ss.mu.
func (ss *ScanState) progressLocked() (scanned, total int, ok bool) {
	now := time.Now()
	if ss.scanned != ss.total && now.Sub(ss.lastProgress) < 250*time.Millisecond {
		return 0, 0, false
	}
	ss.lastProgress = now
	return ss.scanned, ss.total, true
}

// SetCopying notes how many comics this scan left because they were still being
// copied.
func (ss *ScanState) SetCopying(n int) {
	ss.mu.Lock()
	ss.copying = n
	ss.mu.Unlock()
}

// SetElsewhere notes whether some of the library is outside the comics folders, on
// another drive than they are or in a cloud, where nobody may tell of a change.
func (ss *ScanState) SetElsewhere(yes bool) {
	ss.mu.Lock()
	ss.elsewhere = yes
	ss.mu.Unlock()
}

// Elsewhere is that.
func (ss *ScanState) Elsewhere() bool {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	return ss.elsewhere
}

// SetInCloud notes the folders with comics that this scan found only in a cloud.
func (ss *ScanState) SetInCloud(folders []CloudFolder) {
	ss.mu.Lock()
	ss.inCloud = folders
	ss.mu.Unlock()
}

// Copying is how many comics the last scan left like that.
func (ss *ScanState) Copying() int {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	return ss.copying
}

// AddSkipped names a folder this scan couldn't read.
func (ss *ScanState) AddSkipped(f SkippedFolder) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !slices.ContainsFunc(ss.skipped, func(o SkippedFolder) bool { return o.Path == f.Path }) {
		ss.skipped = append(ss.skipped, f)
	}
}

func (ss *ScanState) AddLog(level, message string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	ss.logEntries = append(ss.logEntries, ScanLogEntry{Timestamp: time.Now(), Level: level, Message: message})
	// The newest of each kind stay: a large library has a line for every series,
	// and those must not push out what went wrong.
	kind := func(e ScanLogEntry) bool { return e.Level == "WARN" || e.Level == "ERROR" }
	n, oldest := 0, -1
	for i, e := range ss.logEntries {
		if kind(e) == kind(ss.logEntries[len(ss.logEntries)-1]) {
			if n++; oldest < 0 {
				oldest = i
			}
		}
	}
	if n > maxLogEntries {
		ss.logEntries = slices.Delete(ss.logEntries, oldest, oldest+1)
	}
}

// maxLogEntries is how many lines a scan's log keeps of what went wrong, and as
// many of the rest. A status with the log is asked for every few seconds.
const maxLogEntries = 100

func (ss *ScanState) FinishScan(result ScanResult) {
	ss.mu.Lock()
	ss.isScanning = false
	ss.lastScanAt = time.Now()
	ss.lastScanDuration = time.Since(ss.scanStartedAt)
	ss.newCount = result.NewCount
	ss.removedCount = result.RemovedCount
	ss.warningCount = result.WarningCount
	ss.found = &ScanFound{result.NewCount, result.NewIssueCount, result.RemovedCount, result.RemovedIssueCount}
	dur, at := ss.lastScanDuration, ss.lastScanAt
	ss.mu.Unlock()
	if ss.OnScanned != nil {
		ss.OnScanned(at)
	}
	ss.Events.Publish("scan.finished", map[string]int64{
		"new": int64(result.NewCount), "removed": int64(result.RemovedCount),
		"warnings": int64(result.WarningCount), "duration_ms": dur.Milliseconds(),
	})
}

// FailScan ends a scan that stopped before the end. why is for the user.
func (ss *ScanState) FailScan(why string) {
	ss.mu.Lock()
	ss.isScanning = false
	ss.failure = why
	ss.failedAt = time.Now()
	ss.newCount, ss.removedCount, ss.warningCount = 0, 0, 0
	ss.found = nil
	dur := time.Since(ss.scanStartedAt)
	ss.mu.Unlock()
	ss.Events.Publish("scan.finished", map[string]any{
		"new": 0, "removed": 0, "warnings": 0, "duration_ms": dur.Milliseconds(), "error": why,
	})
}

// DropScan ends a scan that stopped because another one starts right after it. It
// says nothing of the library, so what the last one found stays known.
func (ss *ScanState) DropScan() { ss.EndSeriesScan() }

// StopScan ends a scan that someone stopped. What the last whole one found stays
// known, as with DropScan.
func (ss *ScanState) StopScan() {
	ss.mu.Lock()
	ss.stopped = true
	ss.mu.Unlock()
	ss.AddLog("INFO", "scan stopped; what it found is kept")
	ss.EndSeriesScan()
}

// SetLastScan tells of a scan from before this start.
func (ss *ScanState) SetLastScan(at time.Time) {
	ss.mu.Lock()
	ss.lastScanAt = at
	ss.mu.Unlock()
}

// LastScan is when the last scan that went well ended; zero when none did.
func (ss *ScanState) LastScan() time.Time {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	return ss.lastScanAt
}

func (ss *ScanState) Snapshot() ScanSnapshot {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	entries := make([]ScanLogEntry, len(ss.logEntries))
	copy(entries, ss.logEntries)
	folders := []string{}
	for _, f := range ss.skipped {
		folders = append(folders, f.Path)
	}
	var failedAt *time.Time
	if ss.failure != "" {
		at := ss.failedAt
		failedAt = &at
	}
	return ScanSnapshot{
		LastScanError:    ss.failure,
		LastScanFailedAt: failedAt,
		Notices:          []store.Notice{},

		IsScanning:      ss.isScanning,
		PipelineRunning: ss.pipelineRunning.Load(),
		Scanned:         ss.scanned,
		Total:           ss.total,
		StartedAt:       ss.scanStartedAt,
		DurationMs:      int64(ss.lastScanDuration / time.Millisecond),
		LastScanAt:      ss.lastScanAt,
		NewCount:        ss.newCount,
		RemovedCount:    ss.removedCount,
		WarningCount:    ss.warningCount,
		LogEntries:      entries,

		UnreadableFolders: folders,
		SkippedFolders:    append([]SkippedFolder{}, ss.skipped...),
		CloudFolders:      append([]CloudFolder{}, ss.inCloud...),
		Found:             ss.found,
		SeriesScan:        ss.seriesScan,
		FolderScan:        ss.folderScan,
		Stopped:           ss.stopped,
		StillCopying:      ss.copying,
	}
}
