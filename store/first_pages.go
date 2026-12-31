package store

import (
	"database/sql"
	"errors"
)

// The fingerprint of each comic's first page, which is what the matching data file
// knows comics by, so that a match run needn't open them all again. It counts only
// while the file is as it was. ” is a comic without a page to tell by.
const firstPagesSchema = `
	CREATE TABLE IF NOT EXISTS first_pages (
		issue_id TEXT PRIMARY KEY REFERENCES issues(id) ON DELETE CASCADE,
		size     INTEGER NOT NULL,
		mtime    INTEGER NOT NULL,             -- ms
		md5      TEXT NOT NULL
	);`

// FirstPage is what was kept for a comic whose file is as f says.
func (s *Store) FirstPage(issueID string, f FileStamp) (md5 string, ok bool, err error) {
	err = s.db.QueryRow(`SELECT md5 FROM first_pages WHERE issue_id = ? AND size = ? AND mtime = ?`, issueID, f.Size, f.MTime).Scan(&md5)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return md5, err == nil, err
}

// KeepFirstPage keeps it. A comic that is gone meanwhile is left out.
func (s *Store) KeepFirstPage(issueID string, f FileStamp, md5 string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO first_pages (issue_id, size, mtime, md5) SELECT id, ?, ?, ? FROM issues WHERE id = ?`,
		f.Size, f.MTime, md5, issueID)
	return err
}
