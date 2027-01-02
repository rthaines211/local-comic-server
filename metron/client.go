// Package metron is a minimal Metron (metron.cloud) API client used as a
// fallback where ComicVine can't match: series lookup (by name or ComicVine
// cross-reference id), paginated issue lists, and issue detail with typed
// credits. Requests keep to Metron's limits (pace.go), and answers are cached on
// disk by URL, so that nothing is asked twice in a short time.
//
// Metron's data is under CC BY-SA 4.0. Its covers aren't, so they are never used.
package metron

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var ErrNotFound = errors.New("metron: not found")

// ErrKey means Metron didn't accept the account; ErrLimit that its requests are used
// up for now; ErrDown that it couldn't be reached or had trouble of its own. None of
// them is about what was asked for: see Outage.
var (
	ErrKey   = errors.New("metron: the account wasn't accepted")
	ErrLimit = errors.New("metron: no more requests")
	ErrDown  = errors.New("metron isn't answering")
)

// Outage is whether err says Metron can't be asked anything just now.
func Outage(err error) bool {
	return errors.Is(err, ErrKey) || errors.Is(err, ErrLimit) || errors.Is(err, ErrDown)
}

// How old a saved answer may be. Lists grow each month; what is said about one issue
// seldom changes.
const (
	listAge   = 7 * 24 * time.Hour
	detailAge = 30 * 24 * time.Hour
)

type Series struct {
	ID         int
	Name       string
	YearBegan  int
	Publisher  string
	Desc       string
	IssueCount int
	CVID       int // ComicVine volume id; 0 = no cross-reference
}

type SeriesResult struct {
	ID         int
	Display    string
	YearBegan  int
	IssueCount int
}

type Credit struct {
	Creator string
	Roles   []string // lowercased
}

type IssueResult struct {
	ID        int
	Number    string
	CoverDate string
}

type Issue struct {
	ID        int
	Number    string
	Title     string
	Desc      string
	CoverDate string
	CVID      int
	Credits   []Credit
	SeriesID  int
}

type Client struct {
	BaseURL  string
	login    Login
	cacheDir string
	http     *http.Client
	pace     *pace
}

// Login is someone's own Metron account: a token, or else a name and a password.
// Metron is ending the second way.
type Login struct{ Token, User, Pass string }

// Set is whether there is one.
func (l Login) Set() bool { return l.Token != "" || l.User != "" && l.Pass != "" }

func New(login Login, cacheDir string) *Client {
	os.MkdirAll(cacheDir, 0o755) // best-effort, same as comicvine.New
	return &Client{
		BaseURL:  "https://metron.cloud/api",
		login:    login,
		cacheDir: cacheDir,
		http:     &http.Client{Timeout: 30 * time.Second},
		pace:     &pace{every: every, sleep: time.Sleep, now: time.Now},
	}
}

// NoPause drops the pause between requests, for tests with a server of their own.
func (c *Client) NoPause() { c.pace.every = 0 }

// listEnvelope is Metron's DRF pagination wrapper.
type listEnvelope struct {
	Count   int             `json:"count"`
	Next    *string         `json:"next"`
	Results json.RawMessage `json:"results"`
}

// get is the answer to path?params, from disk if it's no older than maxAge. When
// Metron can't be asked, an older one is still right. The account is in the header,
// so a saved answer is anyone's.
func (c *Client) get(path string, params url.Values, maxAge time.Duration) ([]byte, error) {
	full := path
	if enc := params.Encode(); enc != "" {
		full += "?" + enc
	}
	cacheKey := sha256.Sum256([]byte(full))
	cachePath := filepath.Join(c.cacheDir, hex.EncodeToString(cacheKey[:])+".json")
	saved, err := os.ReadFile(cachePath)
	if err != nil || !json.Valid(saved) { // it was cut short: ask again
		saved = nil
	}
	if fi, err := os.Stat(cachePath); err == nil && saved != nil && c.pace.now().Sub(fi.ModTime()) <= maxAge {
		return saved, nil
	}
	body, err := c.ask(path, full)
	if Outage(err) && saved != nil {
		return saved, nil
	}
	if err != nil {
		return nil, err
	}
	save(cachePath, body)
	return body, nil
}

func (c *Client) ask(path, full string) ([]byte, error) {
	if err := c.pace.turn(); err != nil {
		return nil, err
	}
	req, err := http.NewRequest("GET", c.BaseURL+full, nil)
	if err != nil {
		return nil, err
	}
	if c.login.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.login.Token)
	} else {
		req.SetBasicAuth(c.login.User, c.login.Pass)
	}
	req.Header.Set("User-Agent", "LocalComicServer (self-hosted)")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDown, err)
	}
	defer resp.Body.Close()
	c.pace.heard(resp)
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, ErrKey
	case http.StatusTooManyRequests:
		return nil, ErrLimit
	case http.StatusBadRequest: // about this request
		return nil, fmt.Errorf("metron: HTTP %d for %s", resp.StatusCode, path)
	default:
		return nil, fmt.Errorf("%w: HTTP %d for %s", ErrDown, resp.StatusCode, path)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return nil, fmt.Errorf("%w: reading %s: %w", ErrDown, path, err)
	}
	if !json.Valid(body) { // a page saying it's down, or a hotel's sign-in page
		return nil, fmt.Errorf("%w: no JSON for %s", ErrDown, path)
	}
	return body, nil
}

// maxAnswer is far more than Metron's longest answer.
const maxAnswer = 16 << 20

// save puts an answer on disk, in one step so that it's never there by half. Best
// effort: without it Metron is asked again.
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

// rawSeriesDetail mirrors GET /series/{id}/.
type rawSeriesDetail struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	YearBegan  int    `json:"year_began"`
	Desc       string `json:"desc"`
	IssueCount int    `json:"issue_count"`
	Publisher  struct {
		Name string `json:"name"`
	} `json:"publisher"`
	CVID int `json:"cv_id"`
}

func (r rawSeriesDetail) series() *Series {
	return &Series{
		ID: r.ID, Name: r.Name, YearBegan: r.YearBegan, Desc: r.Desc,
		IssueCount: r.IssueCount, Publisher: r.Publisher.Name, CVID: r.CVID,
	}
}

func (c *Client) GetSeries(id int) (*Series, error) {
	body, err := c.get("/series/"+strconv.Itoa(id)+"/", nil, detailAge)
	if err != nil {
		return nil, err
	}
	var raw rawSeriesDetail
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("metron: bad series JSON: %w", err)
	}
	return raw.series(), nil
}

// rawSeriesResult mirrors a GET /series/ list item.
type rawSeriesResult struct {
	ID         int    `json:"id"`
	Series     string `json:"series"`
	YearBegan  int    `json:"year_began"`
	IssueCount int    `json:"issue_count"`
}

func (c *Client) SearchSeries(name string) ([]SeriesResult, error) {
	body, err := c.get("/series/", url.Values{"name": {name}}, listAge)
	if err != nil {
		return nil, err
	}
	var env listEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("metron: bad series list JSON: %w", err)
	}
	var raws []rawSeriesResult
	if err := json.Unmarshal(env.Results, &raws); err != nil {
		return nil, fmt.Errorf("metron: bad series results JSON: %w", err)
	}
	out := make([]SeriesResult, 0, len(raws))
	for _, r := range raws {
		out = append(out, SeriesResult{
			ID: r.ID, Display: r.Series, YearBegan: r.YearBegan, IssueCount: r.IssueCount,
		})
	}
	return out, nil
}

// SeriesByCVID resolves a Metron series through its ComicVine volume
// cross-reference — the pivot that lets Metron data feed our CV-keyed tables.
func (c *Client) SeriesByCVID(cvID int) (*Series, error) {
	body, err := c.get("/series/", url.Values{"cv_id": {strconv.Itoa(cvID)}}, listAge)
	if err != nil {
		return nil, err
	}
	var env listEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("metron: bad series list JSON: %w", err)
	}
	var raws []rawSeriesResult
	if err := json.Unmarshal(env.Results, &raws); err != nil {
		return nil, fmt.Errorf("metron: bad series results JSON: %w", err)
	}
	if len(raws) == 0 {
		return nil, ErrNotFound
	}
	found, err := c.GetSeries(raws[0].ID)
	if err == nil && found.CVID != cvID {
		return nil, ErrNotFound // Metron answered something else
	}
	return found, err
}

// rawIssueResult mirrors a GET /issue/ list item.
type rawIssueResult struct {
	ID        int    `json:"id"`
	Number    string `json:"number"`
	CoverDate string `json:"cover_date"`
}

// ListSeriesIssues walks every page of GET /issue/?series_id=. Metron's
// "next" is a full URL; we only need its page number — request pages by
// index until next is null.
func (c *Client) ListSeriesIssues(seriesID int) ([]IssueResult, error) {
	var all []IssueResult
	for page := 1; ; page++ {
		params := url.Values{"series_id": {strconv.Itoa(seriesID)}}
		if page > 1 {
			params.Set("page", strconv.Itoa(page))
		}
		body, err := c.get("/issue/", params, listAge)
		if err != nil {
			return nil, err
		}
		var env listEnvelope
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, fmt.Errorf("metron: bad issue list JSON: %w", err)
		}
		var raws []rawIssueResult
		if err := json.Unmarshal(env.Results, &raws); err != nil {
			return nil, fmt.Errorf("metron: bad issue results JSON: %w", err)
		}
		for _, r := range raws {
			all = append(all, IssueResult{ID: r.ID, Number: r.Number, CoverDate: r.CoverDate})
		}
		if env.Next == nil || len(raws) == 0 {
			return all, nil
		}
	}
}

// rawIssueDetail mirrors GET /issue/{id}/.
type rawIssueDetail struct {
	ID     int `json:"id"`
	Series struct {
		ID int `json:"id"`
	} `json:"series"`
	Number    string   `json:"number"`
	Title     string   `json:"title"` // of a collection
	Name      []string `json:"name"`  // of its stories
	Desc      string   `json:"desc"`
	CoverDate string   `json:"cover_date"`
	CVID      int      `json:"cv_id"`
	Credits   []struct {
		Creator string `json:"creator"`
		Role    []struct {
			Name string `json:"name"`
		} `json:"role"`
	} `json:"credits"`
}

func (c *Client) GetIssue(id int) (*Issue, error) {
	body, err := c.get("/issue/"+strconv.Itoa(id)+"/", nil, detailAge)
	if err != nil {
		return nil, err
	}
	var raw rawIssueDetail
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("metron: bad issue JSON: %w", err)
	}
	iss := &Issue{
		ID: raw.ID, Number: raw.Number, Desc: raw.Desc,
		CoverDate: raw.CoverDate, CVID: raw.CVID, SeriesID: raw.Series.ID,
		Title: cmp.Or(raw.Title, strings.Join(raw.Name, "; ")),
	}
	for _, cr := range raw.Credits {
		roles := make([]string, 0, len(cr.Role))
		for _, r := range cr.Role {
			roles = append(roles, strings.ToLower(r.Name))
		}
		iss.Credits = append(iss.Credits, Credit{Creator: cr.Creator, Roles: roles})
	}
	return iss, nil
}
