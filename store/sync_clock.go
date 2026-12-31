package store

import "database/sql"

// A device asks a sync for what changed since the server_time it got last. When
// the library file was put back from an older copy, that time is from after the
// copy was made: what the device got then isn't in the library any more, and
// asking for what changed since would never show it.
//
// So the last server_time that was given out is kept in the library. When LCS
// starts, nobody can have one between that time and now, unless it came from a
// library that is gone.
const syncClockSchema = `
	CREATE TABLE IF NOT EXISTS sync_clock (
		one INTEGER PRIMARY KEY CHECK (one = 1),
		at  INTEGER NOT NULL -- unix ms
	);
	-- The times that were never given out: after from_at, up to to_at.
	CREATE TABLE IF NOT EXISTS sync_gaps (
		from_at INTEGER PRIMARY KEY,
		to_at   INTEGER NOT NULL
	);`

// syncGaps is how many are kept, one for each start of LCS with a sync since the
// start before. A device that wasn't here for longer than that gets everything.
const syncGaps = 500

func noteStart(db *sql.DB, now int64) error {
	// Up to the millisecond before this one: a sync can still be answered in
	// this one, and the device with that time isn't from another library.
	for _, q := range []string{
		`INSERT INTO sync_gaps (from_at, to_at) SELECT at, ?1 - 1 FROM sync_clock WHERE at < ?1 - 1
			ON CONFLICT(from_at) DO UPDATE SET to_at = MAX(to_at, excluded.to_at)`,
		`INSERT OR IGNORE INTO sync_clock (one, at) VALUES (1, ?1)`,
	} {
		if _, err := db.Exec(q, now); err != nil {
			return err
		}
	}
	_, err := db.Exec(`DELETE FROM sync_gaps WHERE from_at NOT IN (SELECT from_at FROM sync_gaps ORDER BY from_at DESC LIMIT ?)`, syncGaps)
	return err
}

// GiveSyncTime notes that now is given out as a server_time.
func (s *Store) GiveSyncTime(now int64) error {
	_, err := s.db.Exec(`UPDATE sync_clock SET at = ?1 WHERE at < ?1`, now)
	return err
}

// WentBack reports whether since, the server_time a device got last, came from a
// library newer than this one. now is the time of this sync.
func (s *Store) WentBack(since, now int64) (bool, error) {
	if since <= 0 {
		return false, nil
	}
	if since > now {
		return true, nil
	}
	var back bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM sync_gaps WHERE from_at < ?1 AND to_at >= ?1)
		OR ((SELECT COUNT(*) FROM sync_gaps) >= ?2 AND ?1 < (SELECT MIN(from_at) FROM sync_gaps))`, since, syncGaps).Scan(&back)
	return back, err
}
