package store

// FileDetails is what a comic's own file (its ComicInfo.xml) says about the
// issue. Each is "" when it says nothing.
type FileDetails struct {
	Title, Summary string
	Date           string // YYYY-MM-DD, YYYY-MM or YYYY
}

// issueTitle is an issue's title as it's shown, for a query with
// issue_enrichment as e and issue_file_dates as f: what a person typed, even
// nothing, else what its match says, else what its file says.
const issueTitle = `CASE WHEN COALESCE(e.manual_fields, '') LIKE '%"title"%' THEN e.title
	ELSE COALESCE(NULLIF(e.title, ''), f.title, '') END`

const issueSummary = `CASE WHEN COALESCE(e.manual_fields, '') LIKE '%"summary"%' THEN e.summary
	ELSE COALESCE(NULLIF(e.summary, ''), f.summary, '') END`

// ListIssueDetails is what is shown about a series' issues, by issue id: see
// issueTitle for what wins. ListIssueEnrichmentForSeries has only what a match
// or a person said, and is for what decides or writes.
func (s *Store) ListIssueDetails(seriesID string) (map[string]IssueEnrichment, error) {
	rows, err := s.db.Query(`
		SELECT i.id, COALESCE(e.comicvine_issue_id, 0), `+issueTitle+`, `+issueSummary+`,
		       COALESCE(NULLIF(e.cover_date, ''), f.date, ''),
		       COALESCE(e.page_count, 0), COALESCE(e.characters, '[]'), COALESCE(e.enriched_at, 0)
		FROM issues i
		LEFT JOIN issue_enrichment e ON e.issue_id = i.id
		LEFT JOIN issue_file_dates f ON f.issue_id = i.id
		WHERE i.series_id = ?`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]IssueEnrichment{}
	for rows.Next() {
		var e IssueEnrichment
		if err := rows.Scan(&e.IssueID, &e.VineID, &e.Title, &e.Summary, &e.CoverDate, &e.PageCount, &e.Characters, &e.EnrichedAt); err != nil {
			return nil, err
		}
		m[e.IssueID] = e
	}
	return m, rows.Err()
}

// ListFileDetails returns what a series' files say, by issue id. An issue
// whose file hasn't been read is absent.
func (s *Store) ListFileDetails(seriesID string) (map[string]FileDetails, error) {
	rows, err := s.db.Query(`SELECT f.issue_id, f.title, f.summary, f.date
		FROM issue_file_dates f JOIN issues i ON i.id = f.issue_id WHERE i.series_id = ?`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]FileDetails{}
	for rows.Next() {
		var id string
		var f FileDetails
		if err := rows.Scan(&id, &f.Title, &f.Summary, &f.Date); err != nil {
			return nil, err
		}
		m[id] = f
	}
	return m, rows.Err()
}

// UnreadSeries is a series with comics whose files haven't been read for
// details, or have changed since.
type UnreadSeries struct {
	ID, Folder string
	Issues     []IssueFile
}

// ListUnreadFiles lists the comics to read for details, by series.
func (s *Store) ListUnreadFiles() ([]UnreadSeries, error) {
	rows, err := s.db.Query(`SELECT s.id, s.folder_path, i.id, i.filename, i.size, i.root
		FROM issues i JOIN series s ON s.id = i.series_id
		LEFT JOIN issue_file_dates f ON f.issue_id = i.id
		WHERE f.issue_id IS NULL OR f.size < 0 OR (i.size > 0 AND f.size <> i.size)
		ORDER BY s.name COLLATE NOCASE, s.id, i.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UnreadSeries
	for rows.Next() {
		var id, folder string
		var f IssueFile
		if err := rows.Scan(&id, &folder, &f.ID, &f.Filename, &f.Size, &f.Root); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != id {
			out = append(out, UnreadSeries{ID: id, Folder: folder})
		}
		last := &out[len(out)-1]
		last.Issues = append(last.Issues, f)
	}
	return out, rows.Err()
}

// SaveFileDetails stores what files of one series say, by issue id, and has
// devices sync the series when that changes anything. An issue that left
// meanwhile is passed over.
func (s *Store) SaveFileDetails(seriesID string, details map[string]FileDetails) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed := false
	for id, d := range details {
		var same bool
		if err := tx.QueryRow(`SELECT COALESCE((SELECT title = ? AND summary = ? AND date = ? FROM issue_file_dates WHERE issue_id = ?), ?)`,
			d.Title, d.Summary, d.Date, id, d == FileDetails{}).Scan(&same); err != nil {
			return err
		}
		changed = changed || !same
		if _, err := tx.Exec(`INSERT INTO issue_file_dates (issue_id, title, summary, date, size)
			SELECT id, ?, ?, ?, size FROM issues WHERE id = ?
			ON CONFLICT(issue_id) DO UPDATE SET title = excluded.title, summary = excluded.summary,
				date = excluded.date, size = excluded.size`, d.Title, d.Summary, d.Date, id); err != nil {
			return err
		}
	}
	if changed {
		if err := touchTx(tx, seriesID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
