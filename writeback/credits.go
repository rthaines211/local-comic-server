package writeback

import (
	"slices"
	"strings"

	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// roleField maps a job, as ComicVine, Metron and GCD call it, to a pointer-selector
// over the matching ComicInfo credit field. Jobs absent from this table are dropped.
var roleField = map[string]func(*metadata.ComicInfo) *string{}

func init() {
	for _, f := range []struct {
		jobs  string
		field func(*metadata.ComicInfo) *string
	}{
		{"writer script scripter plot plotter story", func(ci *metadata.ComicInfo) *string { return &ci.Writer }},
		{"penciler penciller pencils artist art painter painting", func(ci *metadata.ComicInfo) *string { return &ci.Penciller }},
		{"inker inks", func(ci *metadata.ComicInfo) *string { return &ci.Inker }},
		{"colorist colourist colors colours", func(ci *metadata.ComicInfo) *string { return &ci.Colorist }},
		{"letterer letters", func(ci *metadata.ComicInfo) *string { return &ci.Letterer }},
		{"cover coverartist", func(ci *metadata.ComicInfo) *string { return &ci.CoverArtist }},
		{"editor editing", func(ci *metadata.ComicInfo) *string { return &ci.Editor }},
	} {
		for _, job := range strings.Fields(f.jobs) {
			roleField[job] = f.field
		}
	}
	roleField["cover artist"] = roleField["cover"]
}

// applyCredits populates ci's credit fields from a typed roster. A person with
// several jobs ("penciler, inker") is in the field of each. Multiple people in one
// field are comma-joined in input order, each once. Unknown jobs are dropped
// rather than stuffed into a generic field. An empty roster leaves ci untouched.
func applyCredits(ci *metadata.ComicInfo, creators []store.Creator) {
	byField := map[*string][]string{}
	for _, c := range creators {
		if c.Name == "" {
			continue
		}
		for _, job := range strings.Split(c.Role, ",") {
			sel, ok := roleField[strings.ToLower(strings.TrimSpace(job))]
			if !ok {
				continue
			}
			field := sel(ci)
			if !slices.Contains(byField[field], c.Name) {
				byField[field] = append(byField[field], c.Name)
			}
		}
	}
	for field, names := range byField {
		*field = strings.Join(names, ", ")
	}
}
