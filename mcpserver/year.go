package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type yearIn struct {
	Year int `json:"year,omitempty" jsonschema:"such as 2026; left out for this year"`
}

type yearName struct {
	Name  string `json:"name"`
	Pages int    `json:"pages"`
}

type yearOut struct {
	Year           int        `json:"year"`
	ComicsFinished int        `json:"comics_finished"`
	Pages          int        `json:"pages"`
	Minutes        int        `json:"minutes"`
	Sessions       int        `json:"sessions" jsonschema:"times they sat down to read"`
	DaysRead       int        `json:"days_read"`
	LongestStreak  int        `json:"longest_streak" jsonschema:"most days in a row, within the year"`
	BusiestDay     string     `json:"busiest_day,omitempty"`
	BusiestPages   int        `json:"busiest_day_pages,omitempty"`
	PagesByMonth   []int      `json:"pages_by_month" jsonschema:"January first"`
	TopSeries      []yearName `json:"top_series,omitempty" jsonschema:"at most 10, by pages"`
	TopWriters     []yearName `json:"top_writers,omitempty" jsonschema:"at most 10, by pages of the series they write"`
	TopPublishers  []yearName `json:"top_publishers,omitempty"`
	TopGenres      []yearName `json:"top_genres,omitempty"`
	Years          []int      `json:"years_with_reading,omitempty" jsonschema:"newest first"`
}

func (t *tools) year(ctx context.Context, _ *mcp.CallToolRequest, in yearIn) (*mcp.CallToolResult, yearOut, error) {
	if err := t.begin(ctx); err != nil {
		return nil, yearOut{}, err
	}
	if in.Year != 0 && (in.Year < 2000 || in.Year > 9999) {
		return nil, yearOut{}, UserError("year should be a year, such as 2026.")
	}
	y, err := t.lib.c.Year(ctx, in.Year)
	if err != nil {
		return nil, yearOut{}, err
	}
	out := yearOut{Year: y.Year, ComicsFinished: y.ComicsFinished, Pages: y.PagesRead, Minutes: (y.TimeReadS + 30) / 60,
		Sessions: y.Sessions, DaysRead: y.DaysRead, LongestStreak: y.LongestStreak, PagesByMonth: y.Months[:], Years: y.Years}
	if d := y.BusiestDay; d != nil {
		out.BusiestDay, out.BusiestPages = d.Date, d.Pages
	}
	for _, s := range y.TopSeries {
		out.TopSeries = append(out.TopSeries, yearName{s.Name, s.Pages})
	}
	for _, n := range y.TopWriters {
		out.TopWriters = append(out.TopWriters, yearName(n))
	}
	for _, n := range y.TopPublishers {
		out.TopPublishers = append(out.TopPublishers, yearName(n))
	}
	for _, n := range y.TopGenres {
		out.TopGenres = append(out.TopGenres, yearName(n))
	}
	return nil, out, nil
}
