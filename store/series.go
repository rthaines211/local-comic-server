package store

import (
	"database/sql"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/match/parse"
)

type Series struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	FolderPath string    `json:"folder_path"`
	IssueCount int       `json:"issue_count"`
	CoverPath  string    `json:"cover_path"` // as in the comic's id: with "/", on Windows too
	Writer     string    `json:"writer"`
	Penciller  string    `json:"penciller"`
	Publisher  string    `json:"publisher"`
	Year       int       `json:"year"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`

	// Description is shown for the series: what a person typed, else the
	// match's, else its series.json's. It can have HTML in it.
	Description string `json:"-"`
	// TaggedPublisher is what its comics' own details say, or a person.
	TaggedPublisher string `json:"-"`
	// FolderName is what its series.json calls the series, as Name would have it.
	FolderName string `json:"-"`
	// Cover is the picture kept in its folder to be its cover, below FolderPath,
	// and CoverStamp tells one from another. Both are "" without one.
	Cover, CoverStamp string `json:"-"`
	// ChosenCover is the comic whose cover someone picked for the series, "" for
	// the usual one. That comic can be gone.
	ChosenCover string `json:"-"`
}

// typedColumn is whether someone typed a column of series_enrichment (as se),
// even as nothing.
func typedColumn(col string) string {
	return `COALESCE(se.manual_fields, '') LIKE '%"` + col + `"%'`
}

// What is shown of a series (as s, with series_enrichment as se): what a person
// typed, else what its match says, else its comics and what is kept with them.
// Its series.json knows when the series began, a comic only when that comic came
// out. Kept in one place so that queries can't drift apart.
var (
	shownPublisher = `CASE WHEN ` + typedColumn("publisher") + ` THEN COALESCE(se.publisher, '')
		ELSE COALESCE(NULLIF(se.publisher, ''), NULLIF(s.publisher, ''), NULLIF(s.folder_publisher, ''), s.above_publisher) END`
	shownYear = `CASE WHEN ` + typedColumn("start_year") + ` THEN COALESCE(se.start_year, 0)
		ELSE COALESCE(NULLIF(se.start_year, 0), NULLIF(s.folder_year, 0), s.year, 0) END`
	shownDescription = `CASE WHEN ` + typedColumn("description") + ` THEN COALESCE(se.description, '')
		ELSE COALESCE(NULLIF(se.description, ''), s.folder_description) END`
)

// seriesSelect is the shared projection for Series rows, read by scanSeriesRow.
var seriesSelect = `
		SELECT s.id, s.name, s.folder_path, s.issue_count, s.cover_path, s.writer, s.penciller,
		       ` + shownPublisher + `, ` + shownYear + `, s.created_at, s.updated_at,
		       ` + shownDescription + `, COALESCE(s.publisher, ''), s.folder_name, s.cover_file, s.cover_stamp, s.chosen_cover
		FROM series s LEFT JOIN series_enrichment se ON se.series_id = s.id`

func scanSeriesRow(row interface{ Scan(...any) error }) (Series, error) {
	var s Series
	err := row.Scan(&s.ID, &s.Name, &s.FolderPath, &s.IssueCount, &s.CoverPath, &s.Writer, &s.Penciller,
		&s.Publisher, &s.Year, &s.CreatedAt, &s.UpdatedAt, &s.Description, &s.TaggedPublisher, &s.FolderName, &s.Cover, &s.CoverStamp, &s.ChosenCover)
	s.Writer, s.Penciller = PlainNames(s.Writer), PlainNames(s.Penciller)
	return s, err
}

// UpsertSeries inserts a new series row or, for an existing row, updates
// structural fields (folder_path, issue_count, cover_path, updated_at) plus any
// metadata field that is currently blank.
//
// folder_path is structural — it tracks where the series lives on disk — and
// is always updated on rescan. Metadata fields (writer, penciller, publisher,
// year) are seeded on first scan and preserved afterward so in-app edits
// survive rescans; a fresh DB re-reads those from files.
//
// The blank-field exception exists because a row written by a run whose
// extraction failed (scan timeout, unavailable drive, older scanner) would
// otherwise stay empty forever — preserving "the user's value" over a blank
// preserves nothing, and the file identity checks in the scanner mean such a
// row is never reconsidered. Only genuinely empty columns are filled, so a real
// in-app edit is still never overwritten; nor is a credit someone emptied. Name is excluded: it is derived from
// the folder, not the file, and is renameable in-app.
func (s *Store) UpsertSeries(series Series) error {
	// created_at is set once at insert and never touched on conflict — it's the
	// series' add date. The scanner says when it first saw the series, or in a
	// library's first scan how old its files are (see Tracking); when absent
	// (zero), fall back to now via COALESCE.
	var createdAt interface{}
	if !series.CreatedAt.IsZero() {
		createdAt = series.CreatedAt.UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO series (id, name, folder_path, issue_count, cover_path, writer, penciller, publisher, year, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, COALESCE(?, CURRENT_TIMESTAMP), CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			folder_path = excluded.folder_path,
			issue_count = excluded.issue_count,
			cover_path = excluded.cover_path,
			writer     = CASE WHEN `+typedBlank("writer")+` THEN '' ELSE COALESCE(NULLIF(series.writer, ''), excluded.writer) END,
			penciller  = CASE WHEN `+typedBlank("penciller")+` THEN '' ELSE COALESCE(NULLIF(series.penciller, ''), excluded.penciller) END,
			publisher  = COALESCE(NULLIF(series.publisher, ''), excluded.publisher),
			year       = COALESCE(NULLIF(series.year, 0), excluded.year),
			updated_at = CURRENT_TIMESTAMP
		WHERE excluded.folder_path IS NOT series.folder_path
		   OR excluded.issue_count IS NOT series.issue_count
		   OR excluded.cover_path IS NOT series.cover_path
		   OR (COALESCE(series.writer, '') = '' AND COALESCE(excluded.writer, '') <> '' AND NOT `+typedBlank("writer")+`)
		   OR (COALESCE(series.penciller, '') = '' AND COALESCE(excluded.penciller, '') <> '' AND NOT `+typedBlank("penciller")+`)
		   OR (COALESCE(series.publisher, '') = '' AND COALESCE(excluded.publisher, '') <> '')
		   OR (COALESCE(series.year, 0) = 0 AND COALESCE(excluded.year, 0) <> 0)
	`, series.ID, series.Name, series.FolderPath, series.IssueCount, filepath.ToSlash(series.CoverPath),
		series.Writer, series.Penciller, series.Publisher, series.Year, createdAt)
	return err
}

// typedBlank is whether someone typed nothing as a series' writer or penciller,
// for the ON CONFLICT of an insert into series.
func typedBlank(col string) string {
	return `(COALESCE(series.` + col + `, '') = '' AND EXISTS (SELECT 1 FROM series_enrichment se WHERE se.series_id = series.id
		AND (se.manual_fields LIKE '%"` + col + `"%' OR se.manual_fields LIKE '%"creators"%')))`
}

// SetChosenCover gives a series the cover of one of the comics shown in it, or
// with "" its usual one, and returns what it had. The caller makes the cover.
func (s *Store) SetChosenCover(seriesID, comicID string) (was string, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`SELECT chosen_cover FROM series WHERE id = ?`, seriesID).Scan(&was)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(`UPDATE series SET chosen_cover = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, comicID, seriesID); err != nil {
		return "", err
	}
	return was, tx.Commit()
}

func (s *Store) GetSeries(id string) (*Series, error) {
	series, err := scanSeriesRow(s.db.QueryRow(seriesSelect+`
		WHERE s.id = ?
	`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &series, nil
}

// SeriesExists reports whether a series row with the given id exists.
// It uses a minimal SELECT 1 query for the cheapest possible existence check.
func (s *Store) SeriesExists(id string) (bool, error) {
	var dummy int
	err := s.db.QueryRow(`SELECT 1 FROM series WHERE id = ? LIMIT 1`, id).Scan(&dummy)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) SeriesCount() (int, error) {
	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM series").Scan(&count)
	return count, err
}

func (s *Store) ListSeries() ([]Series, error) {
	rows, err := s.db.Query(seriesSelect + `
		ORDER BY s.name COLLATE NOCASE ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanSeries(rows)
}

type Issue struct {
	ID        string
	SeriesID  string
	Filename  string
	Number    string
	Position  int
	Format    string
	Writer    string
	Penciller string
	// Root is the library folder the file is in, "" for the one that holds the
	// series' own folder: a series can go on in another library folder.
	Root string
	// AddedAt is when LCS first saw the comic, zero for one that was there
	// before it kept track: see Tracking.
	AddedAt time.Time
}

// ReplaceIssues performs a differential sync of issues for a series inside one
// transaction. Existing rows keep their number, format, writer, and penciller
// (preserving in-app edits); only filename, position and root are
// updated on conflict. A comic in the place of one that left, with its number,
// is a better copy of it and no news: it is as old as that one.
// Rows for files that are no longer present on disk are deleted, and kept for a
// while in case the file comes back: see removed_issues.go.
func (s *Store) ReplaceIssues(seriesID string, issues []Issue) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// A comic that is new to a matched series has to be looked up.
	known := map[string]bool{}
	type copyOf struct {
		id, number string
		added      int64
	}
	var had []copyOf
	rows, err := tx.Query(`SELECT id, number, added_at FROM issues WHERE series_id = ?`, seriesID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var c copyOf
		if err := rows.Scan(&c.id, &c.number, &c.added); err != nil {
			rows.Close()
			return err
		}
		known[c.id] = true
		had = append(had, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	lookUp := false
	for _, iss := range issues {
		if known[iss.ID] {
			delete(known, iss.ID)
			continue
		}
		unknown, err := restoreIssueTx(tx, seriesID, iss.ID)
		if err != nil {
			return err
		}
		lookUp = lookUp || unknown
	}
	if lookUp {
		if err := refreshMatchTx(tx, seriesID); err != nil {
			return err
		}
	}

	replaced := map[string]int64{} // the number of a comic that left -> its date
	for _, c := range had {
		if known[c.id] && c.number != "" {
			replaced[c.number] = c.added
		}
	}

	// UPSERT each scanned issue. On conflict only update filename, position and
	// the owning series (a volume folder can leave a joined series), so that
	// editable fields (number, format, writer, penciller) survive rescans.
	for _, iss := range issues {
		var added int64
		if !iss.AddedAt.IsZero() {
			added = iss.AddedAt.Unix()
		}
		if was, ok := replaced[iss.Number]; ok {
			added = was
		}
		if _, err := tx.Exec(`
			INSERT INTO issues (id, series_id, filename, number, position, root, added_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				series_id = excluded.series_id,
				filename = excluded.filename,
				position = excluded.position,
				root = excluded.root
		`, iss.ID, seriesID, iss.Filename, iss.Number, iss.Position, iss.Root, added); err != nil {
			return err
		}
	}

	// What is left of known is no longer in the scanned set.
	if err := removeIssuesTx(tx, seriesID, slices.Sorted(maps.Keys(known)), time.Now()); err != nil {
		return err
	}

	// The order given is the files'; the numbers are the rows'.
	if _, err := reorderTx(tx, seriesID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return tx.Commit()
}

// SetIssueFormatIfBlank records a parsed collection format ("tpb", "hc",
// "omnibus") on an issue that has none. An existing value — user-edited or
// scanner-set — is never overwritten, nor is one the user emptied.
func (s *Store) SetIssueFormatIfBlank(issueID, format string) error {
	if format == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE issues SET format = ? WHERE id = ? AND COALESCE(format, '') = '' AND `+notTyped("format"),
		strings.ToLower(format), issueID)
	return err
}

// SetIssueNumberIfBlank records a parsed collection's volume number on an issue
// that has none, one listed before the scan read volume numbers itself.
//
// Blank-only, like the format above: a user-edited or scanner-set number is
// never overwritten. Needed because UpsertIssues writes number on INSERT only,
// so a row that landed blank can never heal itself on rescan.
func (s *Store) SetIssueNumberIfBlank(issueID, number string) error {
	if number == "" {
		return nil
	}
	number = parse.TrimNumber(number)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE issues SET number = ? WHERE id = ? AND COALESCE(number, '') = '' AND `+notTyped("number"),
		number, issueID); err != nil {
		return err
	}
	if err := reorderOf(tx, issueID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListIssues(seriesID string) ([]Issue, error) {
	rows, err := s.db.Query(
		`SELECT id, series_id, filename, number, position,
		        COALESCE(format,''), COALESCE(writer,''), COALESCE(penciller,''), root, added_at
		 FROM issues WHERE series_id = ? ORDER BY position ASC`,
		seriesID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Issue
	for rows.Next() {
		var iss Issue
		var added int64
		if err := rows.Scan(&iss.ID, &iss.SeriesID, &iss.Filename, &iss.Number, &iss.Position,
			&iss.Format, &iss.Writer, &iss.Penciller, &iss.Root, &added); err != nil {
			return nil, err
		}
		if added > 0 {
			iss.AddedAt = time.Unix(added, 0).UTC()
		}
		iss.Writer, iss.Penciller = PlainNames(iss.Writer), PlainNames(iss.Penciller)
		list = append(list, iss)
	}
	return list, rows.Err()
}

// UpdateSeriesCoverPath sets cover_path for a series and bumps updated_at.
func (s *Store) UpdateSeriesCoverPath(seriesID, path string) error {
	_, err := s.db.Exec(
		`UPDATE series SET cover_path = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		filepath.ToSlash(path), seriesID,
	)
	return err
}

// DeleteSeriesNotIn removes every other series from the library. What they had
// is kept for a while: see RemoveSeries.
func (s *Store) DeleteSeriesNotIn(ids []string) error {
	all, err := s.ListSeriesIDs()
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	var gone []string
	for _, id := range all {
		if !keep[id] {
			gone = append(gone, id)
		}
	}
	return s.RemoveSeries(gone, time.Now())
}

// ReplaceSeriesGenres replaces all genres for a series within a transaction,
// unless someone typed them in. Passing nil or empty slice clears all genres.
func (s *Store) ReplaceSeriesGenres(seriesID string, genres []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	typed, err := typedInTx(tx, seriesID)
	if err != nil {
		return err
	}
	if typed("genres") {
		return nil
	}
	if err := setGenresTx(tx, seriesID, genres); err != nil {
		return err
	}
	return tx.Commit()
}

func setGenresTx(tx *sql.Tx, seriesID string, genres []string) error {
	if _, err := tx.Exec("DELETE FROM series_genres WHERE series_id = ?", seriesID); err != nil {
		return err
	}
	for _, genre := range genres {
		if _, err := tx.Exec("INSERT OR IGNORE INTO series_genres (series_id, genre) VALUES (?, ?)", seriesID, genre); err != nil {
			return err
		}
	}
	return nil
}

// ListGenresForSeries returns genres for every given series id in one batch
// (chunked at idChunkSize), grouped by series id and sorted alphabetically
// within each — the same shape ListSeriesGenres would return per id. A
// series id with no genres is absent from the map, matching
// ListSeriesGenres' nil-on-empty behavior.
func (s *Store) ListGenresForSeries(seriesIDs []string) (map[string][]string, error) {
	result := make(map[string][]string, len(seriesIDs))
	for _, chunk := range chunkIDs(seriesIDs) {
		args := make([]interface{}, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.Query(
			"SELECT series_id, genre FROM series_genres WHERE series_id IN ("+placeholders(len(chunk))+") ORDER BY series_id ASC, genre ASC",
			args...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var seriesID, genre string
			if err := rows.Scan(&seriesID, &genre); err != nil {
				rows.Close()
				return nil, err
			}
			result[seriesID] = append(result[seriesID], genre)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// ListSeriesGenres returns genres for a series sorted alphabetically.
// ListAllGenres gives the genres of every series, as ListGenresForSeries does.
func (s *Store) ListAllGenres() (map[string][]string, error) {
	rows, err := s.db.Query(`SELECT series_id, genre FROM series_genres ORDER BY series_id, genre`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var id, genre string
		if err := rows.Scan(&id, &genre); err != nil {
			return nil, err
		}
		out[id] = append(out[id], genre)
	}
	return out, rows.Err()
}

func (s *Store) ListSeriesGenres(seriesID string) ([]string, error) {
	rows, err := s.db.Query(
		"SELECT genre FROM series_genres WHERE series_id = ? ORDER BY genre ASC",
		seriesID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var genres []string
	for rows.Next() {
		var genre string
		if err := rows.Scan(&genre); err != nil {
			return nil, err
		}
		genres = append(genres, genre)
	}
	return genres, rows.Err()
}

// ShownPublishers are the publishers that series are shown with.
func (s *Store) ShownPublishers() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT ` + shownPublisher + ` AS p
		FROM series s LEFT JOIN series_enrichment se ON se.series_id = s.id
		WHERE COALESCE(p, '') <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
