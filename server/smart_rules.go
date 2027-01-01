package server

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// The rules of a smart list: which there are, which can't ever fit anything, and
// whether one fits a series. docs/CONFIG.md, "Smart lists", has them for people.

// anyOfSeparator stands between the names of an "any_of" rule: a publisher can
// have a comma in its name.
const anyOfSeparator = "|"

var (
	textOps   = []string{"eq", "neq", "contains", "any_of"}
	numberOps = []string{"eq", "neq", "gt", "gte", "lt", "lte", "any_of"}
	dayOps    = []string{"within_days", "not_within_days"}
)

// ruleFields is what a rule can be about, and how it can be compared.
var ruleFields = map[string][]string{
	"name":        textOps,
	"folder":      textOps,
	"publisher":   textOps,
	"genre":       textOps,
	"writer":      textOps,
	"penciller":   textOps,
	"status":      {"eq", "neq", "any_of"},
	"file_type":   {"eq", "neq", "any_of"},
	"issue_count": numberOps,
	"year":        numberOps,
	"date_added":  dayOps,
	"last_read":   dayOps,
}

// ruleProblem says why a rule can never fit a series, or "".
func ruleProblem(c smartFilterCondition) string {
	ops, ok := ruleFields[c.Field]
	if !ok {
		return fmt.Sprintf("LCS has no rule about %q.", c.Field)
	}
	if !slices.Contains(ops, c.Op) {
		return fmt.Sprintf("A rule about %s can't be %q.", ruleSubject(c.Field), c.Op)
	}
	value := strings.TrimSpace(c.Value)
	if c.Op == "any_of" {
		some := false
		for _, v := range strings.Split(value, anyOfSeparator) {
			if strings.TrimSpace(v) == "" {
				continue
			}
			some = true
			if why := ruleProblem(smartFilterCondition{c.Field, "eq", v}); why != "" {
				return why
			}
		}
		if some {
			return ""
		}
		value = ""
	}
	if value == "" {
		return fmt.Sprintf("The rule about %s is empty.", ruleSubject(c.Field))
	}
	switch c.Field {
	case "status":
		if !slices.Contains([]string{"unread", "in_progress", "completed"}, statusValue(value)) {
			return fmt.Sprintf("%q isn't a status. It is Unread, In Progress or Read.", value)
		}
	case "file_type":
		if _, ok := store.FileKinds[fileKind(value)]; !ok {
			return fmt.Sprintf("%q isn't a type of comic file. It is CBZ, CBR, CB7, CBT, PDF or EPUB.", value)
		}
	case "year":
		n, err := strconv.Atoi(value)
		if err != nil || !numberFits(c.Op, n, 1000, 2999) {
			return fmt.Sprintf("%q isn't a year. Type all four digits, such as 1986.", value)
		}
	case "issue_count":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Sprintf("%q isn't a number of issues. Type a number, such as 12.", value)
		}
		if !numberFits(c.Op, n, 0, 1_000_000) {
			return fmt.Sprintf("No series has %d issues. Type another number, such as 12.", n)
		}
	case "date_added", "last_read":
		if n, err := strconv.Atoi(value); err != nil || n < 1 {
			return fmt.Sprintf("%q isn't a number of days. Type a number, such as 30.", value)
		}
	}
	return ""
}

func ruleSubject(field string) string {
	switch field {
	case "name":
		return "the series name"
	case "penciller":
		return "the artist"
	case "issue_count":
		return "the number of issues"
	case "date_added":
		return "when it was added"
	case "last_read":
		return "when it was last read"
	case "file_type":
		return "the file type"
	}
	return "the " + field
}

// numberFits reports whether a number from lowest to highest can be op n.
func numberFits(op string, n, lowest, highest int) bool {
	switch op {
	case "eq":
		return lowest <= n && n <= highest
	case "gt":
		return n < highest
	case "gte":
		return n <= highest
	case "lt":
		return n > lowest
	case "lte":
		return n >= lowest
	}
	return true
}

// ruledSeries is a series as rules see it.
type ruledSeries struct {
	libraryRow
	state string   // its status
	kinds []string // of its files, only with a rule about them
}

// ruledLibrary is every series as rules see it. kinds says that one of the rules is
// about file types: that takes a look at every comic.
func (s *Server) ruledLibrary(kinds bool) ([]ruledSeries, error) {
	rows, err := s.libraryRows()
	if err != nil {
		return nil, err
	}
	var files map[string][]string
	if kinds {
		if files, err = s.Store.SeriesFileKinds(); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(rows, func(a, b libraryRow) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	out := make([]ruledSeries, len(rows))
	for i, r := range rows {
		out[i] = ruledSeries{r, r.status(), files[r.ID]}
	}
	return out, nil
}

func aboutFileTypes(rules []smartFilterCondition) bool {
	return slices.ContainsFunc(rules, func(c smartFilterCondition) bool { return c.Field == "file_type" })
}

// matchesConditions tests the rules of a list: all of them, or with
// store.MatchAny one is enough. A list without rules has every series.
func matchesConditions(series ruledSeries, conditions []smartFilterCondition, match string) bool {
	fits := func(c smartFilterCondition) bool { return matchCondition(series, c) }
	if match == store.MatchAny && len(conditions) > 0 {
		return slices.ContainsFunc(conditions, fits)
	}
	return !slices.ContainsFunc(conditions, func(c smartFilterCondition) bool { return !fits(c) })
}

func matchCondition(series ruledSeries, c smartFilterCondition) bool {
	if c.Op == "any_of" {
		for _, v := range strings.Split(c.Value, anyOfSeparator) {
			if v = strings.TrimSpace(v); v != "" && matchCondition(series, smartFilterCondition{c.Field, "eq", v}) {
				return true
			}
		}
		return false
	}
	switch c.Field {
	case "name":
		return matchString(parse.Fold(series.Name), c.Op, parse.Fold(strings.TrimSpace(c.Value)))
	case "folder":
		return matchFolder(store.DiskFolder(series.FolderPath), c.Op, c.Value)
	case "file_type":
		has := slices.Contains(series.kinds, fileKind(c.Value))
		return c.Op == "eq" && has || c.Op == "neq" && !has
	case "status":
		return matchString(series.state, c.Op, statusValue(c.Value))
	case "issue_count":
		return matchInt(series.IssueCount, c.Op, c.Value)
	case "publisher":
		// A saved rule can have a spelling that LCS writes another way now.
		return matchPublisher(series.Publisher, c.Op, c.Value)
	case "genre":
		return matchGenre(series.genres, c.Op, c.Value)
	case "writer":
		return matchPeople(c.Op, c.Value, series.Writer)
	case "penciller":
		return matchPeople(c.Op, c.Value, series.Penciller)
	case "year":
		// 0 is a year nobody knows, not one long ago.
		if series.Year == 0 {
			return false
		}
		return matchInt(series.Year, c.Op, c.Value)
	case "date_added":
		// Not UpdatedAt: a scan or a new cover changes that.
		return matchDays(series.CreatedAt, c.Op, c.Value)
	case "last_read":
		return matchDays(time.UnixMilli(series.reading.LastAt), c.Op, c.Value)
	default:
		return false
	}
}

// computeStatus says what the app's sidebar says: a series with only a half
// read comic is in progress.
func computeStatus(issueCount, readCount int, started bool) string {
	if readCount == 0 && !started {
		return "unread"
	}
	if readCount >= issueCount && issueCount > 0 {
		return "completed"
	}
	return "in_progress"
}

func matchString(actual, op, expected string) bool {
	switch op {
	case "eq":
		return strings.EqualFold(actual, expected)
	case "neq":
		return !strings.EqualFold(actual, expected)
	case "contains":
		return strings.Contains(strings.ToLower(actual), strings.ToLower(expected))
	default:
		return false
	}
}

func matchPublisher(actual, op, value string) bool {
	one, canon := metadata.OnePublisher(actual), metadata.OnePublisher(value)
	if op == "neq" {
		return matchString(one, op, canon)
	}
	return matchString(actual, op, value) || matchString(one, op, value) || matchString(one, op, canon)
}

func matchInt(actual int, op, valueStr string) bool {
	expected, err := strconv.Atoi(strings.TrimSpace(valueStr))
	if err != nil {
		return false
	}
	switch op {
	case "eq":
		return actual == expected
	case "neq":
		return actual != expected
	case "gt":
		return actual > expected
	case "gte":
		return actual >= expected
	case "lt":
		return actual < expected
	case "lte":
		return actual <= expected
	default:
		return false
	}
}

// statusValue is the status a rule names. The Mac app let people type it, so
// a saved rule can say "In Progress" or "Read".
func statusValue(typed string) string {
	v := strings.ToLower(strings.TrimSpace(typed))
	v = strings.NewReplacer(" ", "_", "-", "_").Replace(v)
	if v == "read" {
		return "completed"
	}
	return v
}

// fileKind is the kind of file a rule names: "CBR", ".cbr" and "rar" are one.
func fileKind(typed string) string {
	v := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(typed)), ".")
	for kind, endings := range store.FileKinds {
		if slices.Contains(endings, v) {
			return kind
		}
	}
	return v
}

// matchFolder tests a rule about where a series is. "is" means in that folder or
// in one inside it. A name alone ("Marvel", "Marvel/Star Wars") is a folder of that
// name anywhere in the comics folder; one that starts with a slash is a whole path.
// What is above the comics folder doesn't count: its name is on every series.
func matchFolder(folder, op, value string) bool {
	value = parse.Fold(strings.TrimSpace(value))
	switch op {
	case "neq":
		return !matchFolder(folder, "eq", value)
	case "contains", "eq":
	default:
		return false
	}
	root, ok := store.RootOf(folder)
	folder, root = filepath.ToSlash(folder), filepath.ToSlash(root)
	below := folder
	if ok {
		if i := strings.LastIndexByte(strings.TrimSuffix(root, "/"), '/'); i >= 0 {
			below = folder[i:]
		}
	}
	if op == "contains" {
		return strings.Contains(parse.Fold(below), value)
	}
	if strings.HasPrefix(value, "/") {
		return strings.HasPrefix(strings.TrimSuffix(parse.Fold(folder), "/")+"/", strings.TrimRight(value, "/")+"/")
	}
	return strings.Contains("/"+strings.Trim(parse.Fold(below), "/")+"/", "/"+strings.Trim(value, "/")+"/")
}

// matchPeople tests a rule about writers or artists: line names some, separated
// by commas. A rule is about each person on it. It can also hold a whole line,
// because that was once the only way to find a series by several.
func matchPeople(op, value, line string) bool {
	value = strings.TrimSpace(store.PlainNames(value))
	if op == "neq" {
		return !matchPeople("eq", value, line)
	}
	if matchString(line, op, value) {
		return true
	}
	for _, name := range splitCreators(line) {
		if matchString(name, op, value) {
			return true
		}
	}
	return false
}

func matchGenre(genres []string, op, value string) bool {
	if op == "neq" {
		return !matchGenre(genres, "eq", value)
	}
	for _, g := range genres {
		if matchString(g, op, value) {
			return true
		}
	}
	return false
}

// matchDays tests how long ago something was. What never was, or nobody knows,
// fits neither rule.
func matchDays(at time.Time, op, valueStr string) bool {
	days, err := strconv.Atoi(strings.TrimSpace(valueStr))
	if err != nil || at.Unix() <= 0 {
		return false
	}
	// In days and not as a Duration, which has no room for 300 years of them.
	within := time.Since(at).Hours()/24 <= float64(days)
	return op == "within_days" && within || op == "not_within_days" && !within
}
