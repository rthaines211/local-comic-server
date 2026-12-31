package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Queue is a named, ordered list of series. Its ID is client-generated (a
// string), so the app can create queues offline and upsert them by ID.
type Queue struct {
	ID        string
	Name      string
	Icon      string
	Color     string
	Position  int
	CreatedAt time.Time
	UpdatedAt time.Time
}

const queueItems = `SELECT series_id FROM queue_series WHERE queue_id = ? ORDER BY position ASC`

func (q Queue) state(seriesIDs []string) ListState {
	return ListState{Name: q.Name, Icon: q.Icon, Color: q.Color, Position: q.Position, Items: seriesIDs}
}

// UpsertQueue creates or replaces a queue and its ordered membership in one
// transaction. seriesIDs is stored in the given order; a series named twice is
// kept once, in its first place.
func (s *Store) UpsertQueue(q Queue, seriesIDs []string) error {
	return s.SaveQueue(q, seriesIDs, ListFrom{})
}

// SaveQueue takes a queue as a device has it now. What others changed since that
// device last had it stays: see mergeList. ErrListDeleted when it is gone.
func (s *Store) SaveQueue(q Queue, seriesIDs []string, from ListFrom) error {
	if q.ID == "" {
		return fmt.Errorf("store: UpsertQueue: queue ID must not be empty")
	}
	if q.Icon == "" {
		q.Icon = "bookmark"
	}
	if q.Color == "" {
		q.Color = "#FFB74D"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var ours *ListState
	var was Queue
	err = tx.QueryRow(`SELECT name, icon, color, position FROM queues WHERE id = ?`, q.ID).Scan(&was.Name, &was.Icon, &was.Color, &was.Position)
	if err == nil {
		ids, err := idsTx(tx, queueItems, q.ID)
		if err != nil {
			return err
		}
		o := was.state(ids)
		ours = &o
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	parents, err := annualParentsTx(tx)
	if err != nil {
		return err
	}
	list, err := mergeFromTx(tx, listQueue, q.ID, from, ours, q.state(seriesIDs), func(id string) string {
		id = currentID(tx, movedSeries, id)
		if p := parents[id]; p != "" && from != (ListFrom{}) {
			return p // devices get it as the series it is shown in
		}
		return id
	})
	if err != nil {
		return err
	}
	if ours != nil {
		if list.Items, err = keepHidden(tx, list.Items, ours.Items); err != nil {
			return err
		}
	}
	q.Name, q.Icon, q.Color, q.Position, seriesIDs = list.Name, list.Icon, list.Color, list.Position, list.Items

	if _, err := tx.Exec(`
		INSERT INTO queues (id, name, icon, color, position, updated_at)
		VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			icon = excluded.icon,
			color = excluded.color,
			position = excluded.position,
			updated_at = CURRENT_TIMESTAMP
	`, q.ID, q.Name, q.Icon, q.Color, q.Position); err != nil {
		return err
	}

	if _, err := tx.Exec(`DELETE FROM queue_series WHERE queue_id = ?`, q.ID); err != nil {
		return err
	}
	seen := make(map[string]bool, len(seriesIDs))
	for _, sid := range seriesIDs {
		if seen[sid] {
			continue
		}
		seen[sid] = true
		if _, err := tx.Exec(`
			INSERT INTO queue_series (queue_id, series_id, position) VALUES (?, ?, ?)
		`, q.ID, sid, len(seen)-1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteQueue(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM queues WHERE id = ?`, id); err != nil {
		return err
	}
	if err := deleteListTx(tx, listQueue, id, time.Now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListQueues() ([]Queue, error) {
	return s.queryQueues(`
		SELECT id, name, icon, color, position, created_at, updated_at
		FROM queues ORDER BY position ASC`)
}

// ListQueuesUpdatedSince returns queues whose updated_at is newer than the
// given unix-seconds watermark. Mirrors ListSeriesUpdatedSince in sync.go.
func (s *Store) ListQueuesUpdatedSince(sinceUnixSec int64) ([]Queue, error) {
	return s.queryQueues(`
		SELECT id, name, icon, color, position, created_at, updated_at
		FROM queues
		WHERE CAST(strftime('%s', updated_at) AS INTEGER) > ?
		ORDER BY position ASC`, sinceUnixSec)
}

func (s *Store) queryQueues(query string, args ...interface{}) ([]Queue, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Queue
	for rows.Next() {
		var q Queue
		if err := rows.Scan(&q.ID, &q.Name, &q.Icon, &q.Color, &q.Position, &q.CreatedAt, &q.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, q)
	}
	return list, rows.Err()
}

func (s *Store) ListQueueSeriesIDs(queueID string) ([]string, error) {
	return s.listIDs(queueItems, queueID)
}

func (s *Store) ListQueueIDs() ([]string, error) {
	return s.listIDs(`SELECT id FROM queues`)
}
