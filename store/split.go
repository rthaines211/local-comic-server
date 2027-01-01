package store

import (
	"slices"
)

// Decided reports whether the user made something of a series that taking it
// apart would lose: a name, an annual choice, or a match or details typed in
// (SeriesClaims).
func (s *Store) Decided(sr *Series) (bool, error) {
	if NameTyped(sr) {
		return true, nil
	}
	c, err := s.SeriesClaims(sr.ID)
	if err != nil || !c.Empty() {
		return true, err
	}
	return s.AnnualChosen(sr.ID)
}

// AnnualChosen reports whether the user said which series an annual of this one
// is in, or that this one is in none.
func (s *Store) AnnualChosen(id string) (chosen bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM series_annuals WHERE set_by = 'user' AND (annual_id = ?1 OR parent_id = ?1))`, id).Scan(&chosen)
	return chosen, err
}

// SeriesPart is a series made of some of another's comics.
type SeriesPart struct {
	Series
	Comics []string // ids, which stay as they are
}

// SplitSeries takes comics out of series from into series of their own, in one
// transaction. All that is kept by comic goes along: reading places, bookmarks,
// issue details, sessions. Each part is in the collections and queues that hold
// from, and "don't match" holds for it too. from stays, with what is left, for
// the scan to drop.
func (s *Store) SplitSeries(from string, parts []SeriesPart) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		if err == nil {
			_, err = tx.Exec(q, args...)
		}
	}
	for _, p := range parts {
		var created any
		if !p.CreatedAt.IsZero() {
			created = p.CreatedAt.UTC()
		}
		// One that the library had as part of from came with it.
		for _, chunk := range chunkIDs(p.Comics) {
			args := []any{from}
			for _, id := range chunk {
				args = append(args, id)
			}
			var had any
			if err == nil {
				err = tx.QueryRow(`SELECT (SELECT created_at FROM series WHERE id = ?1 AND EXISTS (
					SELECT 1 FROM issues WHERE series_id = ?1 AND id IN (`+placeholders(len(chunk))+`)))`, args...).Scan(&had)
			}
			if had != nil {
				created = had
			}
		}
		exec(`INSERT INTO series (id, name, folder_path, issue_count, cover_path, writer, penciller, publisher, year, created_at, hidden)
			VALUES (?, ?, ?, 0, '', '', '', '', 0, COALESCE(?, CURRENT_TIMESTAMP), COALESCE((SELECT hidden FROM series WHERE id = ?), 0))
			ON CONFLICT(id) DO NOTHING`, p.ID, p.Name, p.FolderPath, created, from)
		for _, id := range p.Comics {
			exec(`UPDATE issues SET series_id = ? WHERE id = ? AND series_id = ?`, p.ID, id, from)
			exec(`UPDATE reading_sessions SET series_id = ? WHERE comic_id = ? AND series_id = ?`, p.ID, id, from)
		}
		exec(`INSERT OR IGNORE INTO collection_series (collection_id, series_id, position)
			SELECT collection_id, ?, position FROM collection_series WHERE series_id = ?`, p.ID, from)
		exec(`INSERT OR IGNORE INTO queue_series (queue_id, series_id, position)
			SELECT queue_id, ?, position FROM queue_series WHERE series_id = ?`, p.ID, from)
		exec(copySeriesReader, p.ID, from)
		exec(`INSERT OR IGNORE INTO series_match (series_id, state, dont_match)
			SELECT ?, state, 1 FROM series_match WHERE series_id = ? AND dont_match = 1`, p.ID, from)
	}
	// A client only re-reads a list whose updated_at moved.
	exec(`UPDATE queues SET updated_at = CURRENT_TIMESTAMP WHERE id IN (SELECT queue_id FROM queue_series WHERE series_id = ?)`, from)
	exec(`UPDATE collections SET updated_at = CURRENT_TIMESTAMP WHERE id IN (SELECT collection_id FROM collection_series WHERE series_id = ?)`, from)
	for _, table := range []string{"queue_series", "collection_series"} {
		exec(`DELETE FROM `+table+` WHERE series_id = ?1 AND NOT EXISTS (SELECT 1 FROM issues WHERE series_id = ?1)`, from)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// SpreadSeries lists, for each library folder, the series that have comics in
// it and their own folder in another one.
func (s *Store) SpreadSeries() (map[string][]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT root, series_id FROM issues WHERE root <> '' ORDER BY root, series_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var root, id string
		if err := rows.Scan(&root, &id); err != nil {
			return nil, err
		}
		out[root] = append(out[root], id)
	}
	return out, rows.Err()
}

// SomeOffline reports whether any of a series' comics is in an offline library
// folder, where nothing may open it.
func SomeOffline(seriesFolder string, issues []Issue) bool {
	return FolderOffline(seriesFolder) || slices.ContainsFunc(issues, func(i Issue) bool { return i.Root != "" && RootOffline(i.Root) })
}
