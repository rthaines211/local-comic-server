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
	UnreadableFolders []string `json:"unreadable_folders"`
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
	unreadable       []string
	failure          string
	failedAt         time.Time

	// OnScanned hears of each scan that went from start to end; set by main.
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

// StartScan begins a scan, once a rename that is going on is done.
func (ss *ScanState) StartScan() {
	ss.mu.Lock()
	for ss.renaming {
		ss.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		ss.mu.Lock()
	}
	ss.isScanning = true
	ss.scanStartedAt = time.Now()
	ss.scanned = 0
	ss.total = 0
	ss.logEntries = nil
	ss.unreadable = nil
	ss.failure = ""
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

// AddUnreadable names a folder this scan couldn't read.
func (ss *ScanState) AddUnreadable(dir string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !slices.Contains(ss.unreadable, dir) {
		ss.unreadable = append(ss.unreadable, dir)
	}
}

func (ss *ScanState) AddLog(level, message string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	limit := 100
	if level == "WARN" || level == "ERROR" {
		limit = 200 // a big library's OK lines must not push out what went wrong
	}
	if len(ss.logEntries) < limit {
		ss.logEntries = append(ss.logEntries, ScanLogEntry{
			Timestamp: time.Now(),
			Level:     level,
			Message:   message,
		})
	}
}

func (ss *ScanState) FinishScan(result ScanResult) {
	ss.mu.Lock()
	ss.isScanning = false
	ss.lastScanAt = time.Now()
	ss.lastScanDuration = time.Since(ss.scanStartedAt)
	ss.newCount = result.NewCount
	ss.removedCount = result.RemovedCount
	ss.warningCount = result.WarningCount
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
	dur := time.Since(ss.scanStartedAt)
	ss.mu.Unlock()
	ss.Events.Publish("scan.finished", map[string]any{
		"new": 0, "removed": 0, "warnings": 0, "duration_ms": dur.Milliseconds(), "error": why,
	})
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

		UnreadableFolders: append([]string{}, ss.unreadable...),
	}
}
