package store

import (
	"database/sql"
	"errors"
)

// What scans found when they compared a comic with the one it is named as a copy
// of ("Saga 001 copy" and "Saga 001"), so that they read both only once.
const copiesSchema = `
	CREATE TABLE IF NOT EXISTS file_copies (
		path     TEXT PRIMARY KEY,
		size     INTEGER NOT NULL,
		mtime    INTEGER NOT NULL,
		original TEXT NOT NULL,
		orig_size  INTEGER NOT NULL,
		orig_mtime INTEGER NOT NULL,
		same     INTEGER NOT NULL
	);`

// FileCopy is a file, the one it may be a copy of, both as they were when they
// were compared, and whether they were the same.
type FileCopy struct {
	Stamp         FileStamp
	Original      string
	OriginalStamp FileStamp
	Same          bool
}

// FileCopyAt is what was found for the file at path, nil for nothing.
func (s *Store) FileCopyAt(path string) (*FileCopy, error) {
	var c FileCopy
	err := s.db.QueryRow(`SELECT size, mtime, original, orig_size, orig_mtime, same FROM file_copies WHERE path = ?`, path).
		Scan(&c.Stamp.Size, &c.Stamp.MTime, &c.Original, &c.OriginalStamp.Size, &c.OriginalStamp.MTime, &c.Same)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &c, err
}

// SaveFileCopy notes it.
func (s *Store) SaveFileCopy(path string, c FileCopy) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO file_copies (path, size, mtime, original, orig_size, orig_mtime, same) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		path, c.Stamp.Size, c.Stamp.MTime, c.Original, c.OriginalStamp.Size, c.OriginalStamp.MTime, c.Same)
	return err
}

// CopyMayGo reports whether a comic that is listed twice can be listed as
// original only: TakeOverComics keeps all there is, unless someone typed details
// for both, or gave the series that the copy alone is in a name or a match.
func (s *Store) CopyMayGo(copied, original string) (bool, error) {
	var typed int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM issue_enrichment WHERE issue_id IN (?, ?) AND manual_fields NOT IN ('', '[]')`,
		copied, original).Scan(&typed); err != nil || typed > 1 {
		return false, err
	}
	var from, to string
	if err := s.db.QueryRow(`SELECT COALESCE((SELECT series_id FROM issues WHERE id = ?), ''), COALESCE((SELECT series_id FROM issues WHERE id = ?), '')`,
		copied, original).Scan(&from, &to); err != nil || from == "" || from == to {
		return err == nil, err
	}
	sr, err := s.GetSeries(from)
	if err != nil {
		return false, err
	}
	claims, err := s.SeriesClaims(from)
	return err == nil && !NameTyped(sr) && claims.Empty(), err
}
