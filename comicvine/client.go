// Package comicvine is a minimal ComicVine API client: volume search,
// volume detail (with creators), and paginated issue lists. Responses are
// rate-limited (180/hr) and cached on disk keyed by URL-without-api-key,
// so re-runs and re-matching never re-spend API budget.
package comicvine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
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
)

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
	limiter  *tokenBucket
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
		limiter:  newTokenBucket(180, 180.0/3600.0),
	}
}

// Available reports remaining request budget (for /enrichment/status).
func (c *Client) Available() int { return c.limiter.available() }

type envelope struct {
	StatusCode           int             `json:"status_code"`
	Error                string          `json:"error"`
	NumberOfTotalResults int             `json:"number_of_total_results"`
	Results              json.RawMessage `json:"results"`
}

// get fetches path?params, honoring the disk cache and rate limit. The
// api_key is appended after the cache key is computed so cache files are
// key-independent. Only status_code==1 envelopes are cached.
func (c *Client) get(path string, params url.Values) (*envelope, error) {
	return c.fetch(path, params, false)
}

// fetch is get; fresh skips the cached answer, and replaces it.
func (c *Client) fetch(path string, params url.Values, fresh bool) (*envelope, error) {
	cacheKey := sha256.Sum256([]byte(path + "?" + params.Encode()))
	cachePath := filepath.Join(c.cacheDir, hex.EncodeToString(cacheKey[:])+".json")
	body, err := os.ReadFile(cachePath)
	cached := err == nil && !fresh
	if !cached {
		c.limiter.wait()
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
		case http.StatusBadRequest, http.StatusNotFound: // about this request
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
	default:
		return nil, fmt.Errorf("comicvine: API error %d: %s", env.StatusCode, env.Error)
	}
	if !cached {
		os.WriteFile(cachePath, body, 0o644) // best-effort cache write
	}
	return &env, nil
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
}

func (r rawVolume) toVolume() Volume {
	year, _ := strconv.Atoi(strings.TrimSpace(r.StartYear))
	v := Volume{
		ID:            r.ID,
		Name:          r.Name,
		StartYear:     year,
		CountOfIssues: r.CountOfIssues,
		Description:   StripHTML(r.Description),
	}
	if r.Publisher != nil {
		v.Publisher = r.Publisher.Name
	}
	if r.Image != nil {
		v.CoverURL = r.Image.MediumURL
	}
	return v
}

const (
	// searchPage is the most volumes ComicVine puts in one answer. All of them
	// cost the same one request, and a common name needs them: 72 volumes are
	// named just Batman, and with 30 the one of 2016 wasn't among them.
	searchPage  = 100
	searchPages = 3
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
			"field_list": {"id,name,start_year,publisher,count_of_issues,image,description"},
		}
		if page > 1 {
			// Not offset, which this one resource ignores.
			params.Set("page", strconv.Itoa(page))
		}
		env, err := c.get("/search/", params)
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

func (c *Client) GetVolume(id int) (*VolumeDetail, error) {
	params := url.Values{
		"format":     {"json"},
		"field_list": {"id,name,start_year,publisher,count_of_issues,image,description,person_credits"},
	}
	env, err := c.get(fmt.Sprintf("/volume/4050-%d/", id), params)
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

func (c *Client) ListVolumeIssues(volumeID int) ([]Issue, error) {
	return c.listVolumeIssues(volumeID, false)
}

// RefreshVolumeIssues is ListVolumeIssues as ComicVine has it now: the cached
// answer never expires, so it lacks what came out since.
func (c *Client) RefreshVolumeIssues(volumeID int) ([]Issue, error) {
	return c.listVolumeIssues(volumeID, true)
}

func (c *Client) listVolumeIssues(volumeID int, fresh bool) ([]Issue, error) {
	var all []Issue
	for offset := 0; ; offset += 100 {
		params := url.Values{
			"format":     {"json"},
			"filter":     {fmt.Sprintf("volume:%d", volumeID)},
			"field_list": {"id,issue_number,name,description,cover_date"},
			"limit":      {"100"},
			"offset":     {strconv.Itoa(offset)},
		}
		env, err := c.fetch("/issues/", params, fresh)
		if err != nil {
			return nil, err
		}
		var raws []rawIssue
		if err := json.Unmarshal(env.Results, &raws); err != nil {
			return nil, err
		}
		for _, r := range raws {
			all = append(all, Issue{
				ID:        r.ID,
				Number:    r.IssueNumber,
				Title:     r.Name,
				Summary:   StripHTML(r.Description),
				CoverDate: r.CoverDate,
			})
		}
		if len(raws) == 0 || offset+100 >= env.NumberOfTotalResults {
			break
		}
	}
	return all, nil
}

var (
	tagRe   = regexp.MustCompile(`<[^>]*>`)
	spaceRe = regexp.MustCompile(`\s+`)
)

// StripHTML turns ComicVine HTML descriptions into trimmed plain text.
func StripHTML(s string) string {
	if s == "" {
		return ""
	}
	s = tagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}
