package store

// BlankIssues are the comics of a series that is matched with a ComicVine volume, but
// have neither a title nor a summary.
type BlankIssues struct {
	SeriesID string
	VolumeID int
	Issues   []string
}

// ListBlankIssues lists them. A comic without a
// number, one whose issue someone picked, and what the matching data file decides about
// aren't among them.
func (s *Store) ListBlankIssues() ([]BlankIssues, error) {
	rows, err := s.db.Query(`
		SELECT i.series_id, se.comicvine_volume_id, i.id
		FROM issues i
		JOIN enrichment_state es ON es.series_id = i.series_id AND es.status = 'enriched'
		JOIN series_enrichment se ON se.series_id = i.series_id AND se.comicvine_volume_id > 0
		LEFT JOIN issue_enrichment ie ON ie.issue_id = i.id
		WHERE i.number <> '' AND (ie.issue_id IS NULL OR ie.title = '' AND ie.summary = '')
		  AND ` + notPicked("i.id") + `
		  AND NOT EXISTS (SELECT 1 FROM series_match m WHERE m.series_id = i.series_id
		                  AND (m.state = 'confirmed' AND m.method <> '` + MethodOnline + `' OR m.dont_match <> 0))
		ORDER BY i.series_id, i.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BlankIssues
	for rows.Next() {
		var series, issue string
		var volume int
		if err := rows.Scan(&series, &volume, &issue); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].SeriesID != series {
			out = append(out, BlankIssues{SeriesID: series, VolumeID: volume})
		}
		last := &out[len(out)-1]
		last.Issues = append(last.Issues, issue)
	}
	return out, rows.Err()
}
