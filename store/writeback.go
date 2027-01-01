package store

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/match/parse"
)

var yearSuffixRe = regexp.MustCompile(`\s*\(\d{4}\)\s*$`)

// stripYearSuffix drops a trailing " (YYYY)" — the folder convention — so a
// folder name can stand in for <Series> when no canonical name is stored.
func stripYearSuffix(name string) string {
	return strings.TrimSpace(yearSuffixRe.ReplaceAllString(name, ""))
}

// IssueDir returns the absolute folder holding an issue's file. An issue id
// is its file's path relative to the library root ("Folder/name.cbz"), and a
// series can span same-root twin folders (server.ScanLibrary), so the folder
// comes from the id, not the series row. seriesFolder (the series' primary
// folder) is the fallback for an id that does not decode to filename. root is
// the issue's library folder (Issue.Root), "" for the series' own.
func IssueDir(seriesFolder, issueID, filename, root string) string {
	b, err := base64.RawURLEncoding.DecodeString(issueID)
	rel := string(b)
	if err != nil || !filepath.IsLocal(rel) || filepath.Base(rel) != filename {
		return DiskFolder(seriesFolder)
	}
	if root != "" {
		return filepath.Join(root, filepath.Dir(rel))
	}
	if filepath.Dir(rel) == "." { // loose in the library folder
		if root, ok := RootOf(seriesFolder); ok {
			return root
		}
		return DiskFolder(seriesFolder)
	}
	if root, ok := RootOf(seriesFolder); ok {
		return filepath.Join(root, filepath.Dir(rel))
	}
	return filepath.Join(filepath.Dir(seriesFolder), filepath.Dir(rel))
}

// InTwinFolder reports whether an issue's file lives outside its series'
// primary folder, in a downloader-owned twin folder that must never be
// renamed or reorganized. Case-insensitive: a case-only spelling drift of
// the primary folder is not a twin. Nor is a folder inside the primary one
// (InSubfolder): that is the user's own.
func InTwinFolder(seriesFolder, issueID, filename, root string) bool {
	return !strings.EqualFold(IssueDir(seriesFolder, issueID, filename, root), DiskFolder(seriesFolder)) &&
		!InSubfolder(seriesFolder, issueID, filename, root)
}

// PathToID converts a relative comic path to its URL-safe base64 ID.
// This is the canonical path→ID function shared by the server and the writeback worker.
// Windows writes "Saga\001.cbz" for what is "Saga/001.cbz" elsewhere, and a comic has
// one id. Anywhere else nothing changes: a "\" there is part of a name.
func PathToID(relPath string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(filepath.ToSlash(relPath)))
}

// ComicDir is the folder a listed comic's file is in, and whether that is a
// downloader's twin folder.
func (s *Store) ComicDir(id string) (dir string, twin bool, err error) {
	var folder, filename, root string
	if err := s.db.QueryRow(`SELECT s.folder_path, i.filename, i.root FROM issues i JOIN series s ON s.id = i.series_id
		WHERE i.id = ?`, id).Scan(&folder, &filename, &root); err != nil {
		return "", false, err
	}
	return IssueDir(folder, id, filename, root), InTwinFolder(folder, id, filename, root), nil
}

// ComicExists reports whether an issues row exists for id.
func (s *Store) ComicExists(id string) bool {
	var one int
	return s.db.QueryRow(`SELECT 1 FROM issues WHERE id=?`, id).Scan(&one) == nil
}

// WritebackSource holds all DB-side fields needed to write ComicInfo.xml for a comic.
type WritebackSource struct {
	SeriesID   string
	SeriesName string
	// Dir is the absolute folder holding the file (IssueDir); the worker
	// opens Dir/Filename and never probes other roots.
	Dir string
	// FolderName is Dir relative to its library root (the issue id's folder
	// part; just the base name for a top-level series).
	FolderName string
	// InTwinFolder: the file lives in a downloader's twin folder, not the
	// series' primary folder, and must keep its name.
	InTwinFolder bool
	Filename     string
	Number       string
	Format       string
	// SeriesKnown: the name is the match's or a person's, not the folder's.
	SeriesKnown bool
	// NumberTyped and FormatTyped: a person typed it. Otherwise it can be a guess.
	NumberTyped, FormatTyped bool
	// IssueWriter and IssuePenciller are what someone typed for this issue.
	IssueWriter, IssuePenciller string
	// People is who else someone typed for this issue, by PeopleFields.
	People map[string]string
	// SeriesWriter and SeriesPenciller are what someone typed for the series. What
	// its first comic says is not here: that is about its first comic.
	SeriesWriter, SeriesPenciller string
	// Publisher is a person's or the match's when PublisherKnown, else another
	// comic's of the series. Genres are only here when they are known so.
	Publisher      string
	PublisherKnown bool
	Genres         []string
	// StartYear is the year the series began, 0 when nothing but a comic says so.
	StartYear int
	// Title and Summary come from issue_enrichment (may be empty).
	Title, Summary string
	// Creators is who made this issue according to its match, with the jobs
	// someone typed for the series in their place. Without a match that names this
	// issue's people it has only those.
	Creators []Creator
	// CoverYear/Month/Day are parsed from issue_enrichment.cover_date (0 = absent).
	CoverYear, CoverMonth, CoverDay int
	// Wrote is what LCS wrote into the file last, by field.
	Wrote map[string]string
}

// WritebackSource loads all DB metadata needed to write ComicInfo.xml for the given comic ID:
// what someone typed, else what the match says. What LCS only read in another comic of the
// series is left out, or marked as such.
func (s *Store) WritebackSource(comicID string) (*WritebackSource, error) {
	var src WritebackSource
	var creatorsJSON, theirs, people, coverDate, volumeName, root, name, folderName, matchGenre, publisher, wrote string
	var nameTyped bool
	var startYear, folderYear int
	err := s.db.QueryRow(`
		SELECT
			s.id,
			COALESCE(se.volume_name, ''),
			s.name,
			s.folder_path,
			i.filename,
			i.number,
			COALESCE(i.format, ''),
			COALESCE(i.writer, ''),
			COALESCE(i.penciller, ''),
			COALESCE(se.publisher, ''),
			COALESCE(s.publisher, ''),
			COALESCE(ie.manual_fields, '') LIKE '%"number"%',
			COALESCE(ie.manual_fields, '') LIKE '%"format"%',
			s.name_typed,
			s.folder_name,
			s.folder_year,
			COALESCE(se.genre, ''),
			COALESCE(ie.title, ''),
			COALESCE(ie.summary, ''),
			COALESCE(ie.cover_date, ''),
			COALESCE(se.creators, '[]'),
			COALESCE(ie.creators, ''),
			COALESCE(ie.people, ''),
			i.root,
			COALESCE(se.start_year, 0),
			COALESCE(w.wrote, '')
		FROM issues i
		JOIN series s ON s.id = i.series_id
		LEFT JOIN issue_enrichment ie ON ie.issue_id = i.id
		LEFT JOIN series_enrichment se ON se.series_id = s.id
		LEFT JOIN metadata_writeback w ON w.comic_id = i.id
		WHERE i.id = ?`, comicID).Scan(
		&src.SeriesID,
		&volumeName,
		&name,
		&src.FolderName, // temporarily holds full folder_path
		&src.Filename,
		&src.Number,
		&src.Format,
		&src.IssueWriter,
		&src.IssuePenciller,
		&src.Publisher,
		&publisher,
		&src.NumberTyped,
		&src.FormatTyped,
		&nameTyped,
		&folderName,
		&folderYear,
		&matchGenre,
		&src.Title,
		&src.Summary,
		&coverDate,
		&creatorsJSON,
		&theirs,
		&people,
		&root,
		&startYear,
		&wrote,
	)
	if err != nil {
		return nil, err
	}
	// Resolve the issue's own folder from the series' absolute folder_path.
	src.InTwinFolder = InTwinFolder(src.FolderName, comicID, src.Filename, root)
	src.Dir = IssueDir(src.FolderName, comicID, src.Filename, root)
	nameTyped = nameTyped || NameTyped(&Series{Name: name, FolderPath: src.FolderName, FolderName: folderName})
	// Not series.year: a first comic's year is that comic's.
	for _, y := range []int{startYear, folderYear, parse.ParseFolder(filepath.Base(FolderTitle(src.FolderName))).Year} {
		if y > 0 {
			src.StartYear = y
			break
		}
	}
	src.FolderName = filepath.Base(src.Dir)
	if root, ok := RootOf(src.Dir); ok {
		if rel, err := filepath.Rel(root, src.Dir); err == nil {
			src.FolderName = rel
		}
	}
	// <Series> is what someone typed, or the canonical volume name, verbatim. A
	// folder name stands in without its "(YYYY)": the year belongs in <Volume>.
	switch {
	case nameTyped && strings.TrimSpace(name) != "":
		src.SeriesName, src.SeriesKnown = stripYearSuffix(name), true
	case volumeName != "":
		src.SeriesName, src.SeriesKnown = volumeName, true
	default:
		src.SeriesName = stripYearSuffix(withoutBookTag(src.Dir, name))
	}
	src.CoverYear, src.CoverMonth, src.CoverDay = parseCoverDate(coverDate)
	src.People = peopleFrom(people)
	_ = json.Unmarshal([]byte(wrote), &src.Wrote) // unreadable is as good as none

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	typed, err := typedInTx(tx, src.SeriesID)
	tx.Rollback()
	if err != nil {
		return nil, err
	}
	src.PublisherKnown = src.Publisher != "" || typed("publisher")
	if !src.PublisherKnown {
		src.Publisher = publisher
	}

	// The series' list has everyone who ever worked on it. Of those, only the jobs
	// that someone typed are said of this issue too.
	var ofSeries, ofIssue []Creator
	_ = json.Unmarshal([]byte(creatorsJSON), &ofSeries) // bad JSON -> empty roster, never fatal
	_ = json.Unmarshal([]byte(theirs), &ofIssue)
	mine := typedJobs(typed)
	ofSeries = keepJobs(ofSeries, mine)
	src.Creators = append(keepJobs(ofIssue, func(j string) bool { return !mine(j) }), ofSeries...)
	src.SeriesWriter = namesWith(ofSeries, WriterJob)
	src.SeriesPenciller = namesWith(ofSeries, PencillerJob)

	switch {
	case typed("genres"):
		if src.Genres, err = s.ListSeriesGenres(src.SeriesID); err != nil {
			return nil, err
		}
	case matchGenre != "":
		src.Genres = []string{matchGenre}
	}
	return &src, nil
}

// namesWith joins the names of who has a job.
func namesWith(list []Creator, is func(job string) bool) string {
	var out []string
	for _, c := range list {
		if HasJob(c.Role, is) {
			out = append(out, c.Name)
		}
	}
	return strings.Join(out, ", ")
}

// parseCoverDate splits an ISO cover date (YYYY, YYYY-MM, or YYYY-MM-DD) into
// numeric parts. Missing or unparseable parts return 0 — never an error, since
// a bad date must not block writeback.
func parseCoverDate(str string) (year, month, day int) {
	parts := strings.SplitN(str, "-", 3)
	atoi := func(i int) int {
		if i >= len(parts) {
			return 0
		}
		n, err := strconv.Atoi(strings.TrimSpace(parts[i]))
		if err != nil {
			return 0
		}
		return n
	}
	return atoi(0), atoi(1), atoi(2)
}

func (s *Store) EnqueueWriteback(comicIDs ...string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	for _, id := range comicIDs {
		if _, err := tx.Exec(`INSERT INTO metadata_writeback(comic_id, status, attempts, error, updated_at)
			VALUES(?, 'pending', 0, NULL, ?)
			ON CONFLICT(comic_id) DO UPDATE SET status='pending', attempts=0, error=NULL, updated_at=excluded.updated_at`,
			id, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EnqueueWritebackForConfirmed queues a writeback job for every issue belonging
// to a confirmed series, or to one matched with a ComicVine key. Uses the same upsert as EnqueueWriteback, so
// re-running is idempotent (rows flip back to 'pending'). Returns the count.
func (s *Store) EnqueueWritebackForConfirmed() (int, error) {
	now := time.Now().UnixMilli()
	res, err := s.db.Exec(`
		INSERT INTO metadata_writeback(comic_id, status, attempts, error, updated_at)
		SELECT i.id, 'pending', 0, NULL, ?
		  FROM issues i
		 WHERE i.series_id IN (SELECT series_id FROM series_match WHERE state = ?)
		    OR i.series_id IN (SELECT st.series_id FROM enrichment_state st JOIN series_enrichment se ON se.series_id = st.series_id
		                       WHERE st.status = 'enriched' AND se.comicvine_volume_id <> 0)
		ON CONFLICT(comic_id) DO UPDATE SET status='pending', attempts=0, error=NULL, updated_at=excluded.updated_at`,
		now, MatchStateConfirmed)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ConfirmedSeriesMissingVolumeName lists confirmed series with a volume but
// no stored canonical volume_name — confirmed before Apply recorded it.
func (s *Store) ConfirmedSeriesMissingVolumeName() ([]string, error) {
	rows, err := s.db.Query(`
		SELECT sm.series_id
		  FROM series_match sm
		  LEFT JOIN series_enrichment se ON se.series_id = sm.series_id
		 WHERE sm.state = ? AND sm.volume_id != '' AND COALESCE(se.volume_name, '') = ''
		 ORDER BY sm.series_id`, MatchStateConfirmed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ConfirmedSeriesMissingCreatorIDs lists confirmed series matched to a
// ComicVine volume whose stored creators still carry no ComicVine person
// id — confirmed (or re-matched) before Apply started backfilling ids, so
// re-running the matcher alone never fixes them (match/runner.go skips
// already-confirmed series). Excludes:
//   - series with no comicvine_volume_id: Metron/GCD-sourced series never
//     get a CV id, so re-applying them here would be a no-op every run.
//   - series with no creators (nothing to backfill) or whose creators were
//     hand-edited (manual_fields), which Apply must never overwrite.
//   - series whose creators already carry an id (already backfilled).
func (s *Store) ConfirmedSeriesMissingCreatorIDs() ([]string, error) {
	rows, err := s.db.Query(`
		SELECT sm.series_id
		  FROM series_match sm
		  JOIN series_enrichment se ON se.series_id = sm.series_id
		 WHERE sm.state = ?
		   AND sm.volume_id != ''
		   AND se.comicvine_volume_id != 0
		   AND se.creators NOT IN ('', '[]')
		   AND se.creators NOT LIKE '%"id":%'
		   AND se.manual_fields NOT LIKE '%"creators"%'
		   AND se.manual_fields NOT LIKE '%"writer"%' AND se.manual_fields NOT LIKE '%"penciller"%'
		 ORDER BY sm.series_id`, MatchStateConfirmed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) NextWritebackJob() (string, bool, error) {
	var id string
	err := s.db.QueryRow(`SELECT comic_id FROM metadata_writeback
		WHERE status='pending' AND attempts < 3
		ORDER BY updated_at ASC LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return id, true, nil
}

func (s *Store) MarkWritebackDone(comicID string) error {
	_, err := s.db.Exec(`UPDATE metadata_writeback SET status='done', error=NULL, updated_at=? WHERE comic_id=?`,
		time.Now().UnixMilli(), comicID)
	return err
}

// NoteWrote remembers what LCS put into a comic's file, by field, beside what it
// put there before: that can be replaced later, and what others wrote not always.
func (s *Store) NoteWrote(comicID string, fields map[string]string) error {
	var raw string
	if err := s.db.QueryRow(`SELECT wrote FROM metadata_writeback WHERE comic_id = ?`, comicID).Scan(&raw); err != nil {
		return err
	}
	all := map[string]string{}
	_ = json.Unmarshal([]byte(raw), &all)
	maps.Copy(all, fields)
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE metadata_writeback SET wrote = ? WHERE comic_id = ?`, string(b), comicID)
	return err
}

// NoteLeftAs remembers the comic's file as it is now, written by LCS, with the
// comic kept as it was before.
func (s *Store) NoteLeftAs(comicID string, f FileStamp) error {
	_, err := s.db.Exec(`UPDATE metadata_writeback SET left_size = ?, left_mtime = ? WHERE comic_id = ?`, f.Size, f.MTime, comicID)
	return err
}

// LeftAs reports whether a comic's file is still the one NoteLeftAs saw. Some
// drives round the time to two seconds.
func (s *Store) LeftAs(comicID string, f FileStamp) bool {
	var size, mtime int64
	err := s.db.QueryRow(`SELECT left_size, left_mtime FROM metadata_writeback WHERE comic_id = ?`, comicID).Scan(&size, &mtime)
	return err == nil && size > 0 && size == f.Size && max(mtime-f.MTime, f.MTime-mtime) <= 2000
}

// canHold is whether an issue (issues as i) has a file that details can go into.
const canHold = `i.filename NOT LIKE '%.pdf' AND i.filename NOT LIKE '%.epub'`

// WritebackWaiting counts the comics whose details are still to be written, and
// the series they are in.
func (s *Store) WritebackWaiting() (comics, series int, err error) {
	err = s.db.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT i.series_id) FROM metadata_writeback w JOIN issues i ON i.id = w.comic_id
		WHERE w.status = 'pending' AND w.attempts < 3 AND `+canHold).Scan(&comics, &series)
	return comics, series, err
}

// WaitingComic is a comic whose details are still to be written.
type WaitingComic struct {
	ID       string `json:"comic_id"`
	SeriesID string `json:"series_id"`
	Series   string `json:"series"`
	Filename string `json:"filename"`
}

// ListWritebackWaiting lists them, by series, at most limit.
func (s *Store) ListWritebackWaiting(limit int) ([]WaitingComic, error) {
	rows, err := s.db.Query(`SELECT i.id, s.id, s.name, i.filename FROM metadata_writeback w JOIN issues i ON i.id = w.comic_id
		JOIN series s ON s.id = i.series_id WHERE w.status = 'pending' AND w.attempts < 3 AND `+canHold+`
		ORDER BY s.name COLLATE NOCASE, s.id, i.position LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WaitingComic{}
	for rows.Next() {
		var c WaitingComic
		if err := rows.Scan(&c.ID, &c.SeriesID, &c.Series, &c.Filename); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// LeaveOutWaiting has the comics that wait now left as they are, until something
// new is known of them or BringBackLeftOut. It returns how many.
func (s *Store) LeaveOutWaiting() (int, error) { return s.turnWriteback("pending", "left_out") }

// BringBackLeftOut has what LeaveOutWaiting left out written after all.
func (s *Store) BringBackLeftOut() (int, error) { return s.turnWriteback("left_out", "pending") }

func (s *Store) turnWriteback(from, to string) (int, error) {
	res, err := s.db.Exec(`UPDATE metadata_writeback SET status = ?, attempts = 0, error = NULL, updated_at = ? WHERE status = ?`,
		to, time.Now().UnixMilli(), from)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func (s *Store) MarkWritebackError(comicID, msg string) error {
	_, err := s.db.Exec(`UPDATE metadata_writeback
		SET attempts = attempts + 1,
		    error = ?,
		    status = CASE WHEN attempts + 1 >= 3 THEN 'error' ELSE 'pending' END,
		    updated_at = ?
		WHERE comic_id = ?`, msg, time.Now().UnixMilli(), comicID)
	return err
}

// WritebackStatusForSeries returns comicID -> [status, error] for issues
// of a series that have a writeback row.
func (s *Store) WritebackStatusForSeries(seriesID string) (map[string][2]string, error) {
	rows, err := s.db.Query(`SELECT w.comic_id, w.status, COALESCE(w.error, '')
		FROM metadata_writeback w JOIN issues i ON i.id = w.comic_id
		WHERE i.series_id = ?`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][2]string{}
	for rows.Next() {
		var id, status, errMsg string
		if err := rows.Scan(&id, &status, &errMsg); err != nil {
			return nil, err
		}
		out[id] = [2]string{status, errMsg}
	}
	return out, rows.Err()
}

// CountWritebackByStatus returns the number of writeback rows in each status
// (pending / done / error), for the match console summary and /healthz. Only
// rows whose issue still exists count: a file renamed outside the id
// migration leaves its old row behind, and that row's error is moot.
func (s *Store) CountWritebackByStatus() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT w.status, COUNT(*) FROM metadata_writeback w
		JOIN issues i ON i.id = w.comic_id GROUP BY w.status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		out[status] = n
	}
	return out, rows.Err()
}

func (s *Store) MigrateWritebackID(oldID, newID string) error {
	_, err := s.db.Exec(`UPDATE OR REPLACE metadata_writeback SET comic_id=? WHERE comic_id=?`, newID, oldID)
	return err
}
