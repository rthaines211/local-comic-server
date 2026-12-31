package store

import (
	"database/sql"
	"path/filepath"
)

// FolderFacts is what a scan finds with a series' comics instead of in them.
// None of it replaces what a person typed or a match says: see shownPublisher.
type FolderFacts struct {
	// From its series.json. Stamp tells which state of the file was read, and is
	// "" without one.
	Name, Publisher, Description string
	Year                         int
	Stamp                        string
	// AbovePublisher is the publisher that a folder above is named after.
	AbovePublisher string
	// Cover is a picture for the series' cover, below its folder.
	Cover, CoverStamp string
}

type factsRow struct {
	FolderFacts
	name  string
	typed bool // someone typed the name
}

func namedFacts(db interface {
	Query(string, ...any) (*sql.Rows, error)
}) (map[string]factsRow, error) {
	rows, err := db.Query(`SELECT id, name, name_typed, folder_name, folder_publisher, folder_description, folder_year, folder_stamp,
		above_publisher, cover_file, cover_stamp FROM series`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]factsRow{}
	for rows.Next() {
		var id string
		var f factsRow
		if err := rows.Scan(&id, &f.name, &f.typed, &f.Name, &f.Publisher, &f.Description, &f.Year, &f.Stamp,
			&f.AbovePublisher, &f.Cover, &f.CoverStamp); err != nil {
			return nil, err
		}
		m[id] = f
	}
	return m, rows.Err()
}

// ListFolderFacts returns the facts of every series, by id.
func (s *Store) ListFolderFacts() (map[string]FolderFacts, error) {
	rows, err := namedFacts(s.db)
	if err != nil {
		return nil, err
	}
	m := make(map[string]FolderFacts, len(rows))
	for id, r := range rows {
		m[id] = r.FolderFacts
	}
	return m, nil
}

// SaveFolderFacts stores the facts of series, by id, and has devices sync those
// that look different for it. A series takes its name from them, unless someone
// typed one.
func (s *Store) SaveFolderFacts(facts map[string]FolderFacts) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	had, err := namedFacts(tx)
	if err != nil {
		return err
	}
	for id, f := range facts {
		was, ok := had[id]
		if !ok {
			continue // it left meanwhile
		}
		if f == was.FolderFacts && (was.typed || f.Name == "" || f.Name == was.name) {
			continue // as nearly all are in every scan
		}
		before, err := scanSeriesRow(tx.QueryRow(seriesSelect+` WHERE s.id = ?`, id))
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		name := before.Name
		switch {
		case was.typed || NameTyped(&before):
		case f.Name != "":
			name = f.Name
		case was.Name != "" && name == was.Name: // its series.json is gone
			name = SeriesName(filepath.Base(before.FolderPath))
		}
		if f == was.FolderFacts && name == before.Name {
			continue
		}
		if _, err := tx.Exec(`UPDATE series SET name = ?, folder_name = ?, folder_publisher = ?, folder_description = ?, folder_year = ?,
			folder_stamp = ?, above_publisher = ?, cover_file = ?, cover_stamp = ? WHERE id = ?`,
			name, f.Name, f.Publisher, f.Description, f.Year, f.Stamp, f.AbovePublisher, f.Cover, f.CoverStamp, id); err != nil {
			return err
		}
		after, err := scanSeriesRow(tx.QueryRow(seriesSelect+` WHERE s.id = ?`, id))
		if err != nil {
			return err
		}
		if after.Name != before.Name || after.Publisher != before.Publisher || after.Year != before.Year || after.Description != before.Description {
			if err := touchTx(tx, id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
