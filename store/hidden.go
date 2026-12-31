package store

import (
	"database/sql"
	"errors"
)

// A hidden series keeps its files, its places in reading, its lists and its
// match, and goes on being scanned. Only readers don't get to see it: everything
// that lists series, issues or places for a person leaves out hiddenSeries.

// hiddenSeries is the ids of the hidden series, and of the annuals shown in one.
const hiddenSeries = `(SELECT id FROM series WHERE hidden <> 0
	UNION SELECT annual_id FROM series_annuals WHERE parent_id IN (SELECT id FROM series WHERE hidden <> 0))`

// notHiddenComic is a condition on a table that has comic_id.
const notHiddenComic = `comic_id NOT IN (SELECT id FROM issues WHERE series_id IN ` + hiddenSeries + `)`

// ErrShownInside is why SetSeriesHidden refuses a series of annuals that is
// shown in another one.
var ErrShownInside = errors.New("this series is shown inside another one")

// HiddenSeriesIDs is hiddenSeries as a set.
func (s *Store) HiddenSeriesIDs() (map[string]bool, error) {
	ids, err := s.listIDs(hiddenSeries[1 : len(hiddenSeries)-1])
	return setOf(ids), err
}

// ListHiddenSeries returns the series that were hidden, with their annuals
// counted in, by name.
func (s *Store) ListHiddenSeries() ([]Series, error) {
	list, err := s.ListSeries()
	if err != nil {
		return nil, err
	}
	hidden, err := s.HiddenSeriesIDs()
	if err != nil || len(hidden) == 0 {
		return nil, err
	}
	var some []Series
	for _, sr := range list {
		if hidden[sr.ID] {
			some = append(some, sr)
		}
	}
	return s.foldAnnuals(some)
}

// SetSeriesHidden hides series from readers, or shows them again: all of ids, or
// with an error none. Devices hear of it with their next sync, places and lists
// included.
func (s *Store) SetSeriesHidden(ids []string, hidden bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if err := setHiddenTx(tx, currentID(tx, movedSeries, id), hidden); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func setHiddenTx(tx *sql.Tx, id string, hidden bool) error {
	var was, inside bool
	err := tx.QueryRow(`SELECT hidden <> 0, EXISTS (SELECT 1 FROM series_annuals WHERE annual_id = series.id AND COALESCE(parent_id, '') <> '')
		FROM series WHERE id = ?`, id).Scan(&was, &inside)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	case was == hidden:
		return nil
	case hidden && inside:
		return ErrShownInside
	}
	q := `UPDATE series SET hidden = 0, updated_at = CURRENT_TIMESTAMP, shown_again = CAST(strftime('%s', 'now') AS INTEGER) WHERE id = ?`
	if hidden {
		q = `UPDATE series SET hidden = 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?`
	}
	for _, q := range []string{
		q,
		`UPDATE queues SET updated_at = CURRENT_TIMESTAMP WHERE id IN (SELECT queue_id FROM queue_series WHERE series_id = ?)`,
		`UPDATE collections SET updated_at = CURRENT_TIMESTAMP WHERE id IN (SELECT collection_id FROM collection_series WHERE series_id = ?)`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}

// keepHidden puts the hidden series of a list back where they were in it: a
// device that sends the list doesn't know of them.
func keepHidden(tx *sql.Tx, items, ours []string) ([]string, error) {
	ids, err := idsTx(tx, hiddenSeries[1:len(hiddenSeries)-1])
	if err != nil || len(ids) == 0 {
		return items, err
	}
	hidden, have := setOf(ids), setOf(items)
	return addItems(items, only(ours, func(id string) bool { return hidden[id] || have[id] })), nil
}
