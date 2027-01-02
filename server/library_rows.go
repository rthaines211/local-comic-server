package server

import (
	"net/http"
	"slices"

	"github.com/rthaines211/gutter-server/store"
)

// libraryRow is a series as readers see it: what its match says merged in, and
// how far along it is.
type libraryRow struct {
	store.Series
	extra   seriesExtras
	genres  []string // never nil
	reading store.SeriesReading
}

func (r libraryRow) status() string {
	return computeStatus(r.IssueCount, r.reading.Read, r.reading.Started)
}

// libraryRows is every series readers see. It takes a few queries for all of
// them: one for each is most of a second in a library of 10,000.
func (s *Server) libraryRows() ([]libraryRow, error) {
	series, err := s.Store.ListShownSeries()
	if err != nil {
		return nil, err
	}
	read, err := s.Store.SeriesReadings()
	if err != nil {
		return nil, err
	}
	genres, err := s.Store.ListAllGenres()
	if err != nil {
		return nil, err
	}
	extras := s.enrichmentExtras()
	out := make([]libraryRow, len(series))
	for i, sr := range series {
		row := libraryRow{Series: sr, genres: genres[sr.ID], reading: read[sr.ID]}
		if e, ok := extras[sr.ID]; ok {
			row.extra, row.Series = e, mergeSeries(sr, e)
		}
		if row.genres == nil {
			row.genres = []string{}
		}
		out[i] = row
	}
	return out, nil
}

// libraryRowsFor is libraryRows without the owner's places for a guest, and only
// what was lent to one with a guest code.
func (s *Server) libraryRowsFor(r *http.Request) ([]libraryRow, error) {
	rows, err := s.libraryRows()
	if isGuest(r) {
		for i := range rows {
			rows[i].reading = store.SeriesReading{}
		}
	}
	if l := lentTo(r); l != nil {
		rows = slices.DeleteFunc(rows, func(row libraryRow) bool { return !l.shows(row.ID) })
	}
	return rows, err
}
