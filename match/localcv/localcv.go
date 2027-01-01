// Package localcv provides read-only access to the offline ComicVine dump
// (localcv.db). The dump is never written to.
package localcv

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mattn/go-sqlite3"
)

var ErrNotFound = errors.New("localcv: not found")

// Issue is a fully-resolved issue: its own fields plus the volume and
// publisher it belongs to.
type Issue struct {
	IssueID          int64
	VolumeID         int64
	IssueNumber      string
	IssueName        string
	CoverDate        string
	ImageURL         string
	Description      string
	PersonCredits    string // raw JSON array as stored in the dump
	CharacterCredits string
	VolumeName       string
	VolumeStartYear  string
	Publisher        string
	// VolumeIssueCount is cv_volume.count_of_issues; 0 when unknown. A
	// one-issue volume is how ComicVine files a standalone trade.
	VolumeIssueCount int
	VolumeAliases    []string // see Volume.Aliases
	// Genre, PageCount, CharacterNames are populated by the GCD reader
	// (CV dump lacks genre/page_count); CharacterNames is also filled by the
	// CV reader (Task 3) from character_credits so consumers read one field.
	Genre          string
	PageCount      float64
	CharacterNames []string
}

type DB struct {
	path  string
	now   atomic.Pointer[opened]
	empty bool
}

// opened is the file as it was when it was opened.
type opened struct {
	db *sql.DB
	// aliases is where a volume's other names are, in SQL. Not every file has them.
	aliases string
}

// Open opens the ComicVine dump read-only. Immutable mode is deliberately not
// used: the dump may be replaced on disk between runs.
func Open(path string) (*DB, error) {
	o, err := open(path)
	if err != nil {
		return nil, err
	}
	d := &DB{path: path}
	d.now.Store(o)
	return d, nil
}

// Empty is a ComicVine file with nothing in it, for matching with another database alone:
// all that asks it finds nothing.
func Empty() (*DB, error) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // each connection has a memory of its own
	db.SetConnMaxLifetime(0)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(`
		CREATE TABLE cv_publisher (id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE cv_volume (id INTEGER PRIMARY KEY, name TEXT, aliases TEXT, start_year TEXT,
			publisher_id INTEGER, count_of_issues INTEGER, description TEXT);
		CREATE TABLE cv_issue (id INTEGER PRIMARY KEY, volume_id INTEGER, name TEXT, issue_number TEXT,
			cover_date TEXT, image_url TEXT, description TEXT, person_credits TEXT,
			character_credits TEXT, story_arc_credits TEXT);
		CREATE TABLE comic_files (cvid INTEGER, first_page_md5 TEXT)`); err != nil {
		db.Close()
		return nil, err
	}
	d := &DB{empty: true}
	d.now.Store(&opened{db: db, aliases: "COALESCE(v.aliases, '')"})
	return d, nil
}

// IsEmpty is whether d came from Empty, so that nobody reads comics to ask it.
func (d *DB) IsEmpty() bool { return d.empty }

// closeAfter is how long the file that was there before stays open for what is still
// reading it.
const closeAfter = time.Minute

// Reopen reads the file that is at the path now: another one was put there, or its
// drive was away. What was open stays in use when that can't be.
func (d *DB) Reopen() error {
	o, err := open(d.path)
	if err != nil {
		return err
	}
	was := d.now.Swap(o)
	time.AfterFunc(closeAfter, func() { was.db.Close() })
	return nil
}

func open(path string) (*opened, error) {
	// mattn/go-sqlite3 only honors query-string params (mode=ro included) when
	// the DSN carries a "file:" prefix — otherwise it silently drops them and
	// opens SQLITE_OPEN_READWRITE|SQLITE_OPEN_CREATE regardless.
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	if err := Check(db, path,
		issueSelect("''")+` LIMIT 1`,
		`SELECT id, name, start_year, publisher_id, count_of_issues, description FROM cv_volume LIMIT 1`,
		`SELECT cvid, first_page_md5 FROM comic_files LIMIT 1`,
	); err != nil {
		db.Close()
		return nil, err
	}
	o := &opened{db: db, aliases: "''"}
	if rows, err := db.Query(`SELECT aliases FROM cv_volume LIMIT 1`); err == nil {
		rows.Close()
		o.aliases = "COALESCE(v.aliases, '')"
	}
	return o, nil
}

// Why a file can't be used, for errors.Is. Any other error from Open means that
// it is there and can't be read.
var (
	ErrMissing = errors.New("the file isn't there")
	ErrNotData = errors.New("it isn't a matching data file")
	ErrDamaged = errors.New("the file is damaged")
)

// Check asks the file at path the questions, which read a little of all that matching
// reads. SQLite opens any file, and
// says what is wrong with it only when it is asked for something.
func Check(db *sql.DB, path string, questions ...string) error {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrMissing, path)
	}
	if err != nil {
		return err
	}
	if fi.IsDir() || fi.Size() == 0 {
		return ErrNotData
	}
	f, err := os.Open(path) // SQLite only says that it couldn't
	if err != nil {
		return err
	}
	f.Close()
	for _, q := range questions {

		rows, err := db.Query(q)
		if err == nil {
			rows.Next()
			err = rows.Err()
			rows.Close()
		}
		var bad sqlite3.Error
		switch {
		case err == nil:
		case errors.As(err, &bad) && bad.Code == sqlite3.ErrCorrupt:
			return fmt.Errorf("%w: %v", ErrDamaged, err)
		case errors.As(err, &bad) && (bad.Code == sqlite3.ErrNotADB || bad.Code == sqlite3.ErrError): // no such table
			return fmt.Errorf("%w: %v", ErrNotData, err)
		default:
			return err
		}
	}
	return nil
}

func (d *DB) Close() error { return d.now.Load().db.Close() }

func issueSelect(aliases string) string {
	return `
	SELECT i.id, i.volume_id,
	       COALESCE(i.issue_number, ''), COALESCE(i.name, ''),
	       COALESCE(i.cover_date, ''), COALESCE(i.image_url, ''),
	       COALESCE(i.description, ''), COALESCE(i.person_credits, ''),
	       COALESCE(i.character_credits, ''),
	       COALESCE(v.name, ''), COALESCE(v.start_year, ''),
	       COALESCE(p.name, ''), COALESCE(v.count_of_issues, 0), ` + aliases + `
	  FROM cv_issue i
	  JOIN cv_volume v ON v.id = i.volume_id
	  LEFT JOIN cv_publisher p ON p.id = v.publisher_id`
}

// splitAliases reads a volume's other names: one a line, as ComicVine gives them,
// or a JSON list.
func splitAliases(raw string) []string {
	var out []string
	if strings.HasPrefix(raw, "[") && json.Unmarshal([]byte(raw), &out) == nil {
		return out
	}
	for _, a := range strings.Split(raw, "\n") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// characterNames extracts names from ComicVine's character_credits JSON
// (`[{"id":…,"name":"…"}]`). A blank or malformed value yields nil.
func characterNames(raw string) []string {
	if raw == "" {
		return nil
	}
	var arr []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, c := range arr {
		if c.Name != "" {
			out = append(out, c.Name)
		}
	}
	return out
}

func (d *DB) scanIssue(row *sql.Row) (*Issue, error) {
	var iss Issue
	var aliases string
	err := row.Scan(&iss.IssueID, &iss.VolumeID, &iss.IssueNumber, &iss.IssueName,
		&iss.CoverDate, &iss.ImageURL, &iss.Description, &iss.PersonCredits,
		&iss.CharacterCredits, &iss.VolumeName, &iss.VolumeStartYear, &iss.Publisher,
		&iss.VolumeIssueCount, &aliases)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	iss.CharacterNames, iss.VolumeAliases = characterNames(iss.CharacterCredits), splitAliases(aliases)
	return &iss, nil
}

// IssueByFirstPageMD5 resolves a comic archive's first-page MD5 to a
// ComicVine issue via the dump's 560k-row scene-release index.
//
// The ORDER BY is load-bearing, not decoration. 491 hashes in the dump map to
// more than one issue id (variant covers and reprints share a first page), and
// without an explicit ordering SQLite is free to return either one — so the
// same file could match different issues on different runs. That
// nondeterminism is unacceptable in a tool whose contract is that a human can
// trust what they confirmed, so we pin the lowest id: an arbitrary choice, but
// a stable one.
func (d *DB) IssueByFirstPageMD5(md5hex string) (*Issue, error) {
	o := d.now.Load()
	if md5hex == "" {
		return nil, ErrNotFound
	}
	return d.scanIssue(o.db.QueryRow(
		issueSelect(o.aliases)+` WHERE i.id = (SELECT cvid FROM comic_files WHERE first_page_md5 = ? ORDER BY cvid LIMIT 1)`,
		md5hex))
}

// IssueByID resolves a known ComicVine issue id.
func (d *DB) IssueByID(issueID int64) (*Issue, error) {
	o := d.now.Load()
	return d.scanIssue(o.db.QueryRow(issueSelect(o.aliases)+` WHERE i.id = ?`, issueID))
}

// IssuesByVolume returns every issue in a volume, for number-based binding.
// Fetch the whole volume once per series rather than querying per issue —
// volumes hold tens to low hundreds of issues, so one query beats N.
func (d *DB) IssuesByVolume(volumeID int64) ([]Issue, error) {
	o := d.now.Load()
	rows, err := o.db.Query(issueSelect(o.aliases)+` WHERE i.volume_id = ?`, volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	issues := make([]Issue, 0)
	for rows.Next() {
		var iss Issue
		var aliases string
		if err := rows.Scan(&iss.IssueID, &iss.VolumeID, &iss.IssueNumber, &iss.IssueName,
			&iss.CoverDate, &iss.ImageURL, &iss.Description, &iss.PersonCredits,
			&iss.CharacterCredits, &iss.VolumeName, &iss.VolumeStartYear, &iss.Publisher,
			&iss.VolumeIssueCount, &aliases); err != nil {
			return nil, err
		}
		iss.CharacterNames, iss.VolumeAliases = characterNames(iss.CharacterCredits), splitAliases(aliases)
		issues = append(issues, iss)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return issues, nil
}

// CoversByVolume is IssuesByVolume with only each issue's number and picture, for
// lists of many volumes.
func (d *DB) CoversByVolume(volumeID int64) ([]Issue, error) {
	o := d.now.Load()
	rows, err := o.db.Query(`SELECT id, COALESCE(issue_number, ''), COALESCE(image_url, '') FROM cv_issue WHERE volume_id = ?`, volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Issue
	for rows.Next() {
		i := Issue{VolumeID: volumeID}
		if err := rows.Scan(&i.IssueID, &i.IssueNumber, &i.ImageURL); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// CreditsByVolume returns the person_credits of a volume's issues, in the order
// they came out.
func (d *DB) CreditsByVolume(volumeID int64) ([]string, error) {
	o := d.now.Load()
	rows, err := o.db.Query(`SELECT person_credits FROM cv_issue
		WHERE volume_id = ? AND COALESCE(person_credits, '') NOT IN ('', '[]')
		ORDER BY COALESCE(cover_date, ''), id`, volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}

// Volume is a bare cv_volume row plus its publisher name.
type Volume struct {
	VolumeID    int64
	Name        string
	StartYear   string
	Publisher   string
	Description string
	Aliases     []string // the other names it goes by
	// IssueCount is cv_volume.count_of_issues; 0 when unknown.
	IssueCount int
}

// AllVolumes returns every volume's id, name, start year, publisher and issue
// count — no descriptions, so the whole dump fits in a few tens of MB and
// loads in well under a second. Callers index it by canonical name.
func (d *DB) AllVolumes() ([]Volume, error) {
	o := d.now.Load()
	rows, err := o.db.Query(`
		SELECT v.id, v.name, COALESCE(v.start_year, ''), COALESCE(p.name, ''),
		       COALESCE(v.count_of_issues, 0), ` + o.aliases + `
		  FROM cv_volume v
		  LEFT JOIN cv_publisher p ON p.id = v.publisher_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Volume
	for rows.Next() {
		var v Volume
		var aliases string
		if err := rows.Scan(&v.VolumeID, &v.Name, &v.StartYear, &v.Publisher, &v.IssueCount, &aliases); err != nil {
			return nil, err
		}
		v.Aliases = splitAliases(aliases)
		out = append(out, v)
	}
	return out, rows.Err()
}

// ArcCredit is one (issue, story arc) pairing read out of cv_issue's
// story_arc_credits JSON.
type ArcCredit struct {
	IssueID int64
	ArcID   int64
	ArcName string
}

// arcCreditsChunk caps the IN-clause size per query; SQLite's default
// SQLITE_MAX_VARIABLE_NUMBER is far higher, but staying well under it keeps
// this robust across builds that lower it.
const arcCreditsChunk = 500

// ArcCredits returns one ArcCredit per (issue, arc) pairing for the given
// ComicVine issue ids. An issue with empty or malformed story_arc_credits
// JSON contributes nothing (not an error).
func (d *DB) ArcCredits(issueIDs []int64) ([]ArcCredit, error) {
	o := d.now.Load()
	var out []ArcCredit
	for len(issueIDs) > 0 {
		n := len(issueIDs)
		if n > arcCreditsChunk {
			n = arcCreditsChunk
		}
		chunk := issueIDs[:n]
		issueIDs = issueIDs[n:]

		args := make([]interface{}, len(chunk))
		placeholders := make([]byte, 0, len(chunk)*2)
		for i, id := range chunk {
			args[i] = id
			if i > 0 {
				placeholders = append(placeholders, ',')
			}
			placeholders = append(placeholders, '?')
		}

		rows, err := o.db.Query(
			`SELECT id, COALESCE(story_arc_credits, '') FROM cv_issue WHERE id IN (`+string(placeholders)+`)`,
			args...)
		if err != nil {
			return nil, err
		}
		err = func() error {
			defer rows.Close()
			for rows.Next() {
				var issueID int64
				var raw string
				if err := rows.Scan(&issueID, &raw); err != nil {
					return err
				}
				if raw == "" {
					continue
				}
				var arcs []struct {
					ID   int64  `json:"id"`
					Name string `json:"name"`
				}
				if err := json.Unmarshal([]byte(raw), &arcs); err != nil {
					continue
				}
				for _, a := range arcs {
					out = append(out, ArcCredit{IssueID: issueID, ArcID: a.ID, ArcName: a.Name})
				}
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// VolumeByID resolves one volume; ErrNotFound when the dump lacks it.
func (d *DB) VolumeByID(id int64) (*Volume, error) {
	o := d.now.Load()
	var v Volume
	var aliases string
	err := o.db.QueryRow(`
		SELECT v.id, v.name, COALESCE(v.start_year, ''), COALESCE(p.name, ''),
		       COALESCE(v.description, ''), COALESCE(v.count_of_issues, 0), `+o.aliases+`
		  FROM cv_volume v
		  LEFT JOIN cv_publisher p ON p.id = v.publisher_id
		 WHERE v.id = ?`, id).
		Scan(&v.VolumeID, &v.Name, &v.StartYear, &v.Publisher, &v.Description, &v.IssueCount, &aliases)
	v.Aliases = splitAliases(aliases)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}
