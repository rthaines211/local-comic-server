package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// What ComicVine says about one issue that its lists of a volume's issues leave
// out: who made it and which stories it is part of. That takes a request for each
// issue, so it is kept under ComicVine's own number, and a match that is taken off
// and put back doesn't ask again.
const vineIssuesSchema = `
	CREATE TABLE IF NOT EXISTS vine_issues (
		id         INTEGER PRIMARY KEY,
		creators   TEXT NOT NULL DEFAULT '[]',
		arcs       TEXT NOT NULL DEFAULT '[]',
		fetched_at INTEGER NOT NULL -- unix ms
	);
	CREATE INDEX IF NOT EXISTS idx_issue_enrichment_vine ON issue_enrichment(comicvine_issue_id);`

// VineArc is a story arc by ComicVine's number of it.
type VineArc struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type VineIssue struct {
	ID        int64
	Creators  []Creator
	Arcs      []VineArc
	FetchedAt int64 // unix ms
}

func (s *Store) GetVineIssue(id int64) (*VineIssue, error) {
	v := VineIssue{ID: id}
	var creators, arcs string
	err := s.db.QueryRow(`SELECT creators, arcs, fetched_at FROM vine_issues WHERE id = ?`, id).Scan(&creators, &arcs, &v.FetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal([]byte(creators), &v.Creators) != nil || json.Unmarshal([]byte(arcs), &v.Arcs) != nil {
		return nil, ErrNotFound // asked again
	}
	return &v, nil
}

// SaveVineIssue keeps what ComicVine says about an issue, and gives its people to
// every comic that is matched to it. changed is those that had others before.
func (s *Store) SaveVineIssue(v VineIssue) (changed []string, err error) {
	creators, err := json.Marshal(append([]Creator{}, v.Creators...))
	if err != nil {
		return nil, err
	}
	arcs, err := json.Marshal(append([]VineArc{}, v.Arcs...))
	if err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO vine_issues (id, creators, arcs, fetched_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET creators = excluded.creators, arcs = excluded.arcs, fetched_at = excluded.fetched_at`,
		v.ID, string(creators), string(arcs), v.FetchedAt); err != nil {
		return nil, err
	}
	if len(v.Creators) > 0 { // nobody named yet is no reason to forget who was
		if changed, err = queryStrings(tx, `SELECT issue_id FROM issue_enrichment WHERE comicvine_issue_id = ? AND creators <> ?`, v.ID, string(creators)); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE issue_enrichment SET creators = ? WHERE comicvine_issue_id = ?`, string(creators), v.ID); err != nil {
			return nil, err
		}
	}
	return changed, tx.Commit()
}

// An issue that ComicVine had only just got when it was asked about is asked about
// once more, vineSettles after that: people and stories are filled in later.
const (
	vineSettles = 30 * 24 * time.Hour
	vineNew     = 60 // days
)

// ListVineIssuesToAsk is up to limit of ComicVine's numbers of the library's issues
// whose people and stories aren't known: those someone is reading first, then the
// ones that came last.
func (s *Store) ListVineIssuesToAsk(now time.Time, limit int) ([]int64, error) {
	rows, err := s.db.Query(`
		SELECT e.comicvine_issue_id FROM issue_enrichment e
		JOIN issues i ON i.id = e.issue_id
		JOIN series s ON s.id = i.series_id
		LEFT JOIN vine_issues v ON v.id = e.comicvine_issue_id
		LEFT JOIN (SELECT i2.series_id, MAX(p.updated_at) AS at FROM reading_progress p
			JOIN issues i2 ON i2.id = p.comic_id GROUP BY i2.series_id) r ON r.series_id = i.series_id
		WHERE e.comicvine_issue_id > 0 AND (v.id IS NULL OR v.fetched_at < ?1 AND e.cover_date <> ''
			AND e.cover_date > date(v.fetched_at / 1000, 'unixepoch', '-' || ?2 || ' days'))
		GROUP BY e.comicvine_issue_id
		ORDER BY v.id IS NOT NULL, MAX(r.at) DESC, MAX(s.created_at) DESC, MIN(i.series_id), MIN(i.position)
		LIMIT ?3`, now.Add(-vineSettles).UnixMilli(), vineNew, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// VineArcCredits is which stories the library's issues are part of, as far as
// ComicVine was asked.
func (s *Store) VineArcCredits() ([]CVArcCredit, error) {
	rows, err := s.db.Query(`SELECT v.id, v.arcs FROM vine_issues v
		WHERE v.arcs <> '[]' AND EXISTS (SELECT 1 FROM issue_enrichment e WHERE e.comicvine_issue_id = v.id) ORDER BY v.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CVArcCredit
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var arcs []VineArc
		_ = json.Unmarshal([]byte(raw), &arcs)
		for _, a := range arcs {
			out = append(out, CVArcCredit{CVIssueID: id, ArcID: a.ID, ArcName: a.Name})
		}
	}
	return out, rows.Err()
}

// OldArcCredits is which stories the library's issues are in by the story arcs LCS
// has, for the issues ComicVine wasn't asked about: a matching data file that isn't
// there any more told it.
func (s *Store) OldArcCredits() ([]CVArcCredit, error) {
	rows, err := s.db.Query(`SELECT e.comicvine_issue_id, CAST(a.cv_arc_id AS INTEGER), a.name
		FROM story_arcs a JOIN story_arc_issues ai ON ai.arc_id = a.id JOIN issue_enrichment e ON e.issue_id = ai.issue_id
		WHERE a.source = 'comicvine' AND e.comicvine_issue_id > 0
			AND NOT EXISTS (SELECT 1 FROM vine_issues v WHERE v.id = e.comicvine_issue_id)
		ORDER BY a.id, ai.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CVArcCredit
	for rows.Next() {
		var c CVArcCredit
		if err := rows.Scan(&c.CVIssueID, &c.ArcID, &c.ArcName); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
