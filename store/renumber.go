package store

// NumberTyped is whether someone typed the comic's number.
func (s *Store) NumberTyped(issueID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM issue_enrichment WHERE issue_id = ? AND manual_fields LIKE '%"number"%'`, issueID).Scan(&n)
	return n > 0, err
}

// DropIssueMatch takes off which upstream issue a comic is, and the details that
// came with it. What someone typed stays.
func (s *Store) DropIssueMatch(issueID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM issue_match WHERE issue_id = ?`, issueID); err != nil {
		return err
	}
	if err := clearIssueMatchTx(tx, `issue_id = ?`, issueID); err != nil {
		return err
	}
	return tx.Commit()
}

// RefreshSoon has the worker look a matched series up again next.
func (s *Store) RefreshSoon(seriesID string) error {
	_, err := s.db.Exec(`UPDATE enrichment_state SET refresh_at = 1, refresh_tries = 0 WHERE series_id = ? AND status = 'enriched'`, seriesID)
	return err
}
