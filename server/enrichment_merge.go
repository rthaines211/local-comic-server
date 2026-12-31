package server

import (
	"encoding/json"
	"strings"

	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// seriesExtras carries enrichment-derived response fields for one series.
type seriesExtras struct {
	StartYear int
	Creators  []store.Creator
	Status    string // "auto" | "confirmed"
	Publisher string // override when non-empty
	Writer    string // derived from creators (store.WriterJob)
	Penciller string // derived (store.PencillerJob)
}

// enrichmentExtras loads all series enrichment as response-ready extras.
// Returns an empty map on error — enrichment must never break listings.
func (s *Server) enrichmentExtras() map[string]seriesExtras {
	m, err := s.Store.ListSeriesEnrichmentMap()
	if err != nil {
		return map[string]seriesExtras{}
	}
	out := make(map[string]seriesExtras, len(m))
	for id, e := range m {
		out[id] = extrasOf(e)
	}
	return out
}

func extrasOf(e store.SeriesEnrichment) seriesExtras {
	creators := readCreators(e.Creators)
	return seriesExtras{
		StartYear: e.StartYear,
		Creators:  creators,
		Status:    e.Status,
		Publisher: metadata.CanonicalPublisher(e.Publisher),
		Writer:    creatorsByJob(creators, store.WriterJob),
		Penciller: creatorsByJob(creators, store.PencillerJob),
	}
}

// readCreators is who a match or a person names, nil when that can't be read.
func readCreators(raw string) []store.Creator {
	var creators []store.Creator
	if json.Unmarshal([]byte(raw), &creators) != nil {
		return nil
	}
	for i := range creators {
		creators[i].Name = store.PlainNames(creators[i].Name)
	}
	return creators
}

// creatorsByJob joins the names of whoever has a job.
func creatorsByJob(creators []store.Creator, is func(job string) bool) string {
	var names []string
	for _, c := range creators {
		if store.HasJob(c.Role, is) {
			names = append(names, c.Name)
		}
	}
	return strings.Join(names, ", ")
}

// mergeSeries overlays enriched values onto a scanned series row, used by
// the facet computation so filters/counts reflect enriched data.
func mergeSeries(series store.Series, e seriesExtras) store.Series {
	if e.Publisher != "" {
		series.Publisher = e.Publisher
	}
	if e.Writer != "" {
		series.Writer = e.Writer
	}
	if e.Penciller != "" {
		series.Penciller = e.Penciller
	}
	if e.StartYear > 0 {
		series.Year = e.StartYear
	}
	return series
}
