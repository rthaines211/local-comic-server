package enrichment

import (
	"regexp"
	"slices"
	"strconv"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// severalRe is a file with several issues: "Saga 007-008".
var severalRe = regexp.MustCompile(`(?:^|\D)(\d{1,4})\s*[-–+&]\s*#?(\d{1,4})(?:\D|$)`)

// Missing lists the issues of a volume, by number, that aren't among a series'
// comics though there are some before and after them. volume is the numbers of
// the volume's issues.
func Missing(s *store.Series, issues []store.Issue, volume []string) []int {
	k := kindsOf(s, issues)
	if k.count[single] == 0 {
		return nil // annuals or books: what's between them says little
	}
	have := map[int]bool{}
	first, last := 0, 0
	add := func(n int) {
		if len(have) == 0 || n < first {
			first = n
		}
		last = max(last, n)
		have[n] = true
	}
	for _, i := range issues {
		if of := k.of[i.ID]; of == annual || of == book {
			continue
		}
		n, err := strconv.Atoi(parse.WithoutVariant(parse.NormalizeNumber(i.Number)))
		if err != nil || n < 0 {
			continue
		}
		add(n)
		for _, m := range severalRe.FindAllStringSubmatch(i.Filename, -1) {
			from, _ := strconv.Atoi(m[1])
			to, _ := strconv.Atoi(m[2])
			for more := from + 1; from == n && to-from < 100 && more <= to; more++ {
				add(more)
			}
		}
	}
	var out []int
	for _, number := range volume {
		n, err := strconv.Atoi(parse.NormalizeNumber(number))
		if err == nil && n > first && n < last && !have[n] {
			have[n] = true
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// Refetch gets a matched series' details from ComicVine, and returns what
// writes them to it.
func (w *Worker) Refetch(seriesID string) (apply func() error, err error) {
	e, err := w.Store.GetSeriesEnrichment(seriesID)
	if err != nil {
		return nil, err
	}
	vd, vines, err := w.fetch(e.VolumeID)
	if err != nil {
		return nil, err
	}
	return func() error {
		w.writes.Lock()
		defer w.writes.Unlock()
		now, err := w.Store.GetSeriesEnrichment(seriesID)
		if err != nil || now.VolumeID != e.VolumeID {
			return ignoreGone(err) // matched to another meanwhile, which has its own
		}
		return w.save(seriesID, vd, vines, now.Status)
	}, nil
}
