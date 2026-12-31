package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// Annuals in their series. "Batman Annual (2016)" beside "Batman (2016)" is a
// folder, a Comic Vine volume and a series row of its own, and stays one;
// LinkAnnuals works out which series it belongs to and the reader's lists
// show it there (store/annuals.go), after the regular issues.

var annualsRe = regexp.MustCompile(`(?i)\bannuals?\b`)

// annualFolder reports whether a series folder holds annuals, and the names
// the series they belong to can have, likeliest first. A bare "Annuals" is
// named by the folder above it.
func annualFolder(dir string) (keys []string, year int, ok bool) {
	name := filepath.Base(dir)
	f := parse.ParseFolder(name)
	if !annualsRe.MatchString(f.Series) || parse.ParseFile(name+".cbz").IsCollection {
		return nil, 0, false
	}
	year = f.Year
	add := func(title string) {
		if k := parse.CanonicalKey(title); k != "" && (len(keys) == 0 || keys[len(keys)-1] != k) {
			keys = append(keys, k)
		}
	}
	title := annualsRe.ReplaceAllString(f.Series, " ")
	// "Absolute Batman 2025 Annual": the year is the annual's, unless the
	// series is really called that ("Spider-Man 2099"), so both are tried.
	noYear := bareYearRe.ReplaceAllString(title, " ")
	if m := bareYearRe.FindString(title); m != "" && year == 0 {
		year, _ = strconv.Atoi(m)
	}
	if parse.CanonicalKey(noYear) == "" { // "Annuals", "2016 Annual"
		add(parse.ParseFolder(filepath.Base(filepath.Dir(dir))).Series)
		return keys, year, true
	}
	add(title)
	add(noYear)
	return keys, year, true
}

// run is a series an annual may belong to. Dates are YYYY-MM or YYYY, "" when
// not known.
type run struct {
	id          string
	start       string // when it began: its #1, else the year in its name
	first, last string // its earliest and latest issue
	holds       bool   // the annual's folder is inside this one's
}

// notAfter compares two dates as far as both are known.
func notAfter(a, b string) bool {
	n := min(len(a), len(b))
	return a[:n] <= b[:n]
}

// monthsLater moves a YYYY-MM date on; a year alone stays as it is.
func monthsLater(date string, n int) string {
	t, err := time.Parse("2006-01", date)
	if err != nil {
		return date
	}
	return t.AddDate(0, n, 0).Format("2006-01")
}

// annualSlack is how long after a run's latest issue an annual may still be
// part of it: the annual of a run that is still going can be the newest file.
const annualSlack = 3

// pickRun decides which run annuals that came out from date on belong to;
// year is the one in their folder's name, 0 when it has none. It answers only
// when exactly one fits; suggest is the likeliest otherwise.
func pickRun(date string, year int, runs []run) (id, suggest string) {
	for _, r := range runs {
		if r.holds {
			return r.id, ""
		}
	}
	if date == "" {
		if len(runs) == 1 {
			return runs[0].id, ""
		}
		return "", ""
	}
	var began, fits []run
	for _, r := range runs {
		// "Batman Annual (1961)" began before "Batman (2011)", whichever of
		// its issues are here.
		if r.start != "" && (!notAfter(r.start, date) || (year > 0 && !notAfter(r.start, strconv.Itoa(year)))) {
			continue
		}
		began = append(began, r)
		switch {
		case r.last != "":
			if notAfter(date, r.last) || (len(r.last) > 4 && len(date) > 4 && notAfter(date, monthsLater(r.last, annualSlack))) {
				fits = append(fits, r)
			}
		case r.start == "":
			if len(runs) == 1 {
				fits = append(fits, r)
			}
		case r.start[:4] == date[:4]: // no dates to go by, but the same year
			fits = append(fits, r)
		}
	}
	if len(fits) > 1 { // two runs in one year: the one that had begun by then
		var begun []run
		for _, r := range fits {
			if len(r.first) > 4 && len(date) > 4 && r.first <= date && date <= r.last {
				begun = append(begun, r)
			}
		}
		if len(begun) == 1 {
			fits = begun
		}
	}
	if len(fits) == 1 {
		return fits[0].id, ""
	}
	if len(fits) == 0 {
		fits = began
	}
	best := run{}
	for _, r := range fits {
		if best.id == "" || r.start > best.start {
			best = r
		}
	}
	return "", best.id
}

// issueDates gives when each issue of a series came out: what matching says,
// else what its file says if that was read before.
func issueDates(st *store.Store, seriesID string) (map[string]string, map[string]bool) {
	dates := map[string]string{}
	asked := map[string]bool{}
	if files, err := st.ListFileDates(seriesID); err == nil {
		for id, d := range files {
			asked[id] = true
			if d != "" {
				dates[id] = d
			}
		}
	}
	if extras, err := st.ListIssueEnrichmentForSeries(seriesID); err == nil {
		for id, e := range extras {
			if d := yearMonth(e.CoverDate); d != "" {
				dates[id] = d
			}
		}
	}
	return dates, asked
}

// yearMonth is the YYYY-MM or YYYY of a date, "" when it isn't one.
func yearMonth(date string) string {
	parts := strings.Split(date, "-")
	if len(parts[0]) != 4 || parts[0] < "1000" {
		return ""
	}
	if len(parts) > 1 && len(parts[1]) == 2 && parts[1] >= "01" && parts[1] <= "12" {
		return parts[0] + "-" + parts[1]
	}
	return parts[0]
}

// readFileDate reads when an issue came out from its ComicInfo.xml. ok is
// false when the file couldn't be read, so it is asked again another time.
var readFileDate = func(path string) (date string, ok bool) {
	if archive.IsPDF(path) {
		return "", true
	}
	type result struct {
		date string
		ok   bool
	}
	ch := make(chan result, 1)
	go func() {
		ar, err := archive.Open(path)
		if err != nil {
			ch <- result{}
			return
		}
		defer ar.Close()
		info, err := metadata.ParseComicInfo(ar.ComicInfoXML())
		if err != nil || info.Year < 1800 || info.Year > 2200 {
			ch <- result{ok: true}
			return
		}
		d := strconv.Itoa(info.Year)
		if info.Month >= 1 && info.Month <= 12 {
			d = fmt.Sprintf("%s-%02d", d, info.Month)
		}
		ch <- result{d, true}
	}()
	select {
	case r := <-ch:
		return r.date, r.ok
	case <-time.After(scanFileTimeout):
		log.Printf("annuals: timeout reading %s (>%s), skipping", path, scanFileTimeout)
		return "", false
	}
}

// askFile fills dates for one issue from its file, once.
func askFile(st *store.Store, sr store.Series, iss store.Issue, dates map[string]string, asked map[string]bool) bool {
	if dates[iss.ID] != "" || asked[iss.ID] || store.FolderOffline(sr.FolderPath) {
		return false
	}
	d, ok := readFileDate(filepath.Join(store.IssueDir(sr.FolderPath, iss.ID, iss.Filename), iss.Filename))
	if !ok {
		return false
	}
	if scanFileDelay > 0 {
		time.Sleep(scanFileDelay)
	}
	if err := st.SetFileDate(iss.ID, d); err != nil {
		log.Printf("annuals: %s: %v", iss.Filename, err)
		return false
	}
	asked[iss.ID] = true
	if d != "" {
		dates[iss.ID] = d
	}
	return d != ""
}

func isAnnualIssue(iss store.Issue) bool {
	if iss.Format != "" {
		return iss.Format == "annual"
	}
	return parse.ParseFile(iss.Filename).Format == "annual"
}

// LinkAnnuals decides for every annual series which series it is shown in,
// and reads from their files the dates that put annuals in reading order. A
// choice the user made is never changed. It changes nothing on disk.
func LinkAnnuals(st *store.Store) error {
	all, err := st.ListSeries()
	if err != nil {
		return err
	}
	old, err := st.ListAnnualLinks()
	if err != nil {
		return err
	}
	was := map[string]store.AnnualLink{}
	for _, l := range old {
		was[l.AnnualID] = l
	}
	type annual struct {
		store.Series
		keys []string
		year int
	}
	var annuals []annual
	var others []store.Series
	for _, sr := range all {
		if keys, year, ok := annualFolder(sr.FolderPath); ok {
			annuals = append(annuals, annual{sr, keys, year})
		} else {
			others = append(others, sr)
		}
	}

	var links []store.AnnualLink
	for _, a := range annuals {
		if was[a.ID].ByUser {
			continue
		}
		link := store.AnnualLink{AnnualID: a.ID}
		var runs []run
		for _, key := range a.keys {
			for _, o := range others {
				above := filepath.Dir(a.FolderPath)
				holds := strings.EqualFold(above, o.FolderPath)
				if !holds && !strings.EqualFold(above, filepath.Dir(o.FolderPath)) {
					continue
				}
				if parse.CanonicalKey(parse.ParseFolder(filepath.Base(o.FolderPath)).Series) != key {
					continue
				}
				runs = append(runs, runOf(st, o, holds))
			}
			if len(runs) > 0 {
				break
			}
		}
		if len(runs) > 0 {
			link.ParentID, link.SuggestID = pickRun(annualDate(st, a.Series, a.year), a.year, runs)
			// A drive that is away or an issue that left can make a sure
			// answer unsure; that is no reason to pull the series apart.
			if before := was[a.ID].ParentID; link.ParentID == "" && before != "" {
				for _, r := range runs {
					if r.id == before {
						link = store.AnnualLink{AnnualID: a.ID, ParentID: before}
					}
				}
			}
		}
		links = append(links, link)
	}
	if _, err := st.SetAutoAnnualLinks(links); err != nil {
		return err
	}
	parents, err := st.AnnualParents()
	if err != nil {
		return err
	}
	inside := map[string]bool{}
	for _, p := range parents {
		inside[p] = true
	}
	for _, sr := range all {
		if err := dateIssues(st, sr, inside[sr.ID] || parents[sr.ID] != ""); err != nil {
			return err
		}
	}
	return nil
}

// dateIssues reads the dates missing from a series that has annuals in it.
// Other series don't need them, and opening every file of a library is slow.
func dateIssues(st *store.Store, sr store.Series, needed bool) error {
	issues, err := st.ListIssues(sr.ID)
	if err != nil {
		return err
	}
	if !needed {
		n := 0
		for _, iss := range issues {
			if isAnnualIssue(iss) {
				n++
			}
		}
		if n == 0 || n == len(issues) {
			return nil
		}
	}
	dates, asked := issueDates(st, sr.ID)
	found := false
	for _, iss := range issues {
		found = askFile(st, sr, iss, dates, asked) || found
	}
	if found {
		return st.TouchSeries(sr.ID)
	}
	return nil
}

func runOf(st *store.Store, sr store.Series, holds bool) run {
	r := run{id: sr.ID, holds: holds}
	if y := parse.ParseFolder(filepath.Base(sr.FolderPath)).Year; y > 0 {
		r.start = strconv.Itoa(y)
	} else if sr.Year > 0 {
		r.start = strconv.Itoa(sr.Year)
	}
	if holds {
		return r
	}
	issues, err := st.ListIssues(sr.ID)
	if err != nil {
		return r
	}
	dates, asked := issueDates(st, sr.ID)
	var regular []store.Issue
	for _, iss := range issues {
		if !isAnnualIssue(iss) {
			regular = append(regular, iss)
		}
	}
	if n := len(regular); n > 0 { // the ends are enough here
		askFile(st, sr, regular[0], dates, asked)
		askFile(st, sr, regular[n-1], dates, asked)
	}
	for _, iss := range regular {
		d := dates[iss.ID]
		if d == "" {
			continue
		}
		if r.first == "" || d < r.first {
			r.first = d
		}
		if d > r.last {
			r.last = d
		}
	}
	if len(regular) > 0 && regular[0].Number == "1" && dates[regular[0].ID] != "" && dates[regular[0].ID] == r.first {
		r.start = r.first
	}
	if r.last == "" && len(regular) > 0 {
		// "Batman 050 (2018).cbz" in "Batman (2016)" says when; a year that
		// only repeats the folder's says nothing.
		if y := parse.ParseFile(regular[len(regular)-1].Filename).Year; y > 0 && strconv.Itoa(y) > r.start {
			r.last = strconv.Itoa(y)
		}
	}
	return r
}

// annualDate is when a series of annuals began.
func annualDate(st *store.Store, sr store.Series, year int) string {
	issues, err := st.ListIssues(sr.ID)
	if err != nil {
		issues = nil
	}
	dates, asked := issueDates(st, sr.ID)
	first, name := "", 0
	for _, iss := range issues {
		askFile(st, sr, iss, dates, asked)
		if d := dates[iss.ID]; d != "" && (first == "" || d < first) {
			first = d
		}
		if y := parse.ParseFile(iss.Filename).Year; y > 0 && (name == 0 || y < name) {
			name = y
		}
	}
	switch {
	case first != "":
		return first
	case year > 0:
		return strconv.Itoa(year)
	case name > 0:
		return strconv.Itoa(name)
	}
	return ""
}

// AnnualSeries is one annual series shown inside another.
type AnnualSeries struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// annualFields is what a series says about annuals. All of it is left out for
// a series that has none and isn't one.
type annualFields struct {
	// The annual series shown in this one, each of which can be taken out.
	AnnualSeries []AnnualSeries `json:"annual_series,omitempty"`
	// This series is annuals, and can be put in another.
	IsAnnual bool `json:"is_annual,omitempty"`
	// The series it likely belongs to, when LinkAnnuals wasn't sure.
	AnnualSuggestion *AnnualSeries `json:"annual_suggestion,omitempty"`
}

func (s *Server) annualFieldsFor(sr *store.Series, links []store.AnnualLink) annualFields {
	var f annualFields
	_, _, f.IsAnnual = annualFolder(sr.FolderPath)
	for _, l := range links {
		if l.AnnualID == sr.ID && l.ParentID == "" && l.SuggestID != "" {
			if p, err := s.Store.GetSeries(l.SuggestID); err == nil {
				f.AnnualSuggestion = &AnnualSeries{p.ID, p.Name}
			}
		}
		if l.ParentID == sr.ID {
			if a, err := s.Store.GetSeries(l.AnnualID); err == nil {
				f.AnnualSeries = append(f.AnnualSeries, AnnualSeries{a.ID, a.Name})
			}
		}
	}
	return f
}

// issueGroup is the issues of one series row.
type issueGroup struct {
	series store.Series
	issues []IssueResponse
	annual bool // shown as annuals
	own    bool // annuals in the series' own folder
}

// issueGroups lists what a series shows: its regular issues, then its
// annuals by when they came out. Annuals of one folder stay together, in
// their own order.
func (s *Server) issueGroups(series *store.Series) []issueGroup {
	rows := s.issueRows(series)
	var regular, own []IssueResponse
	for _, r := range rows {
		if r.isAnnual {
			own = append(own, r)
		} else {
			regular = append(regular, r)
		}
	}
	children, err := s.Store.AnnualsOf(series.ID)
	if err != nil {
		children = nil
	}
	if len(regular) == 0 && len(children) == 0 { // a series of annuals, shown by itself
		return []issueGroup{{series: *series, issues: rows}}
	}
	if len(regular) == 0 {
		regular, own = rows, nil
	}
	var groups []issueGroup
	if len(own) > 0 {
		groups = append(groups, issueGroup{series: *series, issues: own, annual: true, own: true})
	}
	for _, c := range children {
		groups = append(groups, issueGroup{series: c, issues: s.issueRows(&c), annual: true})
	}
	began := func(g issueGroup) string {
		first := ""
		for _, i := range g.issues {
			d := yearMonth(i.CoverDate)
			if d == "" {
				if y := parse.ParseFile(i.Name).Year; y > 0 {
					d = strconv.Itoa(y)
				}
			}
			if d != "" && (first == "" || d < first) {
				first = d
			}
		}
		if first == "" {
			if _, y, _ := annualFolder(g.series.FolderPath); y > 0 {
				first = strconv.Itoa(y)
			}
		}
		return first
	}
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := began(groups[i]), began(groups[j])
		if (a == "") != (b == "") {
			return b == ""
		}
		return a < b
	})
	return append([]issueGroup{{series: *series, issues: regular}}, groups...)
}

// buildIssueList is a series' issues as readers get them.
func (s *Server) buildIssueList(series *store.Series) []IssueResponse {
	groups := s.issueGroups(series)
	if len(groups) == 1 {
		return groups[0].issues
	}
	after, err := s.Store.ListReadAfter()
	if err != nil {
		after = map[string]string{}
	}
	regular := map[string]bool{}
	for _, i := range groups[0].issues {
		regular[i.ID] = true
	}
	out := groups[0].issues
	for _, g := range groups[1:] {
		for _, i := range g.issues {
			i.Annual = true
			i.AnnualNumber, i.Number = i.Number, ""
			if !g.own {
				i.AnnualSeriesID = g.series.ID
			}
			if a := after[i.ID]; a == store.ReadAtEnd || regular[a] {
				i.ReadAfter = a
			}
			out = append(out, i)
		}
	}
	return out
}

// shownIn rewrites series ids to the series they are shown in, each once.
func (s *Server) shownIn(ids []string) []string {
	parents, err := s.Store.AnnualParents()
	if err != nil || len(parents) == 0 {
		return ids
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if p := parents[id]; p != "" {
			id = p
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// withAnnuals adds after each series id those shown in it, for changes to a
// list that may hold either.
func (s *Server) withAnnuals(ids []string) []string {
	var out []string
	for _, id := range ids {
		out = append(out, id)
		annuals, err := s.Store.AnnualsOf(id)
		if err != nil {
			continue
		}
		for _, a := range annuals {
			out = append(out, a.ID)
		}
	}
	return out
}

// HandlePutAnnualOf handles PUT /library/{id}/annual-of: {"series_id": "x"}
// shows an annual series inside x, {"series_id": null} keeps it separate.
func (s *Server) HandlePutAnnualOf(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		SeriesID *string `json:"series_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	parent := ""
	if req.SeriesID != nil {
		parent = *req.SeriesID
	}
	for _, sid := range []string{id, parent} {
		if sid == "" {
			continue
		}
		if ok, err := s.Store.SeriesExists(sid); err != nil {
			writeInternalError(w, err)
			return
		} else if !ok {
			writeJSONError(w, http.StatusNotFound, "series not found")
			return
		}
	}
	if err := s.Store.SetAnnualParent(id, parent); errors.Is(err, store.ErrBadAnnualParent) {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	} else if err != nil {
		writeInternalError(w, err)
		return
	}
	s.afterAnnualChange(parent, id)
	w.WriteHeader(http.StatusNoContent)
}

// HandleDeleteAnnualOf handles DELETE /library/{id}/annual-of: forget the
// user's choice and let LCS decide.
func (s *Server) HandleDeleteAnnualOf(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.ClearAnnualParent(r.PathValue("id")); err != nil {
		writeInternalError(w, err)
		return
	}
	if err := LinkAnnuals(s.Store); err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// afterAnnualChange reads the dates a new pair needs, without making the
// request wait for a slow drive.
func (s *Server) afterAnnualChange(ids ...string) {
	go func() {
		for _, id := range ids {
			if id == "" {
				continue
			}
			if sr, err := s.Store.GetSeries(id); err == nil {
				if err := dateIssues(s.Store, *sr, true); err != nil {
					log.Printf("annuals: dates of %s: %v", id, err)
				}
			}
		}
	}()
}

// HandlePutReadAfter handles PUT /comics/{id}/read-after: {"after": "<comic
// id>"} reads an annual after that issue, "end" after the last regular
// issue, "" when it came out.
func (s *Server) HandlePutReadAfter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		After string `json:"after"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Store.SetReadAfter(r.PathValue("id"), req.After); errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "comic not found")
		return
	} else if err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ReadingOrder puts a series' annuals where they are read: after the issue
// the user picked, else after the last regular issue of the month they came
// out, else after the last regular issue. SpinRack has the same rule
// (lib/services/reading_order.dart); change both together.
func ReadingOrder(issues []IssueResponse) []IssueResponse {
	var regular, annuals []IssueResponse
	at := map[string]int{}
	lastDated := -1
	for _, i := range issues {
		if i.Annual {
			annuals = append(annuals, i)
			continue
		}
		at[i.ID] = len(regular)
		if len(yearMonth(i.CoverDate)) > 4 {
			lastDated = len(regular)
		}
		regular = append(regular, i)
	}
	if len(annuals) == 0 {
		return issues
	}
	end := len(regular) - 1
	slots := map[int][]IssueResponse{} // index of the regular issue they follow; -1 = before all
	for _, a := range annuals {
		slot := end
		m := yearMonth(a.CoverDate)
		if i, ok := at[a.ReadAfter]; ok {
			slot = i
		} else if a.ReadAfter == "" && len(m) > 4 && lastDated >= 0 {
			slot = -1
			for i, r := range regular {
				if d := yearMonth(r.CoverDate); len(d) > 4 && d <= m {
					slot = i
				}
			}
			if slot == lastDated {
				slot = end // newer issues may not have their date yet
			}
		}
		slots[slot] = append(slots[slot], a)
	}
	out := make([]IssueResponse, 0, len(issues))
	put := func(slot int) {
		group := slots[slot]
		sort.SliceStable(group, func(i, j int) bool {
			a, b := yearMonth(group[i].CoverDate), yearMonth(group[j].CoverDate)
			return a != "" && b != "" && a < b
		})
		out = append(out, group...)
	}
	put(-1)
	for i, r := range regular {
		out = append(out, r)
		put(i)
	}
	return out
}
