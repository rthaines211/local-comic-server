// Package mcpserver answers Claude's questions about the user's comic
// library by reading it from another gutter-server.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// UserError is a message meant to be shown to the user as is.
type UserError string

func (e UserError) Error() string { return string(e) }

// errNotFound is a route or a series that the server doesn't have.
var errNotFound = errors.New("not found")

const (
	msgNotSet      = "Choose your comic server in LCS first: Settings, then Claude."
	msgLoading     = "Your library is still loading. Try again in a minute."
	msgKeychain    = "LCS can't read the saved password. In LCS, open Settings, then Claude, and save the comic server again."
	msgUnreachable = "Can't reach your comic server at {url}. Check that it's on, and that this Mac is on the same network. Away from home you need a VPN, such as Tailscale."
	msgClosed      = "LCS isn't running on this Mac, or its server is stopped. Open LCS, start the server, and ask again."
	msgChanged     = "Your comic server's address or password changed in LCS. Quit Claude and open it again."
	msgBrokeOff    = "LCS stopped before it had answered. Ask again."
	msgPassword    = "The comic server refused the password. In LCS, open Settings, then Claude, and save the new one."
	msgNotComics   = "{url} answered, but it isn't a comic server."
	msgNoSeries    = "No series with that id. Use an id from find_series."
	msgQueuesOff   = `Turn on "Let Claude add to your queues" in LCS Settings, under Claude. Nothing was added.`
	msgNoQueues    = "This server is too old for queues. Nothing was added."
	msgRefused     = "The server didn't accept the change. Nothing was added."
	msgNoYear      = "This comic server is too old to sum up a year. Update LCS on it first."
	msgUnsure      = "Couldn't confirm it was added. Check your queues before trying again."

	msgMatchesOff   = `Turn on "Let Claude save matches" in LCS Settings, under Claude. Nothing was saved.`
	msgNoMatching   = "This server can't match comics. Nothing was saved."
	msgNotWaiting   = "That series isn't waiting for a match. Ask series_match what it's matched to. To change that, give it as replaces. Nothing was saved."
	msgOldReview    = "This comic server is too old to change a match from here. Update LCS on it first. Nothing was saved."
	msgNotMatched   = "That series has no match yet, so leave replaces out. Nothing was saved."
	msgOffline      = "The folder with this series is offline: connect its drive, then ask again. Nothing was saved."
	msgNoPick       = "This is a folder of separate books, so it can't be matched here. Nothing was saved."
	msgNotFound     = "That match isn't in the results for those search words. Search again. Nothing was saved."
	msgNoIssues     = "The server couldn't fit this series' issues to that match, so it wasn't confirmed. Check Review in the app."
	msgMatchRefused = "The server didn't accept the match. Nothing was saved."
	msgNoDetails    = "The server saved a match, but the series' details don't fit the one you allowed. Check the series in the app."
	msgMatchUnsure  = "Couldn't confirm it was saved. Check Review in the app before trying again."
)

const (
	msgPagesOff  = `Turn on "Let Claude see comic pages" in LCS Settings, under Claude. No page was sent.`
	msgNoneOpen  = "No comic has been read on a device that tells LCS its page. Ask which comic and page they mean. A comic read in private stays private."
	msgNoPage    = "LCS couldn't open that page. Try the comic in the app: it may be damaged, or its drive offline."
	msgPageLarge = "That page's picture is too large to look at."
)

// Client talks to the comic server the user chose for Claude. PutQueue and SaveMatch are its only calls
// that change anything; every other one is a GET.
type Client struct {
	baseURL, password string
	http              *http.Client
}

func NewClient(baseURL, password string) *Client {
	return &Client{baseURL: baseURL, password: password, http: &http.Client{
		Timeout: 4 * time.Minute,
		Transport: &http.Transport{
			DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			// A kept connection that died would use up the 4 minutes, not the 10 s.
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *Client) Sync(ctx context.Context, since int64) (*server.SyncResponse, error) {
	var out server.SyncResponse
	if err := c.get(ctx, "/sync?since="+strconv.FormatInt(since, 10), &out); err != nil {
		return nil, err
	}
	if out.ServerTime == 0 {
		return nil, c.msg(msgNotComics)
	}
	return &out, nil
}

func (c *Client) History(ctx context.Context) ([]server.SessionHistoryEntry, error) {
	var out server.StatsHistoryResponse
	if err := c.get(ctx, "/stats/history?page=1&limit=200", &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

// Year sums up one year of reading; this year for 0.
func (c *Client) Year(ctx context.Context, year int) (*store.YearSummary, error) {
	path := "/stats/year"
	if year != 0 {
		path += "?year=" + strconv.Itoa(year)
	}
	var out store.YearSummary
	if err := c.get(ctx, path, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Now says what each device reads, or errNotFound from a server too old to say.
func (c *Client) Now(ctx context.Context) (*server.NowResponse, error) {
	var out server.NowResponse
	if err := c.get(ctx, "/now", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

const maxPageFile = 64 << 20

// Page is the picture of one page, counted from 0.
func (c *Client) Page(ctx context.Context, comicID string, page int) ([]byte, error) {
	req, err := c.request(ctx, http.MethodGet, "/comics/"+url.PathEscape(comicID)+"/pages/"+strconv.Itoa(page), nil)
	if err != nil {
		return nil, c.msg(msgNotComics)
	}
	req.Header.Set("Sec-Purpose", "prefetch") // nobody opened the comic: LCS gets nothing more ready
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, c.away()
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, c.msg(msgPassword)
	case resp.StatusCode != http.StatusOK:
		return nil, UserError(msgNoPage)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPageFile+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, c.msg(msgUnreachable)
	}
	if len(data) > maxPageFile {
		return nil, UserError(msgPageLarge)
	}
	return data, nil
}

func (c *Client) Queues(ctx context.Context) ([]server.QueueResponse, error) {
	var out []server.QueueResponse
	err := c.get(ctx, "/queues", &out)
	return out, err
}

// PutQueue saves a queue that was as was, or makes it if the server has none with
// q's id. The server does only what is different to its own; one from before 1.4
// replaces the whole queue.
func (c *Client) PutQueue(ctx context.Context, was, q server.QueueResponse) error {
	body, err := json.Marshal(struct { // the server ignores the fields it doesn't take
		server.QueueResponse
		Base server.QueueResponse `json:"base"`
	}{q, was})
	if err != nil {
		return UserError(msgRefused)
	}
	req, err := c.request(ctx, http.MethodPut, "/queues/"+url.PathEscape(q.ID), bytes.NewReader(body))
	if err != nil {
		return c.msg(msgNotComics)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return UserError(msgUnsure) // it may have arrived
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusUnauthorized:
		return c.msg(msgPassword)
	case resp.StatusCode >= 500:
		return UserError(msgUnsure)
	}
	return UserError(msgRefused)
}

// Review lists the series that wait for a match, with the server's guesses.
func (c *Client) Review(ctx context.Context) ([]admin.ReviewItem, error) {
	var out struct {
		Items []admin.ReviewItem `json:"items"`
	}
	err := c.get(ctx, "/review", &out)
	return out.Items, err
}

// SearchMatches is what LCS's own match picker shows for a series and these words,
// the likeliest first.
func (c *Client) SearchMatches(ctx context.Context, seriesID, words string) ([]admin.VolumeHit, error) {
	var out []admin.VolumeHit
	err := c.get(ctx, "/review/search?q="+url.QueryEscape(words)+"&series="+url.QueryEscape(seriesID), &out)
	return out, err
}

// MatchOf is what a series is matched to, or nil from a server that is too old to say.
func (c *Client) MatchOf(ctx context.Context, seriesID string) (*admin.SeriesMatchInfo, error) {
	var out admin.SeriesMatchInfo
	if err := c.get(ctx, "/review/"+url.PathEscape(seriesID), &out); err != nil {
		if errors.Is(err, errNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &out, nil
}

// SaveMatch binds a series to exactly this match. The server then writes the
// details into the series' files, if it is set up to. replace lets it take the
// place of a confirmed match.
func (c *Client) SaveMatch(ctx context.Context, seriesID, source, volumeID string, replace bool) error {
	body, err := json.Marshal(struct {
		Source   string `json:"source"`
		VolumeID string `json:"volume_id"`
		Replace  bool   `json:"replace,omitempty"`
	}{source, volumeID, replace})
	if err != nil {
		return UserError(msgMatchRefused)
	}
	req, err := c.request(ctx, http.MethodPost, "/review/"+url.PathEscape(seriesID)+"/volume", bytes.NewReader(body))
	if err != nil {
		return c.msg(msgNotComics)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return UserError(msgMatchUnsure) // it may have arrived
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNoContent:
		return nil
	case resp.StatusCode == http.StatusUnauthorized:
		return c.msg(msgPassword)
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusConflict:
		if strings.Contains(problem(resp.Body), "offline") {
			return UserError(msgOffline)
		}
		return UserError(msgNotWaiting)
	case resp.StatusCode == http.StatusPreconditionFailed:
		return UserError(msgNoMatching)
	case resp.StatusCode >= 500: // it may have saved the match before it failed
		return UserError(msgMatchUnsure)
	case resp.StatusCode == http.StatusBadRequest:
		if strings.Contains(problem(resp.Body), admin.ErrNoVolume.Error()) {
			return UserError(msgNoIssues)
		}
	}
	return UserError(msgMatchRefused)
}

// problem is the message in an error's answer.
func problem(body io.Reader) string {
	var e struct {
		Error string `json:"error"`
	}
	json.NewDecoder(io.LimitReader(body, 64<<10)).Decode(&e)
	return e.Error
}

// away says that nothing answers. LCS saves the server on this Mac as 127.0.0.1.
func (c *Client) away() UserError {
	if u, err := url.Parse(c.baseURL); err == nil && u.User == nil && u.Hostname() == "127.0.0.1" {
		return UserError(msgClosed)
	}
	return c.msg(msgUnreachable)
}

// msg fills in the address. An address with a login, query or fragment in it
// is not echoed, so a password typed there never reaches a message.
func (c *Client) msg(m string) UserError {
	addr := c.baseURL
	if strings.ContainsAny(addr, "@?#") {
		addr = "the saved address"
	}
	return UserError(strings.ReplaceAll(m, "{url}", addr))
}

func (c *Client) request(ctx context.Context, method, pathAndQuery string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+pathAndQuery, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("lcs", c.password)
	req.Header.Set("X-Device-ID", "claude-lcs")
	req.Header.Set("X-Device-Name", "Claude (LCS)")
	return req, nil
}

func (c *Client) get(ctx context.Context, pathAndQuery string, out any) error {
	req, err := c.request(ctx, http.MethodGet, pathAndQuery, nil)
	if err != nil {
		return c.msg(msgNotComics)
	}
	// Transport errors are never passed on: they can quote the request.
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return c.away()
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return c.msg(msgPassword)
	case resp.StatusCode >= 500: // a proxy's 502/503 means the server is away
		return c.msg(msgUnreachable)
	case resp.StatusCode == http.StatusNotFound && pathAndQuery == "/queues":
		return UserError(msgNoQueues)
	case resp.StatusCode == http.StatusNotFound && pathAndQuery == "/now":
		return errNotFound
	case resp.StatusCode == http.StatusNotFound && strings.HasPrefix(pathAndQuery, "/stats/year"):
		return UserError(msgNoYear)
	case (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) &&
		strings.HasPrefix(pathAndQuery, "/review/") && !strings.HasPrefix(pathAndQuery, "/review/search"):
		return errNotFound
	case strings.HasPrefix(pathAndQuery, "/review") &&
		(resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusPreconditionFailed):
		return UserError(msgNoMatching)
	case resp.StatusCode != http.StatusOK:
		return c.msg(msgNotComics)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return c.msg(msgUnreachable)
	}
	if json.Unmarshal(body, out) != nil {
		return c.msg(msgNotComics)
	}
	return nil
}
