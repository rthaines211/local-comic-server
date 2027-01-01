package store

import (
	"database/sql"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mattn/go-sqlite3"
)

type Store struct {
	path    string // of the library file
	db      *sql.DB
	aliases atomic.Pointer[map[string]string] // as read by Aliases
	damage  atomic.Pointer[Notice]            // found by checkLibrary
	reads   atomic.Pointer[string]            // the language of SetReads

	elsewhere elsewhere // the copies on another disk

	damageDay string // when it was, for KeepNightlyCopies alone
}

// libraryDriver is SQLite as the library uses it. When it moves what is in the
// -wal file into the library it has the disk itself save it, or a power cut
// could damage the library: a Mac's plain fsync leaves it in the drive's memory.
const libraryDriver = "sqlite3_library"

func init() {
	sql.Register(libraryDriver, &sqlite3.SQLiteDriver{ConnectHook: func(c *sqlite3.SQLiteConn) error {
		_, err := c.Exec("PRAGMA checkpoint_fullfsync = 1", nil)
		return err
	}})
}

// openProblem says why the library can't be opened. It stops the start.
func openProblem(dbPath, doing string, err error) error {
	if IsDiskFull(err) {
		return fmt.Errorf("the disk with the library (%s) is full. Make some room and start LCS again: %s: %w", dbPath, doing, err)
	}
	return fmt.Errorf("%s: %w", doing, err)
}

func NewStore(dbPath string) (*Store, error) {
	return openStore(dbPath, true)
}

// openStore opens the library for this program to use, or, without copyOnUpdate,
// to work on a backup: that keeps its number, so that the LCS it came from still
// takes it.
func openStore(dbPath string, copyOnUpdate bool) (*Store, error) {
	if err := CheckFormat(dbPath); err != nil {
		return nil, err
	}
	// immediate: a transaction that reads first and writes later can't wait for
	// another writer, it fails at once with "database is locked". Taking its turn at
	// the start, it waits for up to the busy timeout.
	db, err := sql.Open(libraryDriver, dbPath+"?_journal_mode=WAL&_txlock=immediate&_busy_timeout=5000&_foreign_keys=on")
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}

	if copyOnUpdate {
		if err := keepCopyOnUpdate(db, dbPath); err != nil {
			db.Close()
			return nil, openProblem(dbPath, "preparing for an update", err)
		}
		if err := noteFormat(db, time.Now()); err != nil {
			db.Close()
			return nil, openProblem(dbPath, "preparing for an update", err)
		}
	}

	if err := migrate(db); err != nil {
		db.Close()
		return nil, openProblem(dbPath, "running migrations", err)
	}

	return &Store{db: db, path: dbPath}, nil
}

// keepCopyOnUpdate runs backupBeforeUpdate for this build and logs what it did.
func keepCopyOnUpdate(db *sql.DB, dbPath string) error {
	build, err := currentBuild()
	if err != nil {
		log.Printf("store: can't tell if LCS was updated, no copy of the library made: %v", err)
		return nil
	}
	path, copyErr, err := backupBeforeUpdate(db, dbPath, build, time.Now())
	if copyErr != nil {
		log.Printf("store: WARNING: LCS was updated, but the library file could not be copied first: %v", copyErr)
	} else if path != "" {
		log.Printf("store: LCS was updated, the library file from before is in %s", path)
	}
	return err
}

func (s *Store) Close() error {
	return s.db.Close()
}

// ServerID is this library's own id. It stays the same when LCS updates, moves
// to another address or gets its library file back from a copy.
func (s *Store) ServerID() (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM server_identity`).Scan(&id)
	return id, err
}

// DB returns the underlying *sql.DB. Intended for use in tests only.
func (s *Store) DB() *sql.DB {
	return s.db
}

// idChunkSize caps how many ids go into a single "IN (...)" clause, staying
// well under SQLite's bound-parameter limit (SQLITE_MAX_VARIABLE_NUMBER,
// commonly 999+) regardless of build.
const idChunkSize = 500

// chunkIDs splits ids into groups of at most idChunkSize, for batching
// "IN (...)" lookups that would otherwise be one query per id.
func chunkIDs(ids []string) [][]string {
	if len(ids) == 0 {
		return nil
	}
	var chunks [][]string
	for len(ids) > idChunkSize {
		chunks = append(chunks, ids[:idChunkSize])
		ids = ids[idChunkSize:]
	}
	return append(chunks, ids)
}

// placeholders builds a "?,?,?" string for n bound parameters.
func placeholders(n int) string {
	b := make([]byte, 0, n*2)
	for i := 0; i < n; i++ {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '?')
	}
	return string(b)
}

func migrate(db *sql.DB) error {
	schema := `
	-- One-time data migrations that finished (e.g. natural_page_order).
	CREATE TABLE IF NOT EXISTS migrations (
		name    TEXT PRIMARY KEY,
		done_at INTEGER NOT NULL
	);

	-- Who this LCS is, whatever its address: made once, kept with the library.
	CREATE TABLE IF NOT EXISTS server_identity (
		one INTEGER PRIMARY KEY CHECK (one = 1),
		id  TEXT NOT NULL
	);
	INSERT OR IGNORE INTO server_identity (one, id) VALUES (1, lower(hex(randomblob(16))));

	-- The matching data file the library was last matched with by itself, and when.
	CREATE TABLE IF NOT EXISTS matched_with (
		one  INTEGER PRIMARY KEY CHECK (one = 1),
		file TEXT NOT NULL,
		at   INTEGER NOT NULL
	);

	-- When the library was last scanned from start to end.
	CREATE TABLE IF NOT EXISTS last_scan (
		one INTEGER PRIMARY KEY CHECK (one = 1),
		at  INTEGER NOT NULL
	);

	-- When this file last took the place of a newer one. A device that synced
	-- after the copy was made has to be told everything again.
	CREATE TABLE IF NOT EXISTS restored (
		one INTEGER PRIMARY KEY CHECK (one = 1),
		at  INTEGER NOT NULL
	);

	-- What LCS did by itself about damaged files, until the user has read it.
	CREATE TABLE IF NOT EXISTS notices (
		id    INTEGER PRIMARY KEY AUTOINCREMENT,
		kind  TEXT NOT NULL,
		at    INTEGER NOT NULL,
		title TEXT NOT NULL,
		text  TEXT NOT NULL
	);

	-- The last device that connected over the open internet (outside.go).
	CREATE TABLE IF NOT EXISTS outside_visit (
		one INTEGER PRIMARY KEY CHECK (one = 1),
		address TEXT NOT NULL,
		device TEXT NOT NULL,
		at INTEGER NOT NULL,
		hidden_at INTEGER NOT NULL DEFAULT 0
	);
	-- Addresses that came with a wrong password (failed_signins.go).
	CREATE TABLE IF NOT EXISTS failed_signins (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		address    TEXT NOT NULL UNIQUE,
		device     TEXT NOT NULL,
		device_key TEXT NOT NULL,
		wrong      INTEGER NOT NULL,
		first_at   INTEGER NOT NULL,
		last_at    INTEGER NOT NULL,
		got_in_at  INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS reading_progress (
		comic_id     TEXT PRIMARY KEY,
		current_page INTEGER NOT NULL,
		total_pages  INTEGER NOT NULL,
		updated_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS bookmarks (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		comic_id   TEXT NOT NULL,
		page_num   INTEGER NOT NULL,
		note       TEXT,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(comic_id, page_num)
	);

	CREATE TABLE IF NOT EXISTS reader_settings (
		device_id         TEXT PRIMARY KEY,
		reading_mode      TEXT NOT NULL DEFAULT 'page',
		reading_direction TEXT NOT NULL DEFAULT 'ltr',
		theme             TEXT NOT NULL DEFAULT 'black',
		tap_zones         INTEGER NOT NULL DEFAULT 1,
		panel_detection   INTEGER NOT NULL DEFAULT 0,
		sleep_timer_min   INTEGER NOT NULL DEFAULT 0,
		sleep_warning_sec INTEGER NOT NULL DEFAULT 60
	);

	CREATE TABLE IF NOT EXISTS series (
		id          TEXT PRIMARY KEY,
		name        TEXT NOT NULL,
		folder_path TEXT NOT NULL UNIQUE,
		issue_count INTEGER NOT NULL DEFAULT 0,
		cover_path  TEXT,
		writer      TEXT,
		penciller   TEXT,
		created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS collections (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		name       TEXT NOT NULL,
		icon       TEXT NOT NULL DEFAULT 'bookmark',
		color      TEXT NOT NULL DEFAULT '#FFB74D',
		position   INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	-- Annual series and the series they are shown in (store/annuals.go).
	-- parent_id NULL with set_by 'user' = the user keeps it separate.
	CREATE TABLE IF NOT EXISTS series_annuals (
		annual_id  TEXT PRIMARY KEY REFERENCES series(id) ON DELETE CASCADE,
		parent_id  TEXT REFERENCES series(id) ON DELETE CASCADE,
		suggest_id TEXT NOT NULL DEFAULT '',
		set_by     TEXT NOT NULL DEFAULT 'auto'
	);
	CREATE INDEX IF NOT EXISTS idx_series_annuals_parent ON series_annuals(parent_id);

	-- What an issue's own file says about it (store/file_details.go). It had
	-- only the date at first, hence the name; more columns are added below.
	CREATE TABLE IF NOT EXISTS issue_file_dates (
		issue_id TEXT PRIMARY KEY REFERENCES issues(id) ON DELETE CASCADE,
		date     TEXT NOT NULL DEFAULT ''
	);

	-- Where the user reads an annual, instead of when it came out. No FK:
	-- like reading progress, it outlives a file that is away for a while.
	CREATE TABLE IF NOT EXISTS annual_order (
		issue_id TEXT PRIMARY KEY,
		after_id TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS collection_series (
		collection_id INTEGER NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
		series_id     TEXT NOT NULL,
		position      INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (collection_id, series_id)
	);

	CREATE TABLE IF NOT EXISTS queues (
		id         TEXT PRIMARY KEY,
		name       TEXT NOT NULL,
		icon       TEXT NOT NULL DEFAULT 'bookmark',
		color      TEXT NOT NULL DEFAULT '#FFB74D',
		position   INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS queue_series (
		queue_id  TEXT NOT NULL REFERENCES queues(id) ON DELETE CASCADE,
		series_id TEXT NOT NULL,
		position  INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (queue_id, series_id)
	);

	CREATE TABLE IF NOT EXISTS story_arcs (
		id             TEXT PRIMARY KEY,
		name           TEXT NOT NULL,
		image_url      TEXT NOT NULL DEFAULT '',
		self_contained INTEGER,
		cv_arc_id      TEXT NOT NULL DEFAULT '',
		total_issues   INTEGER NOT NULL DEFAULT 0,
		updated_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS story_arc_issues (
		arc_id   TEXT NOT NULL REFERENCES story_arcs(id) ON DELETE CASCADE,
		issue_id TEXT NOT NULL,
		position INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (arc_id, issue_id)
	);

	CREATE TABLE IF NOT EXISTS series_genres (
		series_id TEXT NOT NULL REFERENCES series(id) ON DELETE CASCADE,
		genre     TEXT NOT NULL,
		PRIMARY KEY (series_id, genre)
	);

	CREATE TABLE IF NOT EXISTS smart_filters (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		name       TEXT NOT NULL,
		icon       TEXT NOT NULL DEFAULT 'filter_list',
		color      TEXT NOT NULL DEFAULT '#64B5F6',
		conditions TEXT NOT NULL DEFAULT '[]',
		position   INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS issues (
		id        TEXT PRIMARY KEY,
		series_id TEXT NOT NULL REFERENCES series(id) ON DELETE CASCADE,
		filename  TEXT NOT NULL,
		number    TEXT NOT NULL DEFAULT '',
		position  INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_issues_series ON issues(series_id);

	CREATE TABLE IF NOT EXISTS reading_sessions (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		comic_id    TEXT NOT NULL,
		series_id   TEXT,
		started_at  DATETIME NOT NULL,
		ended_at    DATETIME NOT NULL,
		pages_read  INTEGER NOT NULL DEFAULT 0,
		duration_s  INTEGER NOT NULL DEFAULT 0,
		created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_sessions_started ON reading_sessions(started_at);
	CREATE INDEX IF NOT EXISTS idx_sessions_comic ON reading_sessions(comic_id, started_at);
	CREATE INDEX IF NOT EXISTS idx_sessions_series ON reading_sessions(series_id);

	CREATE TABLE IF NOT EXISTS reader_presets (
		id                INTEGER PRIMARY KEY AUTOINCREMENT,
		device_id         TEXT NOT NULL,
		name              TEXT NOT NULL,
		builtin           INTEGER NOT NULL DEFAULT 0,
		reading_mode      TEXT NOT NULL DEFAULT 'page',
		reading_direction TEXT NOT NULL DEFAULT 'ltr',
		theme             TEXT NOT NULL DEFAULT 'black',
		page_fit          TEXT NOT NULL DEFAULT 'fitScreen',
		page_animation    TEXT NOT NULL DEFAULT 'slide',
		tap_zones         INTEGER NOT NULL DEFAULT 1,
		volume_keys       INTEGER NOT NULL DEFAULT 1,
		zoom_lock         INTEGER NOT NULL DEFAULT 0,
		created_at        DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS series_enrichment (
		series_id           TEXT PRIMARY KEY REFERENCES series(id) ON DELETE CASCADE,
		comicvine_volume_id INTEGER NOT NULL,
		description         TEXT NOT NULL DEFAULT '',
		publisher           TEXT NOT NULL DEFAULT '',
		start_year          INTEGER NOT NULL DEFAULT 0,
		creators            TEXT NOT NULL DEFAULT '[]',
		status              TEXT NOT NULL,
		enriched_at         INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS issue_enrichment (
		issue_id            TEXT PRIMARY KEY REFERENCES issues(id) ON DELETE CASCADE,
		comicvine_issue_id  INTEGER NOT NULL,
		title               TEXT NOT NULL DEFAULT '',
		summary             TEXT NOT NULL DEFAULT '',
		cover_date          TEXT NOT NULL DEFAULT '',
		enriched_at         INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS enrichment_state (
		series_id        TEXT PRIMARY KEY REFERENCES series(id) ON DELETE CASCADE,
		status           TEXT NOT NULL,
		candidates       TEXT NOT NULL DEFAULT '[]',
		chosen_volume_id INTEGER NOT NULL DEFAULT 0,
		attempts         INTEGER NOT NULL DEFAULT 0,
		last_attempt_at  INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_enrichment_state_status ON enrichment_state(status);

	CREATE TABLE IF NOT EXISTS chapters (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		comic_id   TEXT NOT NULL,
		page_num   INTEGER NOT NULL,
		title      TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(comic_id, page_num)
	);

	CREATE TABLE IF NOT EXISTS tagger_state (
		comic_id     TEXT PRIMARY KEY,
		status       TEXT NOT NULL,
		processed_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS metadata_writeback (
		comic_id   TEXT PRIMARY KEY,
		status     TEXT NOT NULL DEFAULT 'pending',
		attempts   INTEGER NOT NULL DEFAULT 0,
		error      TEXT,
		updated_at INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS rename_templates (
		format   TEXT PRIMARY KEY,
		template TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS series_match (
		series_id    TEXT PRIMARY KEY REFERENCES series(id) ON DELETE CASCADE,
		source       TEXT NOT NULL DEFAULT 'comicvine',
		volume_id    TEXT NOT NULL DEFAULT '',
		state        TEXT NOT NULL,
		confidence   REAL NOT NULL DEFAULT 1.0,
		margin       REAL NOT NULL DEFAULT 0.0,
		method       TEXT NOT NULL DEFAULT '',
		candidates   TEXT NOT NULL DEFAULT '[]',
		penalties    TEXT NOT NULL DEFAULT '{}',
		dont_match   INTEGER NOT NULL DEFAULT 0,
		match_failed INTEGER NOT NULL DEFAULT 0,
		confirmed_at INTEGER NOT NULL DEFAULT 0,
		updated_at   INTEGER NOT NULL DEFAULT 0
	);

	CREATE INDEX IF NOT EXISTS idx_series_match_state ON series_match(state);

	CREATE TABLE IF NOT EXISTS issue_match (
		issue_id    TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
		source      TEXT NOT NULL DEFAULT 'comicvine',
		upstream_id TEXT NOT NULL,
		state       TEXT NOT NULL,
		confidence  REAL NOT NULL DEFAULT 1.0,
		method      TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (issue_id, source, upstream_id)
	);

	-- Series a scan found new or changed, awaiting the auto pipeline. No FK:
	-- organize renames a series id mid-run, and a stale id is simply dropped.
	CREATE TABLE IF NOT EXISTS pipeline_pending (
		series_id TEXT PRIMARY KEY,
		added_at  INTEGER NOT NULL
	);
	-- APNs device tokens registered by the iPad/iPhone app (push notifications).
	CREATE TABLE IF NOT EXISTS device_tokens (
		token        TEXT PRIMARY KEY,
		env          TEXT NOT NULL,
		created_at   INTEGER NOT NULL,
		last_seen_at INTEGER NOT NULL
	);
	-- Clients seen making authenticated requests (Mac app Server > Devices).
	CREATE TABLE IF NOT EXISTS devices_seen (
		id         TEXT PRIMARY KEY,
		name       TEXT NOT NULL DEFAULT '',
		user_agent TEXT NOT NULL DEFAULT '',
		ip         TEXT NOT NULL DEFAULT '',
		first_seen INTEGER NOT NULL,
		last_seen  INTEGER NOT NULL
	);
	-- What each device read last, for LCS's menu bar panel (store/device_reading.go).
	CREATE TABLE IF NOT EXISTS device_reading (
		device_id TEXT PRIMARY KEY,
		comic_id  TEXT NOT NULL,
		page      INTEGER NOT NULL,
		total     INTEGER NOT NULL,
		read_at   INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS pipeline_runs (
		id             INTEGER PRIMARY KEY AUTOINCREMENT,
		started_at     INTEGER NOT NULL,
		finished_at    INTEGER NOT NULL DEFAULT 0,
		series_count   INTEGER NOT NULL DEFAULT 0,
		skipped_reason TEXT NOT NULL DEFAULT '',
		events         TEXT NOT NULL DEFAULT '[]'
	);
	-- Reader fixes to bubble-zoom reading order, keyed by the SHA-1 of the page's
	-- bytes (same key as the sidecar file), so they survive renames and rewrites.
	CREATE TABLE IF NOT EXISTS bubble_order (
		page_sha   TEXT PRIMARY KEY,
		labels     TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	-- Pages the reader flagged as wrongly detected, for the panel labelling set.
	CREATE TABLE IF NOT EXISTS page_flags (
		comic_id   TEXT NOT NULL,
		page       INTEGER NOT NULL,
		flagged_at INTEGER NOT NULL,
		PRIMARY KEY (comic_id, page)
	);
	`
	_, err := db.Exec(schema)
	if err != nil {
		return err
	}
	if _, err := db.Exec(removedSchema + looksSchema + copiesSchema + leftOutSchema + aliasesSchema + matchBeforeSchema + pageChecksSchema + firstPagesSchema +
		movedSchema + listsSchema + unreadSchema + syncClockSchema + kosyncSchema + vineIssuesSchema + issuePickSchema + changesSchema + otherAppsSchema + ownCoversSchema +
		readerSchema + typedAtSchema); err != nil {
		return err
	}
	if err := migrateAnnounced(db); err != nil {
		return err
	}
	if _, err := db.Exec(renamesSchema); err != nil {
		return err
	}

	// Columns that came later. Only the ones already there are passed over.
	alters := []string{
		// See store/bookmarks.go.
		"ALTER TABLE bookmarks ADD COLUMN at INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE bookmarks ADD COLUMN changed_at INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE bookmarks ADD COLUMN gone INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE bookmarks ADD COLUMN sent_by TEXT NOT NULL DEFAULT ''",
		// The owner chose the copy's reading places over newer ones.
		"ALTER TABLE restored ADD COLUMN places INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE inner_mounts ADD COLUMN linked INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE series ADD COLUMN publisher TEXT",
		"ALTER TABLE series ADD COLUMN year INTEGER",
		"ALTER TABLE reader_settings ADD COLUMN page_animation TEXT NOT NULL DEFAULT 'slide'",
		"ALTER TABLE reader_settings ADD COLUMN zoom_lock INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE chapters ADD COLUMN source TEXT NOT NULL DEFAULT 'user'",
		"ALTER TABLE chapters ADD COLUMN confidence TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE chapters ADD COLUMN confirmed INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE issues ADD COLUMN format TEXT",
		"ALTER TABLE issues ADD COLUMN writer TEXT",
		"ALTER TABLE issues ADD COLUMN penciller TEXT",
		"ALTER TABLE reading_progress ADD COLUMN read_at INTEGER",
		"ALTER TABLE reader_settings ADD COLUMN tap_zone_layout TEXT",
		"ALTER TABLE reader_settings ADD COLUMN page_fit TEXT NOT NULL DEFAULT 'fitScreen'",
		"ALTER TABLE reader_settings ADD COLUMN keep_screen_on INTEGER NOT NULL DEFAULT 1",
		"ALTER TABLE reader_settings ADD COLUMN volume_keys INTEGER NOT NULL DEFAULT 1",
		"ALTER TABLE reader_settings ADD COLUMN zoom_mode TEXT NOT NULL DEFAULT 'off'",
		"ALTER TABLE reader_settings ADD COLUMN panel_dim INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE reader_settings ADD COLUMN sleep_warning_sec INTEGER NOT NULL DEFAULT 60",
		// SQLite forbids a CURRENT_TIMESTAMP default on ADD COLUMN, so add it
		// nullable and backfill below. New series get their true add-time from
		// the scanner; pre-existing rows have no recoverable add-date (the CBZ
		// conversion rewrote every file mtime), so stamp them with the epoch as
		// a "pre-tracking / unknown" sentinel — this keeps them out of the
		// recently-added window so they never falsely show as new.
		"ALTER TABLE series ADD COLUMN created_at DATETIME",
		"ALTER TABLE issue_enrichment ADD COLUMN creators TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE series_enrichment ADD COLUMN genre TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE series_enrichment ADD COLUMN gcd_series_id INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE series_enrichment ADD COLUMN secondary_source TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE issue_enrichment ADD COLUMN page_count REAL NOT NULL DEFAULT 0",
		"ALTER TABLE issue_enrichment ADD COLUMN characters TEXT NOT NULL DEFAULT '[]'",
		// JSON array of column names the user edited by hand; enrichment upserts keep them.
		"ALTER TABLE series_enrichment ADD COLUMN manual_fields TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE issue_enrichment ADD COLUMN manual_fields TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE series_match ADD COLUMN confirmed_by TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE series_enrichment ADD COLUMN volume_name TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE story_arcs ADD COLUMN source TEXT NOT NULL DEFAULT 'mylar'",
		"ALTER TABLE story_arcs ADD COLUMN publisher TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE story_arcs ADD COLUMN start_year INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE story_arcs ADD COLUMN end_year INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE story_arcs ADD COLUMN description TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE story_arcs ADD COLUMN description_fetched_at INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE story_arcs ADD COLUMN description_version INTEGER NOT NULL DEFAULT 0",
		// Where a user-made list is among the others.
		"ALTER TABLE story_arcs ADD COLUMN position INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE page_flags ADD COLUMN reason TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE page_flags ADD COLUMN zoom TEXT NOT NULL DEFAULT ''",
		// The file's size in bytes, 0 = not noted yet. With the name it tells a
		// comic again after its folder was renamed or moved.
		"ALTER TABLE issues ADD COLUMN size INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE issue_file_dates ADD COLUMN title TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE issue_file_dates ADD COLUMN summary TEXT NOT NULL DEFAULT ''",
		// issues.size when the file was read; -1 = only its date was.
		"ALTER TABLE issue_file_dates ADD COLUMN size INTEGER NOT NULL DEFAULT -1",
		// The library folder a comic is in when that isn't its series': Issue.Root.
		"ALTER TABLE issues ADD COLUMN root TEXT NOT NULL DEFAULT ''",
		// When the file was last changed, in ms, 0 = not noted yet: tagging a
		// comic can leave its size as it was.
		"ALTER TABLE issues ADD COLUMN mtime INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE issue_file_dates ADD COLUMN mtime INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE issue_file_dates ADD COLUMN number TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE issue_file_dates ADD COLUMN genre TEXT NOT NULL DEFAULT ''",
		// Why the comic can't be read, '' = it can, NULL = not looked at yet.
		"ALTER TABLE issue_file_dates ADD COLUMN problem TEXT",
		// ComicVine's numbers in the comic's own details, 0 = none, NULL = not
		// looked for yet.
		"ALTER TABLE issue_file_dates ADD COLUMN vine_issue INTEGER",
		"ALTER TABLE issue_file_dates ADD COLUMN vine_volume INTEGER NOT NULL DEFAULT 0",
		// How many pages the file has, 0 = can't tell, NULL = not counted yet.
		"ALTER TABLE issue_file_dates ADD COLUMN pages INTEGER",
		// The story arcs the comic names, as JSON (store/filearcs.go), NULL = not
		// looked for yet.
		"ALTER TABLE issue_file_dates ADD COLUMN arcs TEXT",
		"ALTER TABLE issue_file_dates ADD COLUMN series TEXT NOT NULL DEFAULT ''",
		"CREATE INDEX IF NOT EXISTS idx_issue_file_problem ON issue_file_dates(problem) WHERE problem <> ''",
		// Who is in the comic according to its own details, as JSON lists, NULL = not
		// looked for yet.
		"ALTER TABLE issue_file_dates ADD COLUMN characters TEXT",
		"ALTER TABLE issue_file_dates ADD COLUMN teams TEXT",
		// Who someone typed for the issue, as JSON by job (store/people.go).
		"ALTER TABLE issue_enrichment ADD COLUMN people TEXT NOT NULL DEFAULT ''",
		// What is kept in and above a series' folder (store/folder_facts.go).
		"ALTER TABLE series ADD COLUMN folder_name TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE series ADD COLUMN folder_publisher TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE series ADD COLUMN folder_year INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE series ADD COLUMN folder_description TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE series ADD COLUMN folder_stamp TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE series ADD COLUMN above_publisher TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE series ADD COLUMN cover_file TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE series ADD COLUMN cover_stamp TEXT NOT NULL DEFAULT ''",
		// 1 = someone typed the name, which may be the one the folder gives.
		"ALTER TABLE series ADD COLUMN name_typed INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE enrichment_state ADD COLUMN refresh_tries INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE enrichment_state ADD COLUMN looked_for TEXT NOT NULL DEFAULT ''",
		// Why looking the series up was given up (GiveUpEnrichment), '' when it wasn't.
		"ALTER TABLE enrichment_state ADD COLUMN failure TEXT NOT NULL DEFAULT ''",
		// What LCS wrote into a comic's file last, as JSON by field.
		"ALTER TABLE metadata_writeback ADD COLUMN wrote TEXT NOT NULL DEFAULT ''",
		// The file as LCS left it, once the comic was kept as it was before.
		"ALTER TABLE metadata_writeback ADD COLUMN left_size INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE metadata_writeback ADD COLUMN left_mtime INTEGER NOT NULL DEFAULT 0",
		// 1 = readers don't get to see the series (store/hidden.go), and when it was
		// last shown again, in unix seconds.
		"ALTER TABLE series ADD COLUMN hidden INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE series ADD COLUMN shown_again INTEGER NOT NULL DEFAULT 0",
		"CREATE INDEX IF NOT EXISTS idx_series_hidden ON series(id) WHERE hidden <> 0",
		// "any" = a series is in the list when one of its rules fits.
		"ALTER TABLE smart_filters ADD COLUMN matching TEXT NOT NULL DEFAULT 'all'",
		// A series the user made one with another, and the annuals that went along
		// with it (store/shown_together.go). joined is 2 when the user had said
		// before that the series stays by itself.
		"ALTER TABLE series_annuals ADD COLUMN joined INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE series_annuals ADD COLUMN through_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE removed_annuals ADD COLUMN joined INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE removed_annuals ADD COLUMN through_id TEXT NOT NULL DEFAULT ''",
		// The comic whose cover someone picked for the series, '' = the usual one.
		"ALTER TABLE series ADD COLUMN chosen_cover TEXT NOT NULL DEFAULT ''",
		"CREATE INDEX IF NOT EXISTS idx_series_chosen_cover ON series(chosen_cover) WHERE chosen_cover <> ''",
		// When a place that is older than that was given to devices, in unix seconds.
		"ALTER TABLE reading_progress ADD COLUMN sent_at INTEGER NOT NULL DEFAULT 0",
	}
	for _, stmt := range alters {
		if err := addColumn(db, stmt, nil); err != nil {
			return err
		}
	}
	// What a comic that was cut off had (partial_pages.go). Before, such a comic
	// was called damaged, or (a CBR) complete, so those are looked at again.
	if err := addColumn(db, "ALTER TABLE issue_file_dates ADD COLUMN partial_pages TEXT NOT NULL DEFAULT ''", func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE issue_file_dates SET problem = NULL
			WHERE problem = 'damaged' OR issue_id IN (SELECT id FROM issues WHERE filename LIKE '%.cbr')`)
		return err
	}); err != nil {
		return err
	}
	// Which comics are new (tracking.go). Those of a library from before stay 0,
	// or an update would call all of them new.
	if err := addColumn(db, "ALTER TABLE issues ADD COLUMN added_at INTEGER NOT NULL DEFAULT 0", func(tx *sql.Tx) error {
		_, err := tx.Exec(startTracking + ` WHERE EXISTS (SELECT 1 FROM series)`)
		return err
	}); err != nil {
		return err
	}
	// Issues that landed in a matched series before this column existed were
	// never looked up. Added once, so this runs once.
	if err := addColumn(db, "ALTER TABLE enrichment_state ADD COLUMN refresh_at INTEGER NOT NULL DEFAULT 0", refreshOldMatches); err != nil {
		return err
	}
	if err := once(db, "renew_running", renewRunning); err != nil {
		return err
	}
	for _, stmt := range []string{
		"UPDATE series SET created_at = '1970-01-01 00:00:00' WHERE created_at IS NULL",
		"UPDATE series_match SET confirmed_by = 'human' WHERE state = 'confirmed' AND confirmed_by = ''",
		// Lift the old bubble_zoom flag into zoom_mode once. Idempotent: Upsert keeps
		// panel_detection equal to zoom_mode == 'bubbles', so a row later set to off
		// or panels has panel_detection 0 and is left alone.
		"UPDATE reader_settings SET zoom_mode = 'bubbles' WHERE panel_detection = 1 AND zoom_mode = 'off'",
	} {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}

	if err := backfillPublishers(db); err != nil {
		return err
	}

	if err := noteTyped(db); err != nil {
		return err
	}

	if err := backfillCollectionNumbers(db); err != nil {
		return err
	}

	if err := backfillAnnualFormats(db); err != nil {
		return err
	}

	var renumbered int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'issues_in_order'`).Scan(&renumbered); err != nil {
		return err
	}
	if renumbered == 0 { // once: a number taken out by hand stays out
		if err := renumberLibrary(db); err != nil {
			return err
		}
		if _, err := db.Exec(`CREATE TABLE issues_in_order (done INTEGER)`); err != nil {
			return err
		}
	}

	if err := once(db, "tidy_names", tidyLibrary); err != nil {
		return err
	}

	if err := once(db, "reread_numbers", rereadNumbers); err != nil {
		return err
	}
	if err := once(db, "unusual_numbers", rereadUnusualNumbers); err != nil {
		return err
	}
	if err := once(db, "retry_failed_chapters", retryFailedChapters); err != nil {
		return err
	}
	if err := once(db, "paragraphs_sent", resendParagraphs); err != nil {
		return err
	}
	if err := once(db, "volume_issues", rereadVolumeIssues); err != nil {
		return err
	}
	if err := once(db, "series_in_details", rereadVagueFolders); err != nil {
		return err
	}
	if err := once(db, "repair_places", repairPlaces); err != nil {
		return err
	}
	if err := once(db, "repair_ahead", repairAhead); err != nil {
		return err
	}
	if err := once(db, "sessions_once", dropRepeatedSessions); err != nil {
		return err
	}
	if err := once(db, "plain_credits", plainCredits); err != nil {
		return err
	}
	if err := once(db, "separate_books", askAboutBooks); err != nil {
		return err
	}
	if err := once(db, "lists_seen", seedListsSeen); err != nil {
		return err
	}
	if err := noteStart(db, time.Now().UnixMilli()); err != nil {
		return err
	}

	// Seed default rename templates (idempotent).
	_, err = db.Exec(`INSERT OR IGNORE INTO rename_templates(format, template) VALUES
		('single',  '{series} #{number:03} ({year})'),
		('annual',  '{series} Annual #{number:03} ({year})'),
		('one-shot','{series} #{number:03} ({year})'),
		('tpb',     '{series} Vol. {number} - {title} ({year})'),
		('hc',      '{series} Vol. {number} - {title} ({year})'),
		('omnibus', '{series} Omnibus Vol. {number} - {title} ({year})'),
		('default', '{series} #{number:03}')`)
	return err
}

// addColumn runs an ALTER TABLE ADD COLUMN, or a statement that does nothing the
// second time. One whose column is already there is fine; any other error is the
// caller's: a server that goes on without a column fails later, in ways nobody
// can explain. after runs only with a column that is new, in the same
// transaction, so a stop in between can't leave the one without the other.
func addColumn(db *sql.DB, stmt string, after func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(stmt); err != nil {
		if strings.Contains(err.Error(), "duplicate column name") {
			return nil
		}
		return fmt.Errorf("%s: %w", stmt, err)
	}
	if after != nil {
		if err := after(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Done and MarkDone are once for what needs more than the library file.
func (s *Store) Done(name string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM migrations WHERE name = ?`, name).Scan(&n)
	return n > 0, err
}

func (s *Store) MarkDone(name string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO migrations (name, done_at) VALUES (?, ?)`, name, time.Now().Unix())
	return err
}

// once does something to a library the first time a version that has it starts.
func once(db *sql.DB, name string, do func(*sql.DB) error) error {
	var done int
	if err := db.QueryRow(`SELECT COUNT(*) FROM migrations WHERE name = ?`, name).Scan(&done); err != nil || done > 0 {
		return err
	}
	if err := do(db); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO migrations (name, done_at) VALUES (?, ?)`, name, time.Now().Unix())
	return err
}

// migrateAnnounced creates announced_issues — issue ids a "New issues ready"
// push already covered — seeded with every issue already in the library, so
// the upgrade itself announces nothing. Create and seed share one
// transaction: an empty table left by a crash in between would announce the
// whole library. No FK: ids migrate with comicIDTables; rows of deleted
// issues linger harmlessly so a file that reappears is not news again.
func migrateAnnounced(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='announced_issues'`).Scan(&n); err != nil || n > 0 {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE announced_issues (comic_id TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO announced_issues(comic_id) SELECT id FROM issues`); err != nil {
		return err
	}
	return tx.Commit()
}
