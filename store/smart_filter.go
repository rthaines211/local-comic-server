package store

import (
	"database/sql"
	"errors"
	"time"
)

type SmartFilter struct {
	ID         int       `json:"id"`
	Name       string    `json:"name"`
	Icon       string    `json:"icon"`
	Color      string    `json:"color"`
	Conditions string    `json:"conditions"`
	Match      string    `json:"match"` // MatchAll or MatchAny of the conditions
	Position   int       `json:"position"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

const (
	MatchAll = "all"
	MatchAny = "any"
)

func (s *Store) CreateSmartFilter(name, icon, color, conditions, match string) (int64, error) {
	var maxPos int
	s.db.QueryRow("SELECT COALESCE(MAX(position), -1) FROM smart_filters").Scan(&maxPos)
	result, err := s.db.Exec(`
		INSERT INTO smart_filters (name, icon, color, conditions, matching, position)
		VALUES (?, ?, ?, ?, COALESCE(NULLIF(?, ''), 'all'), ?)
	`, name, icon, color, conditions, match, maxPos+1)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (s *Store) GetSmartFilter(id int) (*SmartFilter, error) {
	var sf SmartFilter
	err := s.db.QueryRow(`
		SELECT id, name, icon, color, conditions, matching, position, created_at, updated_at
		FROM smart_filters WHERE id = ?
	`, id).Scan(&sf.ID, &sf.Name, &sf.Icon, &sf.Color, &sf.Conditions, &sf.Match, &sf.Position, &sf.CreatedAt, &sf.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sf, nil
}

func (s *Store) ListSmartFilters() ([]SmartFilter, error) {
	rows, err := s.db.Query(`
		SELECT id, name, icon, color, conditions, matching, position, created_at, updated_at
		FROM smart_filters ORDER BY position ASC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []SmartFilter
	for rows.Next() {
		var sf SmartFilter
		if err := rows.Scan(&sf.ID, &sf.Name, &sf.Icon, &sf.Color, &sf.Conditions, &sf.Match,
			&sf.Position, &sf.CreatedAt, &sf.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, sf)
	}
	return list, rows.Err()
}

// UpdateSmartFilter leaves match as it was when it is "": an app from
// before there was one doesn't send it.
func (s *Store) UpdateSmartFilter(id int, name, icon, color, conditions, match string) error {
	_, err := s.db.Exec(`
		UPDATE smart_filters SET name = ?, icon = ?, color = ?, conditions = ?,
		       matching = COALESCE(NULLIF(?, ''), matching), updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, name, icon, color, conditions, match, id)
	return err
}

func (s *Store) DeleteSmartFilter(id int) error {
	_, err := s.db.Exec("DELETE FROM smart_filters WHERE id = ?", id)
	return err
}

// RestoreSmartFilter puts back a deleted list as it was, its id and its place
// among the others included. ErrExists when it is there.
func (s *Store) RestoreSmartFilter(f SmartFilter) error {
	res, err := s.db.Exec(`
		INSERT OR IGNORE INTO smart_filters (id, name, icon, color, conditions, matching, position, created_at)
		VALUES (?, ?, ?, ?, ?, COALESCE(NULLIF(?, ''), 'all'), ?, ?)
	`, f.ID, f.Name, f.Icon, f.Color, f.Conditions, f.Match, f.Position, f.CreatedAt)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrExists
	}
	return nil
}
