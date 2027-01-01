package store

import (
	"cmp"
	"database/sql"
	"encoding/base64"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/match/parse"
)

// issues.position is the order a series is shown and read in everywhere. This
// file works it out from the issue numbers, because file names don't always
// sort: "Absolute Batman #11.cbz" comes before "Absolute Batman 001.cbz".

var (
	// "01 - Avengers 5.cbz", "001 Thor 7.cbz": someone numbered the files in
	// the order to read them.
	orderLeadRe = regexp.MustCompile(`^(?:(0\d{1,3})|(\d{1,3})\s*[-–.:_])\s`)
	orderNumRe  = regexp.MustCompile(`^(-?\d*(?:\.\d+)?)(½?)(.*)$`)
	// A year with the number after it: "Batman (2011) 001.cbz".
	orderYearRe = regexp.MustCompile(`\(((?:19|20)\d{2})[^)]*\)(.*)$`)
)

// SortIssues puts a series' issues in the order they are read: by number, and
// by file name where numbers don't say. The numbers are the ones shown, so one
// typed in by hand counts.
//
// Comics of another title in the folder ("Batman Eternal" in "Batman") stay
// together, unless their numbers only fill gaps in the main run: then they are
// oddly named issues of it.
//
// A series with folders inside its own ("Naruto/Volume 1") keeps the order of
// those folders, as numbers can start again in each. Folders of one issue each
// ("Saga/Saga 001") are no such folders.
func SortIssues(seriesFolder string, issues []Issue) {
	if !slices.ContainsFunc(issues, func(i Issue) bool { return inOwnSubfolder(seriesFolder, i) }) {
		slices.SortStableFunc(issues, func(a, b Issue) int { return naturalCompare(a.Filename, b.Filename) })
		sortRun(issues)
		return
	}
	for from := 0; from < len(issues); {
		to := from + 1
		for to < len(issues) && orderDir(seriesFolder, issues[to]) == orderDir(seriesFolder, issues[from]) {
			to++
		}
		sortRun(issues[from:to])
		from = to
	}
}

// issueRelDir is the folder part of the path in an issue's id, "" for none.
func issueRelDir(iss Issue) string {
	b, err := base64.RawURLEncoding.DecodeString(iss.ID)
	if err != nil || filepath.Base(string(b)) != iss.Filename {
		return ""
	}
	if dir := filepath.ToSlash(filepath.Dir(string(b))); dir != "." {
		return dir
	}
	return ""
}

// orderDir is issueRelDir, or the folder above for a folder that holds one
// issue of the series ("Saga/Saga 001 (2012)"), whose number goes on from the
// others'.
func orderDir(seriesFolder string, iss Issue) string {
	dir := issueRelDir(iss)
	if dir == "" || !IssueFolderOf(filepath.Base(dir), seriesFolder) {
		return dir
	}
	if dir = filepath.ToSlash(filepath.Dir(dir)); dir == "." {
		return ""
	}
	return dir
}

// IssueFolderOf reports whether a folder is named after one issue of the series
// in seriesFolder.
func IssueFolderOf(name, seriesFolder string) bool {
	f, ok := parse.ParseIssueFolder(name)
	return ok && parse.CanonicalKey(f.Series) == parse.CanonicalKey(parse.ParseFolder(strings.ReplaceAll(filepath.Base(seriesFolder), "_", " ")).Series)
}

// inOwnSubfolder is InSubfolder from the paths alone, without the library
// folders: the series' folder ends in the first part of the issue's path.
func inOwnSubfolder(seriesFolder string, iss Issue) bool {
	parts := strings.Split(strings.ToLower(orderDir(seriesFolder, iss)), "/")
	folder := strings.ToLower(filepath.ToSlash(DiskFolder(seriesFolder)))
	for n := 1; n < len(parts); n++ {
		if strings.HasSuffix(folder, "/"+strings.Join(parts[:n], "/")) {
			return true
		}
	}
	return false
}

// issueNum is a number to sort by: "-1", "½", "12.1", "18.HU".
type issueNum struct {
	n    float64
	rest string
}

func parseIssueNum(s string) (issueNum, bool) {
	s = strings.TrimSpace(s)
	if s == "1/2" {
		s = "½"
	}
	m := orderNumRe.FindStringSubmatch(s)
	if m == nil || m[1] == "" && m[2] == "" {
		return issueNum{}, false
	}
	n, err := strconv.ParseFloat(cmp.Or(m[1], "0"), 64)
	if m[2] != "" {
		n += 0.5
	}
	return issueNum{n, strings.TrimPrefix(strings.ToLower(strings.TrimSpace(m[3])), ".")}, err == nil
}

// sortRun sorts comics of one folder that are in file name order.
func sortRun(issues []Issue) {
	if NumberedToRead(issues) {
		return
	}
	type entry struct {
		Issue
		at  int
		num issueNum
	}
	type title struct {
		entries []entry
		nums    map[issueNum]bool
		first   int
	}
	byKey := map[string]*title{}
	var titles, whole []*title // whole: comics without a number, each where its name puts it
	for i, iss := range issues {
		num, ok := parseIssueNum(iss.Number)
		e := entry{iss, i, num}
		if !ok {
			whole = append(whole, &title{entries: []entry{e}, first: i})
			continue
		}
		key := orderKey(iss.Filename)
		t := byKey[key]
		if t == nil {
			t = &title{nums: map[issueNum]bool{}, first: i}
			byKey[key] = t
			titles = append(titles, t)
		}
		t.entries = append(t.entries, e)
		t.nums[num] = true
	}
	slices.SortStableFunc(titles, func(a, b *title) int { return len(b.entries) - len(a.entries) })
	runs := whole
	mains := map[string]*title{} // kind of book -> its main run
next:
	for _, t := range titles {
		kind := parse.ParseFile(t.entries[0].Filename).Format
		main := mains[kind]
		if main == nil {
			mains[kind] = t
			runs = append(runs, t)
			continue
		}
		for n := range t.nums {
			if main.nums[n] {
				runs = append(runs, t)
				continue next
			}
		}
		main.entries = append(main.entries, t.entries...)
		main.first = min(main.first, t.first)
		for n := range t.nums {
			main.nums[n] = true
		}
	}
	slices.SortFunc(runs, func(a, b *title) int { return a.first - b.first })
	at := 0
	for _, r := range runs {
		slices.SortFunc(r.entries, func(a, b entry) int {
			switch {
			case a.num.n < b.num.n:
				return -1
			case a.num.n > b.num.n:
				return 1
			}
			if c := naturalCompare(a.num.rest, b.num.rest); c != 0 {
				return c
			}
			return a.at - b.at
		})
		for _, e := range r.entries {
			issues[at] = e.Issue
			at++
		}
	}
}

// orderKey tells the titles in a folder apart.
func orderKey(filename string) string {
	key := parse.CanonicalKey(LooseSeriesName(filename, "")) + "|" + parse.ParseFile(filename).Format
	if m := orderYearRe.FindStringSubmatch(strings.TrimSuffix(filename, filepath.Ext(filename))); m != nil &&
		strings.ContainsAny(looseTagRe.ReplaceAllString(m[2], ""), "0123456789") {
		key += "|" + m[1]
	}
	return key
}

// NumberedToRead reports whether most file names start with a number of their
// own, before the comic's name: a list to read in that order.
func NumberedToRead(issues []Issue) bool {
	leads := map[string]bool{}
	for _, iss := range issues {
		if m := orderLeadRe.FindStringSubmatch(iss.Filename); m != nil {
			leads[parse.TrimNumber(m[1]+m[2])] = true
		}
	}
	return len(leads)*2 > len(issues)
}

func naturalCompare(a, b string) int {
	switch {
	case archive.NaturalLess(a, b):
		return -1
	case archive.NaturalLess(b, a):
		return 1
	}
	return 0
}

// reorderTx gives a series' issues their positions, and reports whether any
// changed.
func reorderTx(tx *sql.Tx, seriesID string) (bool, error) {
	var folder string
	if err := tx.QueryRow(`SELECT folder_path FROM series WHERE id = ?`, seriesID).Scan(&folder); err != nil {
		return false, err
	}
	rows, err := tx.Query(`SELECT id, filename, number, position FROM issues WHERE series_id = ? ORDER BY position, id`, seriesID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var issues []Issue
	for rows.Next() {
		var i Issue
		if err := rows.Scan(&i.ID, &i.Filename, &i.Number, &i.Position); err != nil {
			return false, err
		}
		issues = append(issues, i)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	SortIssues(folder, issues)
	changed := false
	for at, i := range issues {
		if i.Position != at {
			changed = true
			if _, err := tx.Exec(`UPDATE issues SET position = ? WHERE id = ?`, at, i.ID); err != nil {
				return false, err
			}
		}
	}
	return changed, nil
}

// reorderOf is reorderTx for the series a comic is in, telling devices.
func reorderOf(tx *sql.Tx, comicID string) error {
	var seriesID string
	err := tx.QueryRow(`SELECT series_id FROM issues WHERE id = ?`, comicID).Scan(&seriesID)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	changed, err := reorderTx(tx, seriesID)
	if err == nil && changed {
		err = touchTx(tx, seriesID)
	}
	return err
}

var noNumberFolderRe = regexp.MustCompile(`(?i)\b(?:specials?|extras?|omakes?|artbooks?)\b`)

// renumberLibrary brings a library from before issues were put in order by
// number up to date, once. Comics whose name was too much for the scan then
// ("100 Bullets 001") get their number; one that has a number keeps it.
func renumberLibrary(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT i.id, i.filename, i.number, i.series_id, s.folder_path FROM issues i JOIN series s ON s.id = i.series_id`)
	if err != nil {
		return err
	}
	bare := map[string]int{}
	blank := map[string][]Issue{}
	folders := map[string]string{}
	for rows.Next() {
		var i Issue
		var folder string
		if err := rows.Scan(&i.ID, &i.Filename, &i.Number, &i.SeriesID, &folder); err != nil {
			rows.Close()
			return err
		}
		folders[i.SeriesID] = folder
		if parse.BareNumber(i.Filename) {
			bare[i.SeriesID]++
		}
		if i.Number == "" {
			blank[i.SeriesID] = append(blank[i.SeriesID], i)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for id, folder := range folders {
		changed := false
		for _, i := range blank[id] {
			if noNumberFolderRe.MatchString(issueRelDir(i)) {
				continue
			}
			title := filepath.Base(folder)
			if bare[id] > 1 {
				title = ""
			}
			if n, _ := parse.IssueNumber(i.Filename, title); n != "" {
				if _, err := tx.Exec(`UPDATE issues SET number = ? WHERE id = ?`, n, i.ID); err != nil {
					return err
				}
				changed = true
			}
		}
		moved, err := reorderTx(tx, id)
		if err != nil {
			return err
		}
		if changed || moved {
			if err := touchTx(tx, id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// NumberToSortBy is an issue's number as SortIssues goes by it, false without one.
func NumberToSortBy(number string) (float64, bool) {
	n, ok := parseIssueNum(number)
	return n.n, ok
}
