package store

import (
	"database/sql"
	"errors"
	"time"
)

// KOReader sync (kosync) tables.
//
//   - kosync_documents maps a library comic to KOReader's two document
//     digests (binary partial-MD5 and filename MD5), plus the file size and
//     mtime the binary digest was computed from.
//   - kosync_aliases keeps the digests a comic had before: a copy on an e-reader
//     stays as it was when the comic is renamed or gets its details written in.
//   - kosync_progress keeps the raw record KOReader last pushed per document
//     (its progress string, device, timestamp), so GET returns exactly what
//     KOReader sent. Gutter's own reading_progress stays the source of truth
//     for the app; kosync writes are mirrored into it.
//   - kosync_held is the last push of a device that was not believed, because it
//     may be from before a newer place (see kosyncHold in the server).
const kosyncSchema = `
	CREATE TABLE IF NOT EXISTS kosync_documents (
		comic_id        TEXT PRIMARY KEY,
		binary_digest   TEXT NOT NULL,
		filename_digest TEXT NOT NULL,
		size            INTEGER NOT NULL,
		mtime           INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_kosync_documents_binary ON kosync_documents(binary_digest);
	CREATE INDEX IF NOT EXISTS idx_kosync_documents_filename ON kosync_documents(filename_digest);

	CREATE TABLE IF NOT EXISTS kosync_aliases (
		digest   TEXT PRIMARY KEY,
		comic_id TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS kosync_progress (
		document   TEXT PRIMARY KEY,
		comic_id   TEXT NOT NULL DEFAULT '',
		progress   TEXT NOT NULL,
		percentage REAL NOT NULL,
		device     TEXT NOT NULL,
		device_id  TEXT NOT NULL DEFAULT '',
		timestamp  INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS kosync_held (
		comic_id  TEXT NOT NULL,
		device    TEXT NOT NULL,
		device_id TEXT NOT NULL,
		page      INTEGER NOT NULL,
		at        INTEGER NOT NULL, -- unix ms
		PRIMARY KEY (comic_id, device, device_id)
	);
`

// keepDigests keeps the digests of the comic ?1 as aliases of ?2.
const keepDigests = `INSERT OR REPLACE INTO kosync_aliases (digest, comic_id)
	SELECT binary_digest, ?2 FROM kosync_documents WHERE comic_id = ?1
	UNION SELECT filename_digest, ?2 FROM kosync_documents WHERE comic_id = ?1`

// KosyncDocument is one comic's KOReader digests.
type KosyncDocument struct {
	ComicID        string
	BinaryDigest   string
	FilenameDigest string
	Size           int64
	MTime          int64 // unix seconds
}

// UpsertKosyncDocument records (or refreshes) a comic's digests.
func (s *Store) UpsertKosyncDocument(d KosyncDocument) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(keepDigests, d.ComicID, d.ComicID); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO kosync_documents (comic_id, binary_digest, filename_digest, size, mtime)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(comic_id) DO UPDATE SET
			binary_digest = excluded.binary_digest,
			filename_digest = excluded.filename_digest,
			size = excluded.size,
			mtime = excluded.mtime
	`, d.ComicID, d.BinaryDigest, d.FilenameDigest, d.Size, d.MTime); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM kosync_aliases WHERE comic_id = ? AND digest IN (?, ?)`,
		d.ComicID, d.BinaryDigest, d.FilenameDigest); err != nil {
		return err
	}
	return tx.Commit()
}

// ListKosyncDocuments returns every indexed comic keyed by comic id.
func (s *Store) ListKosyncDocuments() (map[string]KosyncDocument, error) {
	rows, err := s.db.Query(`SELECT comic_id, binary_digest, filename_digest, size, mtime FROM kosync_documents`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]KosyncDocument{}
	for rows.Next() {
		var d KosyncDocument
		if err := rows.Scan(&d.ComicID, &d.BinaryDigest, &d.FilenameDigest, &d.Size, &d.MTime); err != nil {
			return nil, err
		}
		out[d.ComicID] = d
	}
	return out, rows.Err()
}

// ComicIDsForKosyncDigest returns the comics whose binary or filename digest
// equals digest, binary matches first. Several comics can share a filename
// digest (same base name in two folders) or, for byte-identical files, a
// binary digest.
func (s *Store) ComicIDsForKosyncDigest(digest string) ([]string, error) {
	rows, err := s.db.Query(`
		SELECT comic_id FROM kosync_documents
		WHERE binary_digest = ? OR filename_digest = ?
		ORDER BY (binary_digest = ?) DESC, comic_id
	`, digest, digest, digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ComicIDForKosyncAlias returns the comic that had digest before, "" for none.
func (s *Store) ComicIDForKosyncAlias(digest string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT comic_id FROM kosync_aliases WHERE digest = ?`, digest).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// DeleteKosyncDocument forgets a comic's digests (file gone or renamed).
func (s *Store) DeleteKosyncDocument(comicID string) error {
	_, err := s.db.Exec(`DELETE FROM kosync_documents WHERE comic_id = ?`, comicID)
	return err
}

// KosyncProgress is the raw record KOReader last pushed for a document.
type KosyncProgress struct {
	Document   string
	ComicID    string // "" when the document isn't a library comic
	Progress   string
	Percentage float64
	Device     string
	DeviceID   string
	Timestamp  time.Time
}

// UpsertKosyncProgress stores KOReader's latest record for a document.
func (s *Store) UpsertKosyncProgress(p KosyncProgress) error {
	_, err := s.db.Exec(`
		INSERT INTO kosync_progress (document, comic_id, progress, percentage, device, device_id, timestamp)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(document) DO UPDATE SET
			comic_id = excluded.comic_id,
			progress = excluded.progress,
			percentage = excluded.percentage,
			device = excluded.device,
			device_id = excluded.device_id,
			timestamp = excluded.timestamp
	`, p.Document, p.ComicID, p.Progress, p.Percentage, p.Device, p.DeviceID, p.Timestamp.Unix())
	return err
}

// GetKosyncProgress returns the stored record for document, or ErrNotFound.
func (s *Store) GetKosyncProgress(document string) (*KosyncProgress, error) {
	var p KosyncProgress
	var ts int64
	err := s.db.QueryRow(`
		SELECT document, comic_id, progress, percentage, device, device_id, timestamp
		FROM kosync_progress WHERE document = ?
	`, document).Scan(&p.Document, &p.ComicID, &p.Progress, &p.Percentage, &p.Device, &p.DeviceID, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.Timestamp = time.Unix(ts, 0).UTC()
	return &p, nil
}

// KosyncHeld is a place a device pushed that was not believed.
type KosyncHeld struct {
	ComicID, Device, DeviceID string
	Page                      int
	At                        time.Time
}

// HoldKosync keeps h in place of what was held of the device for the comic.
func (s *Store) HoldKosync(h KosyncHeld) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO kosync_held (comic_id, device, device_id, page, at) VALUES (?, ?, ?, ?, ?)`,
		h.ComicID, h.Device, h.DeviceID, h.Page, h.At.UnixMilli())
	return err
}

// GetKosyncHeld returns what is held of a device for a comic, or ErrNotFound.
func (s *Store) GetKosyncHeld(comicID, device, deviceID string) (*KosyncHeld, error) {
	h := KosyncHeld{ComicID: comicID, Device: device, DeviceID: deviceID}
	var at int64
	err := s.db.QueryRow(`SELECT page, at FROM kosync_held WHERE comic_id = ? AND device = ? AND device_id = ?`,
		comicID, device, deviceID).Scan(&h.Page, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	h.At = time.UnixMilli(at)
	return &h, err
}

// DropKosyncHeld forgets what is held of a device for a comic.
func (s *Store) DropKosyncHeld(comicID, device, deviceID string) error {
	_, err := s.db.Exec(`DELETE FROM kosync_held WHERE comic_id = ? AND device = ? AND device_id = ?`, comicID, device, deviceID)
	return err
}
