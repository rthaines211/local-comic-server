// Package comicvine is a minimal ComicVine API client: volume search,
// volume detail (with creators), and paginated issue lists. Responses are
// rate-limited (180 an hour for each kind of question) and cached on disk keyed
// by URL-without-api-key, so re-runs and re-matching don't re-spend API budget.
package comicvine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrKey means ComicVine didn't accept the API key; ErrLimit that it turned a
// request away because the hour's requests are used up; ErrDown that it couldn't
// be reached or had trouble of its own. None of them is about what was asked
// for, so asking again later can work: see Outage.
var (
	ErrKey   = errors.New("comicvine: the API key wasn't accepted")
	ErrLimit = errors.New("comicvine: too many requests this hour")
	ErrDown  = errors.New("comicvine isn't answering")
	// ErrNotFound is ComicVine's answer about a number that nothing has.
	ErrNotFound = errors.New("comicvine: nothing has that number")
)

// ErrSpent is ErrLimit by our own count, without asking ComicVine. Other kinds of
// questions may still go.
var ErrSpent = fmt.Errorf("%w, by our own count", ErrLimit)

// Outage is whether err says ComicVine can't be asked anything just now.
func Outage(err error) bool {
	return errors.Is(err, ErrKey) || errors.Is(err, ErrLimit) || errors.Is(err, ErrDown)
}

type Volume struct {
	ID            int
	Name          string
	StartYear     int
	Publisher     string
	CountOfIssues int
	CoverURL      string
	Description   string // plain text, HTML stripped
	// Aliases are the other names it goes by. Only a search says them.
	Aliases []string
}

type Creator struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type VolumeDetail struct {
	Volume
	Creators []Creator
}

type Issue struct {
	ID        int
	Number    string
	Title     string
	Summary   string // plain text
	CoverDate string // "2012-03-14"
}

type Client struct {
	BaseURL  string
	apiKey   string
	cacheDir string
	http     *http.Client
	limits   *limits
}

func New(apiKey, cacheDir string) *Client {
	// Cache writes are best-effort; without the dir they'd all silently
	// fail and every re-run would re-spend API budget.
	os.MkdirAll(cacheDir, 0o755)
	return &Client{
		BaseURL:  "https://comicvine.gamespot.com/api",
		apiKey:   apiKey,
		cacheDir: cacheDir,
		http:     &http.Client{Timeout: 30 * time.Second},
		limits:   newLimits(filepath.Join(cacheDir, "requests.json")),
	}
}

// NoPause drops the pause between requests, for tests with a server of their own.
func (c *Client) NoPause() { c.limits.pace = 0 }

// Available is how many more questions of a kind can be asked now.
func (c *Client) Available(k Kind) int { return c.limits.left(k) }

// FreeAt is when n requests of a kind can go again.
func (c *Client) FreeAt(k Kind, n int) time.Time { return c.limits.free(k, n) }

// always is for an answer that is good for as long as it's on disk.
const always = time.Duration(math.MaxInt64)

type envelope struct {
	StatusCode           int             `json:"status_code"`
	Error                string          `json:"error"`
	NumberOfTotalResults int             `json:"number_of_total_results"`
	Results              json.RawMessage `json:"results"`
}

// get fetches path?params, honoring the disk cache and rate limit. The
// api_key is appended after the cache key is computed so cache files are
// key-independent. Only status_code==1 envelopes are cached.
func (c *Client) get(k Kind, path string, params url.Values) (*envelope, error) {
	return c.fetch(k, path, params, always)
}

func (c *Client) cachePath(path string, params url.Values) string {
	key := sha256.Sum256([]byte(path + "?" + params.Encode()))
	return filepath.Join(c.cacheDir, hex.EncodeToString(key[:])+".json")
}

// unsaved is for an answer that isn't kept on disk.
const unsaved = time.Duration(-1)

// fetch is get for an answer no older than maxAge; 0 asks ComicVine. A new
// answer takes the old one's place on disk, but for unsaved.
func (c *Client) fetch(k Kind, path string, params url.Values, maxAge time.Duration) (*envelope, error) {
	cachePath := c.cachePath(path, params)
	var body []byte
	cached := false
	if at, ok := savedAt(cachePath); ok && maxAge > 0 && c.limits.now().Sub(at) <= maxAge {
		var err error
		body, err = os.ReadFile(cachePath)
		cached = err == nil && usable(body) // else ask again
	}
	if !cached {
		if !c.limits.take(k) {
			return nil, ErrSpent
		}
		params.Set("api_key", c.apiKey)
		req, err := http.NewRequest("GET", c.BaseURL+path+"?"+params.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "gutter-enrichment/1.0 (self-hosted)")
		resp, err := c.http.Do(req)
		if err != nil {
			// *url.Error text embeds the full URL, api_key included.
			if uerr, ok := err.(*url.Error); ok {
				err = uerr.Err
			}
			return nil, fmt.Errorf("%w: GET %s: %w", ErrDown, path, err)
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			return nil, ErrKey
		case 420, http.StatusTooManyRequests:
			return nil, ErrLimit
		}
		switch resp.StatusCode {
		case http.StatusOK:
		case http.StatusNotFound:
			return nil, fmt.Errorf("%w: HTTP 404 for %s", ErrNotFound, path)
		case http.StatusBadRequest: // about this request
			return nil, fmt.Errorf("comicvine: HTTP %d for %s", resp.StatusCode, path)
		default:
			return nil, fmt.Errorf("%w: HTTP %d for %s", ErrDown, resp.StatusCode, path)
		}
		body, err = io.ReadAll(resp.Body)
		if err != nil {
			return nil, fmt.Errorf("%w: reading %s: %w", ErrDown, path, err)
		}
	}
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		// A page saying it's down, or a hotel's sign-in page.
		return nil, fmt.Errorf("%w: bad JSON for %s: %w", ErrDown, path, err)
	}
	switch env.StatusCode {
	case 1:
	case 100:
		return nil, ErrKey
	case 107:
		return nil, ErrLimit
	case 101:
		return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
	default:
		return nil, fmt.Errorf("comicvine: API error %d: %s", env.StatusCode, env.Error)
	}
	if !cached && maxAge >= 0 {
		save(cachePath, body)
	}
	return &env, nil
}

// usable is whether a saved answer can be read. One that was cut short, by a full
// disk or a power cut, can't.
func usable(body []byte) bool {
	var env envelope
	return json.Unmarshal(body, &env) == nil && env.StatusCode == 1 && len(env.Results) > 0
}

// save puts an answer on disk, in one step so that it's never there by half. Best
// effort: without it ComicVine is asked again.
func save(path string, body []byte) {
	f, err := os.CreateTemp(filepath.Dir(path), "saving-*")
	if err != nil {
		return
	}
	_, err = f.Write(body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
}

func savedAt(file string) (time.Time, bool) {
	fi, err := os.Stat(file)
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

type rawVolume struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	StartYear     string `json:"start_year"`
	CountOfIssues int    `json:"count_of_issues"`
	Description   string `json:"description"`
	Publisher     *struct {
		Name string `json:"name"`
	} `json:"publisher"`
	Image *struct {
		MediumURL string `json:"medium_url"`
	} `json:"image"`
	PersonCredits []Creator `json:"person_credits"`
	Aliases       string    `json:"aliases"` // one a line
}

func (r rawVolume) toVolume() Volume {
	year, _ := strconv.Atoi(strings.TrimSpace(r.StartYear))
	v := Volume{
		ID:            r.ID,
		Name:          r.Name,
		StartYear:     year,
		CountOfIssues: r.CountOfIssues,
		Description:   StripHTML(r.Description),
		Aliases:       SplitAliases(r.Aliases),
	}
	if r.Publisher != nil {
		v.Publisher = r.Publisher.Name
	}
	if r.Image != nil {
		v.CoverURL = r.Image.MediumURL
	}
	return v
}

// SplitAliases is ComicVine's list of other names, which has one a line.
func SplitAliases(s string) []string {
	var out []string
	for _, a := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if a = strings.TrimSpace(html.UnescapeString(a)); a != "" {
			out = append(out, a)
		}
	}
	return out
}

const (
	// searchPage is the most volumes ComicVine puts in one answer. All of them
	// cost the same one request, and a common name needs them: 72 volumes are
	// named just Batman, and with 30 the one of 2016 wasn't among them.
	searchPage  = 100
	searchPages = 3
	// searchAge is how long the answer to a search is good for. New series come
	// out every week, and one ComicVine lacked is searched for again.
	searchAge = 7 * 24 * time.Hour
)

// SearchVolumes returns the volumes ComicVine finds for a name, in its order:
// ones named just that come first. One request, or more when those alone fill
// a page.
func (c *Client) SearchVolumes(name string) ([]Volume, error) {
	var vols []Volume
	seen := map[int]bool{}
	for page := 1; page <= searchPages; page++ {
		params := url.Values{
			"format":     {"json"},
			"resources":  {"volume"},
			"query":      {name},
			"limit":      {strconv.Itoa(searchPage)},
			"field_list": {"id,name,start_year,publisher,count_of_issues,image,description,aliases"},
		}
		if page > 1 {
			// Not offset, which this one resource ignores.
			params.Set("page", strconv.Itoa(page))
		}
		env, err := c.fetch(Searches, "/search/", params, searchAge)
		if err != nil {
			return nil, err
		}
		var raws []rawVolume
		if err := json.Unmarshal(env.Results, &raws); err != nil {
			return nil, err
		}
		for _, r := range raws {
			if !seen[r.ID] {
				seen[r.ID] = true
				vols = append(vols, r.toVolume())
			}
		}
		if len(raws) < searchPage || !strings.EqualFold(strings.TrimSpace(raws[len(raws)-1].Name), strings.TrimSpace(name)) {
			break
		}
	}
	return vols, nil
}

// volumeParams stay as they are: another field_list is another question, and all
// that is on disk would be asked for again.
func volumeParams() url.Values {
	return url.Values{
		"format":     {"json"},
		"field_list": {"id,name,start_year,publisher,count_of_issues,image,description,person_credits"},
	}
}

func volumePath(id int) string { return fmt.Sprintf("/volume/4050-%d/", id) }

// SavedVolume is a volume that GetVolume was asked for before, nil for any other.
// It never asks ComicVine, so a list of many series can use it.
func (c *Client) SavedVolume(id int) *Volume {
	body, err := os.ReadFile(c.cachePath(volumePath(id), volumeParams()))
	if err != nil || !usable(body) {
		return nil
	}
	var env envelope
	var raw rawVolume
	if json.Unmarshal(body, &env) != nil || json.Unmarshal(env.Results, &raw) != nil {
		return nil
	}
	v := raw.toVolume()
	return &v
}

// SavedIssues is a volume's list of issues as it was last asked for, nil when it
// never was, or not to the end. It never asks ComicVine.
func (c *Client) SavedIssues(volumeID int) []Issue {
	var all []Issue
	for offset := 0; ; offset += 100 {
		body, err := os.ReadFile(c.cachePath("/issues/", listParams(volumeID, offset)))
		if err != nil || !usable(body) {
			return nil
		}
		var env envelope
		var raws []rawIssue
		if json.Unmarshal(body, &env) != nil || json.Unmarshal(env.Results, &raws) != nil {
			return nil
		}
		for _, r := range raws {
			all = append(all, r.toIssue())
		}
		if len(raws) == 0 || offset+100 >= env.NumberOfTotalResults {
			return all
		}
	}
}

func (c *Client) GetVolume(id int) (*VolumeDetail, error) {
	env, err := c.get(Volumes, volumePath(id), volumeParams())
	if err != nil {
		return nil, err
	}
	var raw rawVolume
	if err := json.Unmarshal(env.Results, &raw); err != nil {
		return nil, err
	}
	return &VolumeDetail{Volume: raw.toVolume(), Creators: raw.PersonCredits}, nil
}

type rawIssue struct {
	ID          int    `json:"id"`
	IssueNumber string `json:"issue_number"`
	Name        string `json:"name"`
	Description string `json:"description"`
	CoverDate   string `json:"cover_date"`
}

func (r rawIssue) toIssue() Issue {
	return Issue{ID: r.ID, Number: r.IssueNumber, Title: r.Name, Summary: StripHTML(r.Description), CoverDate: r.CoverDate}
}

// listAge is how long the list of a series that still comes out is good for:
// titles, dates and new issues are added to it.
const listAge = 30 * 24 * time.Hour

// Running is whether a series with these issues still came out at a time: its
// newest one was less than half a year old then, or to come.
func Running(issues []Issue, at time.Time) bool {
	since, until := at.AddDate(0, -6, 0).Format(time.DateOnly), at.AddDate(1, 0, 0).Format(time.DateOnly)
	for _, i := range issues {
		if i.CoverDate > since && i.CoverDate < until { // 2099 is a typing error
			return true
		}
	}
	return false
}

// ListVolumeIssues returns a volume's issues, from disk when they're there. A
// series that was still running when they were saved is asked about again after
// listAge; if ComicVine can't be asked, the old list will do.
func (c *Client) ListVolumeIssues(volumeID int) ([]Issue, error) {
	issues, err := c.listVolumeIssues(volumeID, always)
	if err != nil {
		return nil, err
	}
	at, ok := savedAt(c.cachePath("/issues/", listParams(volumeID, 0)))
	if !ok || c.limits.now().Sub(at) <= listAge || !Running(issues, at) {
		return issues, nil
	}
	fresh, err := c.listVolumeIssues(volumeID, 0)
	if Outage(err) {
		return issues, nil
	}
	return fresh, err
}

// RefreshVolumeIssues is ListVolumeIssues as ComicVine has it now.
func (c *Client) RefreshVolumeIssues(volumeID int) ([]Issue, error) {
	return c.listVolumeIssues(volumeID, 0)
}

func listParams(volumeID, offset int) url.Values {
	return url.Values{
		"format":     {"json"},
		"filter":     {fmt.Sprintf("volume:%d", volumeID)},
		"field_list": {"id,issue_number,name,description,cover_date"},
		"limit":      {"100"},
		"offset":     {strconv.Itoa(offset)},
	}
}

func (c *Client) listVolumeIssues(volumeID int, maxAge time.Duration) ([]Issue, error) {
	var all []Issue
	for offset := 0; ; offset += 100 {
		env, err := c.fetch(Lists, "/issues/", listParams(volumeID, offset), maxAge)
		if err != nil {
			return nil, err
		}
		var raws []rawIssue
		if err := json.Unmarshal(env.Results, &raws); err != nil {
			return nil, err
		}
		for _, r := range raws {
			all = append(all, r.toIssue())
		}
		if len(raws) == 0 || offset+100 >= env.NumberOfTotalResults {
			break
		}
	}
	return all, nil
}

// IssueVolume is the volume an issue is in, by ComicVine's number of the issue.
func (c *Client) IssueVolume(issueID int) (int, error) {
	params := url.Values{"format": {"json"}, "field_list": {"id,volume"}}
	env, err := c.get(Lookups, fmt.Sprintf("/issue/4000-%d/", issueID), params)
	if err != nil {
		return 0, err
	}
	var raw struct {
		Volume struct {
			ID int `json:"id"`
		} `json:"volume"`
	}
	if err := json.Unmarshal(env.Results, &raw); err != nil {
		return 0, err
	}
	return raw.Volume.ID, nil
}

// IssueDetail is what ComicVine says about one issue and not in a volume's list.
type IssueDetail struct {
	ID       int
	VolumeID int
	Creators []Creator
	Arcs     []Named // the stories it is part of
}

type Named struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// GetIssue asks for one issue by its number. The answer isn't kept on disk: who asks
// keeps it.
func (c *Client) GetIssue(id int) (*IssueDetail, error) {
	params := url.Values{"format": {"json"}, "field_list": {"id,volume,person_credits,story_arc_credits"}}
	env, err := c.fetch(Lookups, fmt.Sprintf("/issue/4000-%d/", id), params, unsaved)
	if err != nil {
		return nil, err
	}
	var raw struct {
		ID      int       `json:"id"`
		Volume  Named     `json:"volume"`
		Persons []Creator `json:"person_credits"`
		Arcs    []Named   `json:"story_arc_credits"`
	}
	if err := json.Unmarshal(env.Results, &raw); err != nil {
		return nil, err
	}
	d := &IssueDetail{ID: id, VolumeID: int(raw.Volume.ID), Arcs: raw.Arcs}
	for _, p := range raw.Persons {
		if p.Name = strings.TrimSpace(html.UnescapeString(p.Name)); p.Name != "" {
			d.Creators = append(d.Creators, p)
		}
	}
	return d, nil
}

var (
	tagRe   = regexp.MustCompile(`<[^>]*>`)
	spaceRe = regexp.MustCompile(`\s+`)
)

var (
	tableRe  = regexp.MustCompile(`(?is)<table\b.*?(?:</table>|$)`)
	coversRe = regexp.MustCompile(`(?i)\blist of covers and their creators\s*:?`)
)

var (
	paragraphRe = regexp.MustCompile(`(?i)</?(?:p|div|h[1-6]|ul|ol|blockquote|hr|table|figure|section)\b[^>]*>`)
	lineRe      = regexp.MustCompile(`(?i)<(?:br|li|tr)\b[^>]*>`)
	besideRe    = regexp.MustCompile(`[^\S\n]*\n[^\S\n]*`)
	inLineRe    = regexp.MustCompile(`[^\S\n]+`)
	emptyRe     = regexp.MustCompile(`\n{3,}`)
)

// StripHTML turns ComicVine HTML descriptions into trimmed plain text, with an empty
// line between paragraphs. Text that is plain keeps its lines.
func StripHTML(s string) string {
	if s == "" {
		return ""
	}
	s = withoutCovers(s)
	if tagRe.MatchString(s) {
		s = spaceRe.ReplaceAllString(s, " ") // where HTML's own lines end means nothing
		s = paragraphRe.ReplaceAllString(s, "\n\n")
		s = lineRe.ReplaceAllString(s, "\n")
		s = tagRe.ReplaceAllString(s, " ")
	}
	s = strings.ReplaceAll(html.UnescapeString(s), "\u00a0", " ")
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	s = inLineRe.ReplaceAllString(besideRe.ReplaceAllString(s, "\n"), " ")
	return strings.TrimSpace(emptyRe.ReplaceAllString(s, "\n\n"))
}

// StripToLine is StripHTML with all of it on one line.
func StripToLine(s string) string {
	s = tagRe.ReplaceAllString(withoutCovers(s), " ")
	return strings.TrimSpace(spaceRe.ReplaceAllString(html.UnescapeString(s), " "))
}

// withoutCovers leaves out the table of covers and who drew them that many issues
// have under the story, which isn't part of it.
func withoutCovers(s string) string {
	if tableRe.MatchString(s) {
		s = coversRe.ReplaceAllString(tableRe.ReplaceAllString(s, " "), " ")
	} else if at := coversRe.FindStringIndex(s); at != nil {
		s = s[:at[0]] // saved by an older version, with the table's words after it
	}
	return s
}
