package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
)

// FileDetails is what a comic's own file (its ComicInfo.xml) says about the
// issue. Each is "" when it says nothing.
type FileDetails struct {
	Series         string // what it says the series is called
	Title, Summary string
	Date           string // YYYY-MM-DD, YYYY-MM or YYYY
	Number         string // as parse.TagNumber gives it, "" for a comic among a series' specials
	VineIssue      int    // ComicVine's number of the issue, left by a tagging app, 0 for none
	VineVolume     int    // and of its series
	Pages          int    // how many it has, 0 when that isn't known
	Arcs           []FileArc
	// Who is in it.
	Characters, Teams []string
	Problem           string // why the comic can't be read: archive.Problem and the like, "" when it can

	// What a series takes from its first comic.
	Writer, Penciller, Publisher string
	Genres                       []string
	Year                         int
}

// issueTitle is an issue's title as it's shown, for a query with
// issue_enrichment as e and issue_file_dates as f: what a person typed, even
// nothing, else what its match says, else what its file says.
const issueTitle = `CASE WHEN COALESCE(e.manual_fields, '') LIKE '%"title"%' THEN e.title
	ELSE COALESCE(NULLIF(e.title, ''), f.title, '') END`

const issueDate = `CASE WHEN COALESCE(e.manual_fields, '') LIKE '%"cover_date"%' THEN e.cover_date
	ELSE COALESCE(NULLIF(e.cover_date, ''), f.date, '') END`

const issueSummary = `CASE WHEN COALESCE(e.manual_fields, '') LIKE '%"summary"%' THEN e.summary
	ELSE COALESCE(NULLIF(e.summary, ''), f.summary, '') END`

// ListIssueDetails is what is shown about a series' issues, by issue id: see
// issueTitle for what wins. ListIssueEnrichmentForSeries has only what a match
// or a person said, and is for what decides or writes.
func (s *Store) ListIssueDetails(seriesID string) (map[string]IssueEnrichment, error) {
	rows, err := s.db.Query(`
		SELECT i.id, COALESCE(e.comicvine_issue_id, 0), `+issueTitle+`, `+issueSummary+`,
		       `+issueDate+`,
		       COALESCE(e.page_count, 0), COALESCE(e.characters, '[]'), COALESCE(e.creators, ''), COALESCE(e.enriched_at, 0), COALESCE(f.pages, 0),
		       COALESCE(f.characters, ''), COALESCE(f.teams, '')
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
		var characters, teams string
		if err := rows.Scan(&e.IssueID, &e.VineID, &e.Title, &e.Summary, &e.CoverDate, &e.PageCount, &e.Characters, &e.Creators, &e.EnrichedAt, &e.FilePages,
			&characters, &teams); err != nil {
			return nil, err
		}
		e.FileCharacters, e.FileTeams = namesFrom(characters), namesFrom(teams)
		m[e.IssueID] = e
	}
	return m, rows.Err()
}

// ListFileDetails returns what a series' files say, by issue id. An issue
// whose file hasn't been read is absent.
func (s *Store) ListFileDetails(seriesID string) (map[string]FileDetails, error) {
	rows, err := s.db.Query(`SELECT f.issue_id, COALESCE(f.series, ''), f.title, f.summary, f.date
		FROM issue_file_dates f JOIN issues i ON i.id = f.issue_id WHERE i.series_id = ?`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]FileDetails{}
	for rows.Next() {
		var id string
		var f FileDetails
		if err := rows.Scan(&id, &f.Series, &f.Title, &f.Summary, &f.Date); err != nil {
			return nil, err
		}
		m[id] = f
	}
	return m, rows.Err()
}

// FileRead tells which state of a comic's file was read for details, and the
// problem it had. The error is sql.ErrNoRows when it wasn't read yet.
func (s *Store) FileRead(issueID string) (stamp FileStamp, problem string, err error) {
	err = s.db.QueryRow(`SELECT size, mtime, problem FROM issue_file_dates WHERE issue_id = ? AND problem IS NOT NULL`, issueID).
		Scan(&stamp.Size, &stamp.MTime, &problem)
	return stamp, problem, err
}

// UnreadSeries is a series with comics whose files haven't been read for
// details, or have changed since.
type UnreadSeries struct {
	ID, Folder string
	First      string // the comic whose details are the series' too
	Issues     []IssueFile
}

// unreadFile is whether an issue's file (issues as i, issue_file_dates as f, if
// any) has to be read for details, or again.
const unreadFile = `(f.issue_id IS NULL OR f.size < 0 OR f.problem IS NULL OR f.vine_issue IS NULL OR f.arcs IS NULL OR f.characters IS NULL OR f.pages IS NULL OR f.problem IN ('slow', 'no_access', 'in_cloud')
	OR (i.size > 0 AND f.size <> i.size) OR (i.mtime > 0 AND f.mtime <> i.mtime))`

// FilePages is how many pages a comic had when its details were read, or 0: not
// counted yet, changed since, or something is wrong with it.
func (s *Store) FilePages(issueID string) (pages int) {
	s.db.QueryRow(`SELECT f.pages FROM issue_file_dates f JOIN issues i ON i.id = f.issue_id
		WHERE i.id = ? AND f.pages > 0 AND COALESCE(f.problem, '') = '' AND f.size > 0 AND f.size = i.size AND f.mtime = i.mtime`, issueID).Scan(&pages)
	return pages
}

// FileProblem is what is wrong with a comic's file as it is now ("damaged"), ""
// when nothing is or that has to be asked again. pages is how many it has all the
// same, 0 when it doesn't open or they weren't counted.
func (s *Store) FileProblem(issueID string) (problem string, pages int) {
	s.db.QueryRow(`SELECT f.problem, COALESCE(f.pages, 0) FROM issue_file_dates f JOIN issues i ON i.id = f.issue_id
		WHERE i.id = ? AND f.problem NOT IN ('', 'slow', 'no_access', 'in_cloud') AND f.size > 0 AND f.size = i.size AND f.mtime = i.mtime`, issueID).
		Scan(&problem, &pages)
	return problem, pages
}

// NotePages keeps how many pages a comic has, for one whose details weren't read
// yet: they still will be. stamp is the file that was counted, and one that the
// last scan didn't see isn't noted.
func (s *Store) NotePages(issueID string, pages int, stamp FileStamp) error {
	_, err := s.db.Exec(`INSERT INTO issue_file_dates (issue_id, pages, size, mtime) SELECT id, ?1, size, mtime FROM issues
			WHERE id = ?2 AND size = ?3 AND mtime = ?4 AND size > 0
		ON CONFLICT(issue_id) DO UPDATE SET pages = excluded.pages, size = excluded.size, mtime = excluded.mtime WHERE problem IS NULL`,
		pages, issueID, stamp.Size, stamp.MTime)
	return err
}

// VineTag is ComicVine's numbers in a comic's own details, 0 for none.
type VineTag struct{ Issue, Volume int }

// ListVineTags returns them by issue id, for the comics of a series that have any.
func (s *Store) ListVineTags(seriesID string) (map[string]VineTag, error) {
	rows, err := s.db.Query(`SELECT f.issue_id, f.vine_issue, f.vine_volume FROM issue_file_dates f JOIN issues i ON i.id = f.issue_id
		WHERE i.series_id = ? AND (f.vine_issue > 0 OR f.vine_volume > 0)`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]VineTag{}
	for rows.Next() {
		var id string
		var v VineTag
		if err := rows.Scan(&id, &v.Issue, &v.Volume); err != nil {
			return nil, err
		}
		m[id] = v
	}
	return m, rows.Err()
}

// requeueUnsure has a series looked up again that LCS had to ask a person about.
// What a person decided has no last attempt.
const requeueUnsure = `UPDATE enrichment_state SET status = 'queued', attempts = 0, last_attempt_at = 0, failure = ''
	WHERE series_id = ? AND status IN ('pending_review', 'unmatched') AND last_attempt_at > 0`

func (s *Store) RequeueUnsure(seriesID string) error {
	_, err := s.db.Exec(requeueUnsure, seriesID)
	return err
}

// ListUnreadFiles lists the comics to read for details, by series.
func (s *Store) ListUnreadFiles() ([]UnreadSeries, error) {
	rows, err := s.db.Query(`SELECT s.id, s.folder_path, COALESCE(s.cover_path, ''), i.id, i.filename, i.size, i.root
		FROM issues i JOIN series s ON s.id = i.series_id
		LEFT JOIN issue_file_dates f ON f.issue_id = i.id
		WHERE ` + unreadFile + `
		ORDER BY s.name COLLATE NOCASE, s.id, i.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UnreadSeries
	for rows.Next() {
		var id, folder, cover string
		var f IssueFile
		if err := rows.Scan(&id, &folder, &cover, &f.ID, &f.Filename, &f.Size, &f.Root); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != id {
			out = append(out, UnreadSeries{ID: id, Folder: folder, First: PathToID(filepath.ToSlash(cover))})
		}
		last := &out[len(out)-1]
		last.Issues = append(last.Issues, f)
	}
	return out, rows.Err()
}

// SaveFileDetails stores what files of one series say, by issue id, and has
// devices sync the series when that changes anything. An issue that left
// meanwhile is passed over. first is the comic that the series' own details
// come from.
func (s *Store) SaveFileDetails(seriesID, first string, details map[string]FileDetails) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed, tagged := false, false
	var folder string
	if err := tx.QueryRow(`SELECT folder_path FROM series WHERE id = ?`, seriesID).Scan(&folder); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	vague := saysLittle(folder)
	wasNumber := map[string]string{} // what the files said before
	rest := map[string]FileDetails{} // of the comics after the first
	for id, d := range details {
		genre := strings.Join(d.Genres, ", ")
		var was FileDetails
		var wasGenre, wasCharacters, wasTeams string
		characters, teams := namesJSON(d.Characters), namesJSON(d.Teams)
		err := tx.QueryRow(`SELECT COALESCE(f.title, ''),
				COALESCE(f.summary, ''), COALESCE(f.date, ''), COALESCE(f.number, ''), COALESCE(f.genre, ''),
				COALESCE(f.vine_issue, 0), COALESCE(f.vine_volume, 0), CASE WHEN f.problem IS NULL THEN 0 ELSE COALESCE(f.pages, 0) END, COALESCE(f.series, ''),
				COALESCE(f.characters, ''), COALESCE(f.teams, '')
			FROM issues i LEFT JOIN issue_file_dates f ON f.issue_id = i.id WHERE i.id = ?`, id).
			Scan(&was.Title, &was.Summary, &was.Date, &was.Number, &wasGenre, &was.VineIssue, &was.VineVolume, &was.Pages, &was.Series, &wasCharacters, &wasTeams)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		changed = changed || was.Title != d.Title || was.Summary != d.Summary || was.Date != d.Date || was.Pages != d.Pages ||
			characters != wasCharacters && (characters != "[]" || wasCharacters != "") || teams != wasTeams && (teams != "[]" || wasTeams != "")
		tagged = tagged || d.VineIssue > 0 && d.VineIssue != was.VineIssue || d.VineVolume > 0 && d.VineVolume != was.VineVolume || vague && d.Series != was.Series
		wasNumber[id] = was.Number
		if id == first {
			fresh, err := takeFileDetailsTx(tx, seriesID, d, wasGenre)
			if err != nil {
				return err
			}
			changed = changed || fresh
		} else if d.Writer != "" || d.Penciller != "" || d.Publisher != "" {
			rest[id] = d
		}
		if _, err := tx.Exec(`INSERT INTO issue_file_dates (issue_id, series, title, summary, date, number, genre, vine_issue, vine_volume, arcs, pages, problem, characters, teams, size, mtime)
			SELECT id, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, size, mtime FROM issues WHERE id = ?
			ON CONFLICT(issue_id) DO UPDATE SET series = excluded.series, title = excluded.title, summary = excluded.summary, date = excluded.date,
				number = excluded.number, genre = excluded.genre,
				vine_issue = excluded.vine_issue, vine_volume = excluded.vine_volume, arcs = excluded.arcs, pages = excluded.pages, problem = excluded.problem, characters = excluded.characters, teams = excluded.teams, size = excluded.size, mtime = excluded.mtime`,
			d.Series, d.Title, d.Summary, d.Date, d.Number, genre, d.VineIssue, d.VineVolume, arcsJSON(d.Arcs), d.Pages, d.Problem, characters, teams, id); err != nil {
			return err
		}
	}
	if tagged {
		// It says what LCS had to ask a person.
		if _, err := tx.Exec(requeueUnsure, seriesID); err != nil {
			return err
		}
	}
	renumbered, err := takeNumbersTx(tx, seriesID, wasNumber)
	if err != nil {
		return err
	}
	filled, err := fillFromNextTx(tx, seriesID, rest)
	if err != nil {
		return err
	}
	if changed || renumbered || filled {
		if err := touchTx(tx, seriesID); err != nil {
			return err
		}
	}
	if renumbered {
		if _, err := reorderTx(tx, seriesID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// takeNumbersTx gives a series' comics the numbers their own details say, where
// that isn't what the file name says (parse.NameOrTag). What someone typed stays.
// was is what the details of comics that were read again said before.
func takeNumbersTx(tx *sql.Tx, seriesID string, was map[string]string) (changed bool, err error) {
	var folder string
	if err := tx.QueryRow(`SELECT folder_path FROM series WHERE id = ?`, seriesID).Scan(&folder); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return false, err
	}
	type comic struct {
		id, filename, number, tag string
		typed                     bool
		name                      parse.Number
	}
	rows, err := tx.Query(`SELECT i.id, i.filename, i.number, COALESCE(f.number, ''), COALESCE(e.manual_fields, '') LIKE '%"number"%'
		FROM issues i LEFT JOIN issue_file_dates f ON f.issue_id = i.id LEFT JOIN issue_enrichment e ON e.issue_id = i.id
		WHERE i.series_id = ?`, seriesID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var comics []comic
	var names []string
	for rows.Next() {
		var c comic
		if err := rows.Scan(&c.id, &c.filename, &c.number, &c.tag, &c.typed); err != nil {
			return false, err
		}
		comics = append(comics, c)
		names = append(names, c.filename)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	rows.Close()
	title := parse.SeriesTitle(FolderTitle(folder), names)
	// Details that were copied from one comic to the next say nothing: one
	// number for files whose names have several. Nor does one count that makes a
	// second issue 1 of a comic beside the one that is listed as that.
	said := map[string]string{} // tag -> the number in the name that has it
	copied := map[string]bool{}
	for i := range comics {
		c := &comics[i]
		c.name = parse.ReadNumber(c.filename, title)
		tag, name := parse.NormalizeNumber(c.tag), parse.NormalizeNumber(c.name.Value)
		if tag == "" {
			tag, name = parse.NormalizeNumber(c.number), "listed"
		}
		if other, ok := said[tag]; ok && other != name {
			copied[tag] = true
		}
		said[tag] = name
	}
	for _, c := range comics {
		if c.tag == "" || c.typed {
			continue
		}
		number := parse.NameOrTag(c.name, c.tag)
		if copied[parse.NormalizeNumber(c.tag)] && c.name.Value != "" {
			number = c.name.Value
		}
		// One that neither says was typed before that was noted.
		if number == "" || parse.NormalizeNumber(number) == parse.NormalizeNumber(c.number) ||
			c.number != "" && c.number != c.name.Value && c.number != c.tag && c.number != was[c.id] {
			continue
		}
		if _, err := tx.Exec(`UPDATE issues SET number = ? WHERE id = ?`, number, c.id); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

// fillFromNextTx gives a series the writer, artist and publisher that its first
// comic doesn't have (or can't tell: it is damaged), each from the first of the
// others that does. What someone typed stays, also when it is nothing.
func fillFromNextTx(tx *sql.Tx, seriesID string, details map[string]FileDetails) (changed bool, err error) {
	if len(details) == 0 {
		return false, nil
	}
	var writer, penciller, publisher string
	err = tx.QueryRow(`SELECT COALESCE(writer, ''), COALESCE(penciller, ''), COALESCE(publisher, '') FROM series WHERE id = ?`,
		seriesID).Scan(&writer, &penciller, &publisher)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	typed, err := typedInTx(tx, seriesID)
	if err != nil {
		return false, err
	}
	rows, err := tx.Query(`SELECT id FROM issues WHERE series_id = ? ORDER BY position`, seriesID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	fill := func(is *string, says, typedAs string) {
		if *is == "" && says != "" && !typed(typedAs) {
			*is, changed = says, true
		}
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return false, err
		}
		if d, ok := details[id]; ok {
			fill(&writer, d.Writer, "writer")
			fill(&penciller, d.Penciller, "penciller")
			fill(&publisher, d.Publisher, "publisher")
		}
	}
	if err := rows.Err(); err != nil || !changed {
		return false, err
	}
	rows.Close()
	_, err = tx.Exec(`UPDATE series SET writer = ?, penciller = ?, publisher = ? WHERE id = ?`, writer, penciller, publisher, seriesID)
	return true, err
}

// takeFileDetailsTx gives a series what its first comic says now. What someone
// typed stays, and so does what the file says nothing about. wasGenre is the
// genres the file had before.
func takeFileDetailsTx(tx *sql.Tx, seriesID string, d FileDetails, wasGenre string) (changed bool, err error) {
	typed, err := typedInTx(tx, seriesID)
	if err != nil {
		return false, err
	}
	for _, c := range []struct {
		col, typedAs string
		value        any
		empty        bool
	}{
		{"writer", "writer", d.Writer, d.Writer == ""},
		{"penciller", "penciller", d.Penciller, d.Penciller == ""},
		{"publisher", "publisher", d.Publisher, d.Publisher == ""},
		{"year", "start_year", d.Year, d.Year == 0},
	} {
		if c.empty || typed(c.typedAs) {
			continue
		}
		res, err := tx.Exec(`UPDATE series SET `+c.col+` = ?1 WHERE id = ?2 AND `+c.col+` IS NOT ?1`, c.value, seriesID)
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		changed = changed || n > 0
	}
	if len(d.Genres) == 0 || typed("genres") {
		return changed, nil
	}
	var now string
	if err := tx.QueryRow(`SELECT COALESCE(group_concat(genre, ', '), '') FROM (SELECT genre FROM series_genres WHERE series_id = ? ORDER BY genre)`,
		seriesID).Scan(&now); err != nil {
		return false, err
	}
	// Any others were typed before that was noted.
	if now == strings.Join(d.Genres, ", ") || now != "" && now != wasGenre {
		return changed, nil
	}
	return true, setGenresTx(tx, seriesID, d.Genres)
}

// UnreadableComic is a comic that can't be read, and why (FileDetails.Problem).
type UnreadableComic struct {
	ID, SeriesID, Path, Problem string
}

// ListUnreadableComics lists the comics that can't be read, by series. One that
// is only in a cloud isn't one: the scan tells of its folder.
func (s *Store) ListUnreadableComics() ([]UnreadableComic, error) {
	return s.listComics(`SELECT i.id, s.id, s.folder_path, i.filename, i.root, f.problem
		FROM issue_file_dates f JOIN issues i ON i.id = f.issue_id JOIN series s ON s.id = i.series_id
		WHERE f.problem NOT IN ('', 'in_cloud') ORDER BY s.name COLLATE NOCASE, s.id, i.position`)
}

func (s *Store) listComics(query string) ([]UnreadableComic, error) {
	rows, err := s.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UnreadableComic
	for rows.Next() {
		var c UnreadableComic
		var folder, filename, root string
		if err := rows.Scan(&c.ID, &c.SeriesID, &folder, &filename, &root, &c.Problem); err != nil {
			return nil, err
		}
		c.Path = filepath.Join(IssueDir(folder, c.ID, filename, root), filename)
		out = append(out, c)
	}
	return out, rows.Err()
}
