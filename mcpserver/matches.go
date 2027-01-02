package mcpserver

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

const (
	maxFiles   = 20 // file names shown per series
	maxChoices = 5  // the server's choices shown per series
	maxHits    = 25 // search results shown
)

// matchInfo is one series in a comic database. The databases number their
// series separately, so an id is only right together with its source.
type matchInfo struct {
	ID         string `json:"id"`
	Match      string `json:"match" jsonschema:"what to give save_match as match"`
	Name       string `json:"name"`
	Year       string `json:"year,omitempty" jsonschema:"the year it started"`
	Publisher  string `json:"publisher,omitempty"`
	IssueCount int    `json:"issue_count,omitempty" jsonschema:"issues in the whole series"`
	Source     string `json:"source" jsonschema:"the database: comicvine or gcd"`
	AlsoNamed  string `json:"also_named,omitempty" jsonschema:"another name of it, the one it was found by"`
	Likely     bool   `json:"likely,omitempty" jsonschema:"the server finds this one clearly likelier than the others"`
	Fits       string `json:"fits,omitempty" jsonschema:"how many of the person's comics it has an issue for"`
}

type waitingSeries struct {
	ID          string     `json:"id"`
	Name        string     `json:"name" jsonschema:"with the year in brackets when there is one"`
	Files       []string   `json:"files,omitempty" jsonschema:"the comic files' names, 20 at most"`
	FileWarning string     `json:"file_warning" jsonschema:"tell the person this before saving a match"`
	State       string     `json:"state" jsonschema:"likely: the server is fairly sure of its guess. unsure: it isn't. no_match: no guess, so search for one. collection: a folder of separate books, which can't be matched here"`
	Guess       *matchInfo `json:"guess,omitempty"`
	// Choices leaves the guess out.
	Choices []matchInfo `json:"choices,omitempty" jsonschema:"other matches the server finds possible, the likeliest first, 5 at most. search_matches shows more"`
}

type waitingOut struct {
	Series     []waitingSeries `json:"series,omitempty" jsonschema:"50 at most"`
	Count      int             `json:"count" jsonschema:"how many wait in all"`
	NextOffset int             `json:"next_offset,omitempty" jsonschema:"offset of the next page; left out on the last"`
}

type waitingIn struct {
	Offset int `json:"offset,omitempty" jsonschema:"next_offset from the page before. Saving a match takes that series off the list, so after saving start again without an offset"`
}

func (t *tools) toMatch(ctx context.Context, _ *mcp.CallToolRequest, in waitingIn) (*mcp.CallToolResult, waitingOut, error) {
	var out waitingOut
	snap, err := t.snapshot(ctx)
	if err != nil {
		return nil, out, err
	}
	items, err := t.lib.c.Review(ctx)
	if err != nil {
		return nil, out, err
	}
	if in.Offset < 0 {
		return nil, out, UserError("offset can't be below 0.")
	}
	size := newRoom()
	for _, it := range items {
		i := snap.index(it.SeriesID)
		if i < 0 {
			continue
		}
		if out.Count++; out.Count <= in.Offset || out.NextOffset > 0 {
			continue
		}
		s := &snap.Series[i]
		w := waitingSeries{ID: s.ID, Name: seriesLabel(s), FileWarning: fileWarning(s), State: it.State, Guess: guessOf(it)}
		switch it.State {
		case store.MatchStateHighConfidence:
			w.State = "likely"
		case store.MatchStateAmbiguous:
			w.State = "unsure"
		}
		for _, iss := range s.Issues[:min(len(s.Issues), maxFiles)] {
			w.Files = append(w.Files, path.Base(iss.Name))
		}
		for _, h := range it.Candidates {
			if m := hitInfo(h); (w.Guess == nil || m.ID != w.Guess.ID) && len(w.Choices) < maxChoices {
				w.Choices = append(w.Choices, m)
			}
		}
		if len(out.Series) == pageSize || !size.fits(w) {
			out.NextOffset = out.Count - 1
			continue
		}
		out.Series = append(out.Series, w)
	}
	return nil, out, nil
}

type searchIn struct {
	SeriesID string `json:"series_id" jsonschema:"the series it's for"`
	Words    string `json:"words" jsonschema:"the series' name, or another name for it; a year or a publisher can stand beside it"`
}

type searchOut struct {
	Matches []matchInfo `json:"matches,omitempty"`
	More    bool        `json:"more,omitempty" jsonschema:"true when some may be left out: add the year or the publisher"`
}

func (t *tools) searchMatches(ctx context.Context, _ *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, searchOut, error) {
	var out searchOut
	if err := t.begin(ctx); err != nil {
		return nil, out, err
	}
	hits, err := t.lib.c.SearchMatches(ctx, in.SeriesID, strings.TrimSpace(in.Words))
	if err != nil {
		return nil, out, err
	}
	for _, h := range hits[:min(len(hits), maxHits)] {
		out.Matches = append(out.Matches, hitInfo(h))
	}
	out.More = len(hits) >= maxHits // also the server's own limit per database
	return nil, out, nil
}

// Everything in saveIn is there for the person: Claude's prompt shows it.
type saveIn struct {
	SeriesID    string `json:"series_id" jsonschema:"a series id from series_to_match or series_match"`
	SeriesName  string `json:"series_name" jsonschema:"the series' name from series_to_match or series_match, with its year"`
	MatchID     string `json:"match_id" jsonschema:"the match's id, such as comicvine:123"`
	Match       string `json:"match" jsonschema:"the match's text, such as Batman (2016), DC Comics, 85 issues"`
	FoundWith   string `json:"found_with" jsonschema:"server's guess for the guess, server's choices for one of the choices, else the words given to search_matches"`
	FileWarning string `json:"file_warning" jsonschema:"the series' file_warning, word for word"`
	Replaces    string `json:"replaces,omitempty" jsonschema:"only for a series that has a match already: that match's text from series_match, word for word"`
}

type saveOut struct {
	Series string `json:"series"`
	Match  string `json:"match"`
}

func (t *tools) saveMatch(ctx context.Context, _ *mcp.CallToolRequest, in saveIn) (*mcp.CallToolResult, saveOut, error) {
	fail := func(err error) (*mcp.CallToolResult, saveOut, error) { return nil, saveOut{}, err }
	if err := t.mayMatch(); err != nil {
		return fail(err)
	}
	snap, err := t.snapshot(ctx)
	if err != nil {
		return fail(err)
	}
	i := snap.index(in.SeriesID)
	if i < 0 {
		return fail(UserError(msgNoSeries))
	}
	s := &snap.Series[i]
	label := seriesLabel(s)
	if !sameName(label, in.SeriesName) {
		return fail(UserError("That id is " + label + ". Nothing was saved."))
	}
	if w := fileWarning(s); !sameName(w, in.FileWarning) {
		return fail(UserError("The file warning should be: " + w + " Nothing was saved."))
	}
	it, err := t.waitingItem(ctx, in.SeriesID)
	if err != nil {
		return fail(err)
	}
	if err := t.mayReplace(ctx, it, in); err != nil {
		return fail(err)
	}
	m, err := t.pickMatch(ctx, it, in)
	if err != nil {
		return fail(err)
	}
	if !sameName(m.Match, in.Match) {
		return fail(UserError("That match is " + m.Match + ". Nothing was saved."))
	}
	// Again: the switch or the server may have changed while this waited.
	if err := t.mayMatch(); err != nil {
		return fail(err)
	}
	if err := t.lib.c.SaveMatch(ctx, in.SeriesID, m.Source, strings.TrimPrefix(m.ID, m.Source+":"), in.Replaces != ""); err != nil {
		return fail(err)
	}
	if it, err := t.waitingItem(ctx, in.SeriesID); err != nil || it != nil {
		return fail(UserError(msgMatchUnsure))
	}
	if ok, err := t.took(ctx, in.SeriesID, m); err != nil {
		return fail(UserError(msgMatchUnsure))
	} else if !ok {
		return fail(UserError(msgNoDetails))
	}
	return nil, saveOut{Series: label, Match: m.Match}, nil
}

// mayReplace returns why the series can't take another match than it has, or nil.
// Without replaces it must be waiting for one; with it, it's matched to just that.
func (t *tools) mayReplace(ctx context.Context, it *admin.ReviewItem, in saveIn) error {
	if it != nil {
		if in.Replaces != "" {
			return UserError(msgNotMatched)
		}
		return nil
	}
	if in.Replaces == "" {
		return UserError(msgNotWaiting)
	}
	now, err := t.lib.c.MatchOf(ctx, in.SeriesID)
	if err != nil {
		return err
	}
	if now == nil {
		return UserError(msgOldReview)
	}
	if now.Match == nil {
		return UserError(msgNotMatched)
	}
	if was := hitInfo(*now.Match); !sameName(was.Match, in.Replaces) {
		return UserError("It is matched to " + was.Match + ", so replaces should be that. Nothing was saved.")
	}
	return nil
}

// took says whether the series is now matched to m. Two matches can share a name and
// a year, so only its id tells.
func (t *tools) took(ctx context.Context, seriesID string, m matchInfo) (bool, error) {
	now, err := t.lib.c.MatchOf(ctx, seriesID)
	if err != nil {
		return false, err
	}
	if now == nil {
		return t.hasDetails(ctx, seriesID, m)
	}
	return now.Match != nil && hitInfo(*now.Match).ID == m.ID, nil
}

// hasDetails is took for an older server, which can't say what a series is matched
// to. It also confirms a match that has none of the issues, or another match; only
// the year tells two apart in /sync.
func (t *tools) hasDetails(ctx context.Context, seriesID string, m matchInfo) (bool, error) {
	all, err := t.lib.c.Sync(ctx, 0) // the whole library: a delta can miss a change made this second
	if err != nil {
		return false, err
	}
	for _, s := range all.Series {
		if s.ID == seriesID {
			year, err := strconv.Atoi(m.Year)
			return s.EnrichmentStatus == "confirmed" && (err != nil || s.StartYear == year), nil
		}
	}
	return false, nil
}

// waitingItem is the series' place on the waiting list, or nil.
func (t *tools) waitingItem(ctx context.Context, seriesID string) (*admin.ReviewItem, error) {
	items, err := t.lib.c.Review(ctx)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].SeriesID == seriesID {
			return &items[i], nil
		}
	}
	return nil, nil
}

const (
	serversGuess   = "server's guess"
	serversChoices = "server's choices"
)

// pickMatch gives the match the server knows by in.MatchID: its guess, one of its
// other choices, or one that a search finds. it is nil for a series that has a match.
func (t *tools) pickMatch(ctx context.Context, it *admin.ReviewItem, in saveIn) (matchInfo, error) {
	var g *matchInfo
	var choices []admin.VolumeHit
	if it != nil {
		if it.State == store.MatchStateCollection {
			return matchInfo{}, UserError(msgNoPick)
		}
		g, choices = guessOf(*it), it.Candidates
	}
	if g != nil && g.ID == in.MatchID {
		if !sameName(in.FoundWith, serversGuess) {
			return matchInfo{}, UserError("This match is the server's guess, so found_with should be: server's guess. Nothing was saved.")
		}
		return *g, nil
	}
	if g != nil || it != nil && it.State != store.MatchStateNoMatch { // an older server would keep the issues it tied to its guess
		now, err := t.lib.c.MatchOf(ctx, in.SeriesID)
		if err != nil {
			return matchInfo{}, err
		}
		if now == nil {
			return matchInfo{}, UserError(msgOldReview)
		}
	}
	if !sameName(in.FoundWith, serversChoices) {
		if sameName(in.FoundWith, serversGuess) {
			return matchInfo{}, UserError("That match isn't the server's guess. Look at series_to_match again. Nothing was saved.")
		}
		var err error
		if choices, err = t.lib.c.SearchMatches(ctx, in.SeriesID, strings.TrimSpace(in.FoundWith)); err != nil {
			return matchInfo{}, err
		}
	}
	for _, h := range choices {
		if m := hitInfo(h); m.ID == in.MatchID {
			return m, nil
		}
	}
	return matchInfo{}, UserError(msgNotFound)
}

type matchOut struct {
	ID          string     `json:"id"`
	Name        string     `json:"name" jsonschema:"with the year in brackets when there is one"`
	State       string     `json:"state" jsonschema:"matched, unsure, no_match, skipped (the person said it has none), waiting (not looked up yet) or collection (separate books)"`
	ByItself    bool       `json:"by_itself,omitempty" jsonschema:"true when the server made the match and nobody confirmed it"`
	Match       *matchInfo `json:"match,omitempty"`
	FileWarning string     `json:"file_warning" jsonschema:"tell the person this before saving another match"`
}

func (t *tools) matchOf(ctx context.Context, _ *mcp.CallToolRequest, in detailsIn) (*mcp.CallToolResult, matchOut, error) {
	fail := func(err error) (*mcp.CallToolResult, matchOut, error) { return nil, matchOut{}, err }
	snap, err := t.snapshot(ctx)
	if err != nil {
		return fail(err)
	}
	i := snap.index(in.ID)
	if i < 0 {
		return fail(UserError(msgNoSeries))
	}
	now, err := t.lib.c.MatchOf(ctx, in.ID)
	if err != nil {
		return fail(err)
	}
	if now == nil {
		return fail(UserError("This comic server is too old to say what a series is matched to. Update LCS on it first."))
	}
	s := &snap.Series[i]
	out := matchOut{ID: s.ID, Name: seriesLabel(s), State: now.State, ByItself: now.Auto, FileWarning: fileWarning(s)}
	if now.Match != nil {
		m := hitInfo(*now.Match)
		out.Match = &m
	}
	return nil, out, nil
}

func (t *tools) mayMatch() error { return t.allowed("allow-matches", msgMatchesOff) }

// allowed returns why Claude can't make this kind of change now, or nil. LCS
// makes and removes the file, so its switch works on a helper that is already
// running.
func (t *tools) allowed(file, off string) error {
	if err := t.cfg.check(); err != nil {
		return err
	}
	if t.cfg.Dir != "" {
		if _, err := os.Stat(filepath.Join(t.cfg.Dir, file)); err == nil {
			return nil
		}
	}
	return UserError(off)
}

// guessOf is the server's guess, or nil when it has none.
func guessOf(it admin.ReviewItem) *matchInfo {
	if it.GuessVolumeID == "" {
		return nil
	}
	m := hitInfo(admin.VolumeHit{Source: it.GuessSource, VolumeID: it.GuessVolumeID, Name: it.GuessName,
		Year: it.GuessYear, Publisher: it.GuessPublisher, IssueCount: it.GuessIssueCount, AlsoNamed: it.GuessAlsoNamed})
	return &m
}

func hitInfo(h admin.VolumeHit) matchInfo {
	m := matchInfo{ID: h.Source + ":" + h.VolumeID, Name: h.Name, Year: h.Year,
		Publisher: h.Publisher, IssueCount: h.IssueCount, Source: h.Source, AlsoNamed: h.AlsoNamed, Likely: h.Likely}
	if h.Of > 0 {
		m.Fits = fmt.Sprintf("%d of %d", h.Fits, h.Of)
	}
	m.Match = matchLabel(m)
	return m
}

// matchLabel is a match in words: "Batman (2016), DC Comics, 85 issues".
func matchLabel(m matchInfo) string {
	l := m.Name
	if m.Year != "" {
		l += " (" + m.Year + ")"
	}
	if m.Publisher != "" {
		l += ", " + m.Publisher
	}
	switch {
	case m.IssueCount == 1:
		l += ", 1 issue"
	case m.IssueCount > 1:
		l += fmt.Sprintf(", %d issues", m.IssueCount)
	}
	return l
}

// fileWarning says "may": an older server doesn't tell whether it writes files.
func fileWarning(s *server.SyncSeriesResponse) string {
	if len(s.Issues) == 1 {
		return "May rewrite 1 comic file. Undo won't restore it."
	}
	return fmt.Sprintf("May rewrite %d comic files. Undo won't restore them.", len(s.Issues))
}
