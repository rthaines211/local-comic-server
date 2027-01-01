package store

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The last changes to matches, and to the details of several series at once, each
// with what was there before, so that any of them can be taken back.
const changesSchema = `
	CREATE TABLE IF NOT EXISTS changes (
		id        INTEGER PRIMARY KEY AUTOINCREMENT,
		at        INTEGER NOT NULL,            -- unix ms
		kind      TEXT NOT NULL,               -- 'match' or 'details'
		by_lcs    INTEGER NOT NULL DEFAULT 0,  -- 1 = no person did it
		series_id TEXT NOT NULL DEFAULT '',    -- of a match; '' for several series
		was       TEXT NOT NULL,               -- JSON: MatchIs, or DetailsChange
		now       TEXT NOT NULL,               -- JSON: MatchIs, or ''
		before    BLOB NOT NULL,               -- JSON with gzip: matchRows, or []detailsBefore
		undone_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_changes_series ON changes(series_id);`

// keptChanges is how many are kept that people made, and as many that LCS did: a
// first scan of a big library must not push out what a person decided.
const keptChanges = 50

// What a series' match can be, for Change.
const (
	MatchIsOpen       = "open" // nobody decided yet
	MatchIsMatched    = "matched"
	MatchIsSkipped    = "skipped" // a person said it has none
	MatchIsCollection = "collection"
)

// MatchIs is what a series is matched to.
type MatchIs struct {
	State    string `json:"state"`
	Source   string `json:"source,omitempty"`
	VolumeID string `json:"volume_id,omitempty"`
	// As the match itself says, "" and 0 when it wasn't noted.
	Name      string `json:"name,omitempty"`
	Publisher string `json:"publisher,omitempty"`
	Year      int    `json:"year,omitempty"`
}

func (m MatchIs) same(o MatchIs) bool {
	return m.State == o.State && m.Source == o.Source && m.VolumeID == o.VolumeID
}

// DetailsChange is a change to the details of several series at once.
type DetailsChange struct {
	Series int               `json:"series"`
	Fields map[string]string `json:"fields"` // what each was changed to, as the app calls them
}

// Change is one of the last changes.
type Change struct {
	ID         int64
	At         int64
	ByLCS      bool
	SeriesID   string // "" for Details
	SeriesName string
	Was, Now   MatchIs
	Details    *DetailsChange
	Undone     bool
	CanUndo    bool // nothing changed the series' match since
}

// ErrChangedSince is why an undo is refused: something else was decided later.
var ErrChangedSince = errors.New("changed again since")

type row map[string]any

// matchRows is all that is stored of a series' match.
type matchRows struct {
	Match, MatchBefore, Issues, IssuesBefore, State, Series, Details []row
}

var matchTables = []struct {
	table, where string
	of           func(*matchRows) *[]row
}{
	{"series_match", `series_id = ?`, func(m *matchRows) *[]row { return &m.Match }},
	{"series_match_before", `series_id = ?`, func(m *matchRows) *[]row { return &m.MatchBefore }},
	{"issue_match", issuesOfSeries, func(m *matchRows) *[]row { return &m.Issues }},
	{"issue_match_before", issuesOfSeries, func(m *matchRows) *[]row { return &m.IssuesBefore }},
	{"enrichment_state", `series_id = ?`, func(m *matchRows) *[]row { return &m.State }},
	{"series_enrichment", `series_id = ?`, func(m *matchRows) *[]row { return &m.Series }},
	{"issue_enrichment", issuesOfSeries, func(m *matchRows) *[]row { return &m.Details }},
}

func rowsTx(tx *sql.Tx, query string, args ...any) ([]row, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []row
	for rows.Next() {
		vals, into := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			into[i] = &vals[i]
		}
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		r := row{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				vals[i] = string(b)
			}
			r[c] = vals[i]
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (r row) text(col string) string {
	switch v := r[col].(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

func (r row) num(col string) int64 {
	n, _ := strconv.ParseFloat(r.text(col), 64)
	return int64(n)
}

func insertRowTx(tx *sql.Tx, table string, r row) error {
	var cols []string
	var args []any
	for c, v := range r {
		if n, ok := v.(json.Number); ok {
			v = n.String() // the column makes a number of it
		}
		cols, args = append(cols, c), append(args, v)
	}
	_, err := tx.Exec(`INSERT INTO `+table+` (`+strings.Join(cols, ", ")+`) VALUES (?`+strings.Repeat(", ?", len(cols)-1)+`)`, args...)
	return err
}

func matchRowsTx(tx *sql.Tx, seriesID string) (*matchRows, error) {
	var m matchRows
	for _, t := range matchTables {
		rows, err := rowsTx(tx, `SELECT * FROM `+t.table+` WHERE `+t.where, seriesID)
		if err != nil {
			return nil, err
		}
		*t.of(&m) = rows
	}
	return &m, nil
}

// is tells what the rows say the match is. data says that a matching data file
// decides: then a series the worker is kept off (enrichment_state 'skipped') can
// well be waiting for a person.
func (m *matchRows) is(data bool) MatchIs {
	one := func(rows []row) row {
		if len(rows) == 0 {
			return row{}
		}
		return rows[0]
	}
	sm, es, se := one(m.Match), one(m.State), one(m.Series)
	named := func(source, volume string) MatchIs {
		is := MatchIs{State: MatchIsMatched, Source: source, VolumeID: volume}
		if se.text("volume_name") != "" {
			is.Name, is.Publisher, is.Year = se.text("volume_name"), se.text("publisher"), int(se.num("start_year"))
		}
		return is
	}
	switch {
	case sm.num("dont_match") != 0:
		return MatchIs{State: MatchIsSkipped}
	case sm.text("state") == MatchStateConfirmed && sm.text("volume_id") == "":
		return MatchIs{State: MatchIsCollection}
	case sm.text("state") == MatchStateConfirmed:
		return named(sm.text("source"), sm.text("volume_id"))
	case se.num("comicvine_volume_id") != 0:
		return named(SourceComicVine, se.text("comicvine_volume_id"))
	case es.text("status") == "queued" && es.num("chosen_volume_id") != 0: // its details are to come
		is := MatchIs{State: MatchIsMatched, Source: SourceComicVine, VolumeID: es.text("chosen_volume_id")}
		var cands []struct {
			ID        int64  `json:"volume_id"`
			Name      string `json:"name"`
			Publisher string `json:"publisher"`
			Year      int    `json:"start_year"`
		}
		_ = json.Unmarshal([]byte(es.text("candidates")), &cands)
		for _, c := range cands {
			if strconv.FormatInt(c.ID, 10) == is.VolumeID {
				is.Name, is.Publisher, is.Year = c.Name, c.Publisher, c.Year
			}
		}
		return is
	case es.text("status") == "enriched":
		return MatchIs{State: MatchIsCollection}
	case (es.text("status") == "skipped" || es.text("status") == "skipped_manual") && (!data || len(m.Match) == 0):
		return MatchIs{State: MatchIsSkipped}
	}
	return MatchIs{State: MatchIsOpen}
}

func (s *Store) matchNow(seriesID string, data bool) (*matchRows, MatchIs, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, MatchIs{}, err
	}
	defer tx.Rollback()
	m, err := matchRowsTx(tx, seriesID)
	if err != nil {
		return nil, MatchIs{}, err
	}
	return m, m.is(data), nil
}

// NoteMatch runs do, which may change a series' match, and keeps what was there
// before when it did. data is whether a matching data file decides, and byLCS
// whether no person asked for it. The error is do's.
func (s *Store) NoteMatch(seriesID string, data, byLCS bool, do func() error) error {
	before, was, err := s.matchNow(seriesID, data)
	if err != nil {
		return err
	}
	if err := do(); err != nil {
		return err
	}
	if err := s.noteMatch(seriesID, data, byLCS, before, was); err != nil {
		log.Printf("changes: %s: %v", seriesID, err) // the match itself is made
	}
	return nil
}

func (s *Store) noteMatch(seriesID string, data, byLCS bool, before *matchRows, was MatchIs) error {
	_, now, err := s.matchNow(seriesID, data)
	if err != nil || now.same(was) {
		return err
	}
	if was.State == MatchIsOpen {
		before.Series, before.Details = nil, nil // only what was typed, which is still there
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := addChangeTx(tx, "match", byLCS, seriesID, was, now, before); err != nil {
		return err
	}
	return tx.Commit()
}

func addChangeTx(tx *sql.Tx, kind string, byLCS bool, seriesID string, was, now, before any) (int64, error) {
	wasJSON, err := json.Marshal(was)
	if err != nil {
		return 0, err
	}
	nowJSON := []byte{}
	if now != nil {
		if nowJSON, err = json.Marshal(now); err != nil {
			return 0, err
		}
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if err := json.NewEncoder(z).Encode(before); err != nil {
		return 0, err
	}
	if err := z.Close(); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`INSERT INTO changes (at, kind, by_lcs, series_id, was, now, before) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		time.Now().UnixMilli(), kind, byLCS, seriesID, string(wasJSON), string(nowJSON), b.Bytes())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(`DELETE FROM changes WHERE by_lcs = ?1 AND id NOT IN
		(SELECT id FROM changes WHERE by_lcs = ?1 ORDER BY id DESC LIMIT ?2)`, byLCS, keptChanges)
	return id, err
}

// ListChanges returns the changes that are kept, the newest first, but not those
// of series that are hidden or gone. data: see NoteMatch.
func (s *Store) ListChanges(data bool) ([]Change, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := rowsTx(tx, `SELECT c.id, c.at, c.kind, c.by_lcs, c.series_id, COALESCE(s.name, '') AS name, c.was, c.now, c.undone_at
		FROM changes c LEFT JOIN series s ON s.id = c.series_id
		WHERE c.kind = 'details' OR s.id IS NOT NULL AND s.id NOT IN `+hiddenSeries+` ORDER BY c.id DESC`)
	if err != nil {
		return nil, err
	}
	out := make([]Change, 0, len(rows))
	is := map[string]MatchIs{}
	for _, r := range rows {
		c := Change{ID: r.num("id"), At: r.num("at"), ByLCS: r.num("by_lcs") != 0, SeriesID: r.text("series_id"),
			SeriesName: r.text("name"), Undone: r.num("undone_at") != 0}
		if r.text("kind") == "details" {
			c.Details = &DetailsChange{}
			if err := json.Unmarshal([]byte(r.text("was")), c.Details); err != nil {
				return nil, err
			}
			c.CanUndo = !c.Undone
			out = append(out, c)
			continue
		}
		if err := errors.Join(json.Unmarshal([]byte(r.text("was")), &c.Was), json.Unmarshal([]byte(r.text("now")), &c.Now)); err != nil {
			return nil, err
		}
		if _, ok := is[c.SeriesID]; !ok {
			m, err := matchRowsTx(tx, c.SeriesID)
			if err != nil {
				return nil, err
			}
			is[c.SeriesID] = m.is(data)
		}
		c.CanUndo = !c.Undone && is[c.SeriesID].same(c.Now)
		out = append(out, c)
	}
	// Two changes can have ended in the same match: the later one goes first.
	seen := map[string]bool{}
	for i := range out {
		if c := &out[i]; c.Details == nil && !c.Undone {
			c.CanUndo = c.CanUndo && !seen[c.SeriesID]
			seen[c.SeriesID] = true
		}
	}
	return out, nil
}

// UndoChange takes a change back, and returns the series it was about. What
// someone typed since stays. data: see NoteMatch; keepOff is for a data file with
// a ComicVine key beside it, whose worker is to leave the series alone.
func (s *Store) UndoChange(id int64, data, keepOff bool) (series []string, err error) {
	changes, err := s.ListChanges(data)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(changes, func(c Change) bool { return c.ID == id })
	if at < 0 {
		return nil, ErrNotFound
	}
	c := changes[at]
	if !c.CanUndo {
		return nil, ErrChangedSince
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var packed []byte
	if err := tx.QueryRow(`SELECT before FROM changes WHERE id = ? AND undone_at = 0`, id).Scan(&packed); err != nil {
		return nil, err
	}
	z, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(z)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if c.Details != nil {
		var before []detailsBefore
		if err := d.Decode(&before); err != nil {
			return nil, err
		}
		for _, b := range before {
			b.ID = currentID(tx, movedSeries, b.ID)
			ok, err := b.restoreTx(tx)
			if err != nil {
				return nil, err
			}
			if ok {
				series = append(series, b.ID)
			}
		}
	} else {
		var before matchRows
		if err := d.Decode(&before); err != nil {
			return nil, err
		}
		if err := before.restoreTx(tx, c.SeriesID, c.Was, data, keepOff); err != nil {
			return nil, err
		}
		series = []string{c.SeriesID}
	}
	if _, err := tx.Exec(`UPDATE changes SET undone_at = ? WHERE id = ?`, time.Now().UnixMilli(), id); err != nil {
		return nil, err
	}
	if err := touchTx(tx, series...); err != nil {
		return nil, err
	}
	return series, tx.Commit()
}

func (m *matchRows) restoreTx(tx *sql.Tx, seriesID string, was MatchIs, data, keepOff bool) error {
	now, err := matchRowsTx(tx, seriesID)
	if err != nil {
		return err
	}
	if err := clearMatchDetailsTx(tx, seriesID); err != nil {
		return err
	}
	for _, t := range matchTables[:5] { // issues' rows before their series'
		if _, err := tx.Exec(`DELETE FROM `+t.table+` WHERE `+t.where, seriesID); err != nil {
			return err
		}
	}
	if was.State == MatchIsOpen {
		m.leaveToPerson(now, seriesID, data, keepOff)
	}
	for _, t := range matchTables[:5] {
		for _, r := range *t.of(m) {
			if _, ok := r["series_id"]; ok {
				r["series_id"] = seriesID
			}
			if id := r.text("issue_id"); id != "" {
				id = currentID(tx, movedComic, id)
				var here bool
				if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM issues WHERE id = ? AND series_id = ?)`, id, seriesID).Scan(&here); err != nil {
					return err
				}
				if !here {
					continue // the comic is gone
				}
				r["issue_id"] = id
			}
			if err := insertRowTx(tx, t.table, r); err != nil {
				return err
			}
		}
	}
	for _, r := range m.Series {
		if err := restoreSeriesDetailsTx(tx, seriesID, r); err != nil {
			return err
		}
	}
	typedNow := map[string]string{}
	for _, r := range now.Details {
		typedNow[r.text("issue_id")] = r.text("manual_fields")
	}
	for _, r := range m.Details {
		id := currentID(tx, movedComic, r.text("issue_id"))
		var here bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM issues WHERE id = ? AND series_id = ?)`, id, seriesID).Scan(&here); err != nil {
			return err
		}
		if !here || r.num("comicvine_issue_id") == 0 {
			continue
		}
		// What was typed then and handed back since is no longer anyone's.
		text := func(col string) string {
			if isNoted(r.text("manual_fields"), col) && !isNoted(typedNow[id], col) {
				return ""
			}
			return r.text(col)
		}
		pages, _ := strconv.ParseFloat(r.text("page_count"), 64)
		if err := upsertIssueEnrichment(tx, IssueEnrichment{IssueID: id, VineID: int(r.num("comicvine_issue_id")), Title: text("title"),
			Summary: text("summary"), CoverDate: text("cover_date"), PageCount: pages, Characters: r.text("characters"),
			Creators: r.text("creators"), EnrichedAt: r.num("enriched_at")}); err != nil {
			return err
		}
	}
	return nil
}

// leaveToPerson has a series that nobody had decided about wait for a person, not
// be looked up and matched the same way again.
func (m *matchRows) leaveToPerson(now *matchRows, seriesID string, data, keepOff bool) {
	if data {
		if len(m.Match) == 0 {
			m.Match = []row{{"series_id": seriesID, "source": SourceComicVine, "state": MatchStateNoMatch, "updated_at": time.Now().UnixMilli()}}
		}
		if keepOff {
			m.State = []row{{"series_id": seriesID, "status": "skipped"}}
		}
		return
	}
	state := row{"series_id": seriesID, "status": "unmatched"}
	for _, rows := range [][]row{now.State, m.State} { // what it could be, as looked up last
		if len(rows) > 0 && rows[0].text("candidates") != "" && rows[0].text("candidates") != "[]" {
			state["status"], state["candidates"] = "pending_review", rows[0]["candidates"]
			break
		}
	}
	m.State = []row{state}
}

func restoreSeriesDetailsTx(tx *sql.Tx, seriesID string, r row) error {
	if r.text("status") == "manual" { // there was no match
		return nil
	}
	typed, err := typedInTx(tx, seriesID)
	if err != nil {
		return err
	}
	noted := r.text("manual_fields")
	gone := func(col string) bool { return isNoted(noted, col) && !typed(col) }
	text := func(col string) string {
		if gone(col) {
			return ""
		}
		return r.text(col)
	}
	var credits []Creator
	_ = json.Unmarshal([]byte(r.text("creators")), &credits)
	credits = keepJobs(credits, func(job string) bool {
		return !(gone("writer") && WriterJob(job) || gone("penciller") && PencillerJob(job))
	})
	creators, err := json.Marshal(credits)
	if err != nil {
		return err
	}
	year := int(r.num("start_year"))
	if gone("start_year") {
		year = 0
	}
	return upsertSeriesEnrichmentTx(tx, SeriesEnrichment{SeriesID: seriesID, VolumeID: int(r.num("comicvine_volume_id")),
		VolumeName: r.text("volume_name"), Description: text("description"), Publisher: text("publisher"), StartYear: year,
		Creators: string(creators), Genre: r.text("genre"), GCDSeriesID: int(r.num("gcd_series_id")),
		SecondarySource: r.text("secondary_source"), Status: r.text("status"), EnrichedAt: r.num("enriched_at")})
}

// isNoted is whether col is in a row's manual_fields.
func isNoted(manual, col string) bool { return strings.Contains(manual, `"`+col+`"`) }

// ManyPatch is what several series can be given at once. Nil fields stay.
type ManyPatch struct {
	Publisher, Writer, Penciller *string
	Genres                       *[]string
}

func (p ManyPatch) fields() map[string]string {
	out := map[string]string{}
	for f, v := range map[string]*string{"publisher": p.Publisher, "writer": p.Writer, "penciller": p.Penciller} {
		if v != nil {
			out[f] = *v
		}
	}
	if p.Genres != nil {
		out["genres"] = strings.Join(typedGenres(*p.Genres), ", ")
	}
	return out
}

// detailsBefore is what one series had, and what each changed field was right
// after the change.
type detailsBefore struct {
	ID      string            `json:"id"`
	Series  map[string]string `json:"series"` // publisher, writer, penciller of the row in series
	Genres  []string          `json:"genres"`
	Match   []row             `json:"match"` // the row in series_enrichment, if any
	Changed map[string]string `json:"changed"`
}

func detailsNowTx(tx *sql.Tx, id string) (b detailsBefore, err error) {
	rows, err := rowsTx(tx, `SELECT publisher, writer, penciller FROM series WHERE id = ?`, id)
	if err != nil {
		return b, err
	}
	if len(rows) == 0 {
		return b, ErrNotFound
	}
	b = detailsBefore{ID: id, Series: map[string]string{}}
	for _, f := range []string{"publisher", "writer", "penciller"} {
		b.Series[f] = rows[0].text(f)
	}
	if rows, err = rowsTx(tx, `SELECT genre FROM series_genres WHERE series_id = ? ORDER BY genre`, id); err != nil {
		return b, err
	}
	for _, r := range rows {
		b.Genres = append(b.Genres, r.text("genre"))
	}
	b.Match, err = rowsTx(tx, `SELECT * FROM series_enrichment WHERE series_id = ?`, id)
	return b, err
}

func (b detailsBefore) match() row {
	if len(b.Match) == 0 {
		return row{}
	}
	return b.Match[0]
}

func (b detailsBefore) credits() (list []Creator) {
	_ = json.Unmarshal([]byte(b.match().text("creators")), &list)
	return list
}

// says is what the series says in a field someone may have typed.
func (b detailsBefore) says(field string) string {
	switch field {
	case "publisher":
		return b.match().text("publisher")
	case "writer":
		return namesWith(b.credits(), WriterJob)
	case "penciller":
		return namesWith(b.credits(), PencillerJob)
	}
	return strings.Join(b.Genres, ", ")
}

// UpdateManySeries gives several series the same details, as typed by a person,
// in one go: all of them or, with an error, none. It returns the change for
// UndoChange and which series it was; one that is gone is left out.
func (s *Store) UpdateManySeries(ids []string, p ManyPatch) (change int64, done []string, err error) {
	fields := p.fields()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	var before []detailsBefore
	for _, id := range ids {
		if slices.Contains(done, id) {
			continue
		}
		was, err := detailsNowTx(tx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return 0, nil, err
		}
		if err := updateSeriesTx(tx, id, SeriesMetadataPatch{Publisher: p.Publisher, Writer: p.Writer, Penciller: p.Penciller, Genres: p.Genres}); err != nil {
			return 0, nil, err
		}
		now, err := detailsNowTx(tx, id)
		if err != nil {
			return 0, nil, err
		}
		was.Changed = map[string]string{}
		for f := range fields {
			was.Changed[f] = now.says(f)
		}
		before, done = append(before, was), append(done, id)
	}
	if len(done) == 0 {
		return 0, nil, ErrNotFound
	}
	if change, err = addChangeTx(tx, "details", false, "", DetailsChange{Series: len(done), Fields: fields}, nil, before); err != nil {
		return 0, nil, err
	}
	if err := touchTx(tx, done...); err != nil {
		return 0, nil, err
	}
	return change, done, tx.Commit()
}

// restoreTx puts back what a series had in the changed fields. One that says
// something else by now was changed later, and stays. ok is false when nothing
// was put back.
func (b detailsBefore) restoreTx(tx *sql.Tx) (ok bool, err error) {
	now, err := detailsNowTx(tx, b.ID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	was, is := b.match(), now.match()
	// With another match since, what the old one said is no longer true.
	sameMatch := is.text("comicvine_volume_id") == was.text("comicvine_volume_id") && is.text("gcd_series_id") == was.text("gcd_series_id") ||
		is.num("comicvine_volume_id") == 0 && len(b.Match) == 0
	noted, manual := was.text("manual_fields"), is.text("manual_fields")
	credits, publisher := now.credits(), is.text("publisher")
	for f, changed := range b.Changed {
		if now.says(f) != changed {
			continue
		}
		ok = true
		if err := noteTypedAt(tx, b.ID, 0, []string{f}); err != nil {
			return false, err
		}
		typed := isNoted(noted, f)
		if !typed && !(isNoted(noted, "creators") && (f == "writer" || f == "penciller")) {
			manual = withoutNote(manual, f)
		}
		if f == "genres" {
			if err := setGenresTx(tx, b.ID, b.Genres); err != nil {
				return false, err
			}
			continue
		}
		if _, err := tx.Exec(`UPDATE series SET `+f+` = ? WHERE id = ?`, b.Series[f], b.ID); err != nil {
			return false, err
		}
		keep := sameMatch || typed
		if f == "publisher" {
			publisher = ""
			if keep {
				publisher = was.text("publisher")
			}
			continue
		}
		job := WriterJob
		if f == "penciller" {
			job = PencillerJob
		}
		credits = keepJobs(credits, func(j string) bool { return !job(j) })
		if keep {
			credits = mergePeople(credits, keepJobs(b.credits(), job))
		}
	}
	if !ok {
		return false, nil
	}
	list, err := json.Marshal(append([]Creator{}, credits...))
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE series_enrichment SET publisher = ?, creators = ?, manual_fields = ? WHERE series_id = ?`,
		publisher, string(list), manual, b.ID); err != nil {
		return false, err
	}
	// A "manual" row with nothing noted would count as all typed.
	_, err = tx.Exec(`DELETE FROM series_enrichment WHERE series_id = ? AND status = 'manual' AND manual_fields IN ('', '[]')`, b.ID)
	return true, err
}

// mergePeople adds credits to a list, each to the person's own when they are in it.
func mergePeople(list, more []Creator) []Creator {
	for _, c := range more {
		at := slices.IndexFunc(list, func(h Creator) bool { return h.ID == c.ID && h.Name == c.Name })
		if at < 0 {
			list = append(list, c)
			continue
		}
		list[at].Role = c.Role + ", " + list[at].Role
	}
	return list
}

func withoutNote(manual, col string) string {
	var set []string
	_ = json.Unmarshal([]byte(manual), &set)
	out, err := json.Marshal(append([]string{}, slices.DeleteFunc(set, func(c string) bool { return c == col })...))
	if err != nil {
		return manual
	}
	return string(out)
}
