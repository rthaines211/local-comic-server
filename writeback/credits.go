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

// peopleField is where a job goes, by store.PeopleFields, "writer" or
// "penciller"; nil for any other.
func peopleField(ci *metadata.ComicInfo, field string) *string {
	switch field {
	case "writer":
		return &ci.Writer
	case "penciller":
		return &ci.Penciller
	case "inker":
		return &ci.Inker
	case "colorist":
		return &ci.Colorist
	case "letterer":
		return &ci.Letterer
	case "cover_artist":
		return &ci.CoverArtist
	case "editor":
		return &ci.Editor
	}
	return nil
}

// WithTyped is credits with who someone typed (store.TypedPeople) in the place of
// whoever had those jobs. A person who is known keeps their number.
func WithTyped(credits []store.Creator, typed map[string]string) []store.Creator {
	var out []store.Creator
	var into metadata.ComicInfo
	theirs := func(job string) bool {
		sel, ok := roleField[strings.ToLower(strings.TrimSpace(job))]
		if !ok {
			return false
		}
		for field := range typed {
			if sel(&into) == peopleField(&into, field) {
				return true
			}
		}
		return false
	}
	for _, c := range credits {
		var jobs []string
		for _, job := range strings.Split(c.Role, ",") {
			if !theirs(job) {
				jobs = append(jobs, strings.TrimSpace(job))
			}
		}
		if len(jobs) > 0 {
			c.Role = strings.Join(jobs, ", ")
			out = append(out, c)
		}
	}
	for _, field := range append([]string{"writer", "penciller"}, store.PeopleFields...) {
		for _, name := range store.Names(typed[field]) {
			job := strings.ReplaceAll(field, "_artist", "")
			at := slices.IndexFunc(out, func(c store.Creator) bool { return strings.EqualFold(c.Name, name) })
			if at >= 0 {
				out[at].Role += ", " + job
				continue
			}
			n := store.Creator{Name: name, Role: job}
			for _, c := range credits {
				if strings.EqualFold(c.Name, name) {
					n.ID, n.Name = c.ID, c.Name
				}
			}
			out = append(out, n)
		}
	}
	return out
}

// PeopleOf is who made a comic by store.PeopleFields, "writer" and "penciller":
// who someone typed, else who the match names, else who the comic itself does.
func PeopleOf(typed map[string]string, credits []store.Creator, own *metadata.ComicInfo) map[string]string {
	match := &metadata.ComicInfo{}
	applyCredits(match, credits)
	out := map[string]string{}
	for _, field := range append([]string{"writer", "penciller"}, store.PeopleFields...) {
		names, ok := typed[field]
		if !ok {
			names = *peopleField(match, field)
		}
		if !ok && names == "" && own != nil {
			names = store.PlainNames(*peopleField(own, field))
		}
		out[field] = names
	}
	return out
}

// TypeInto puts who someone typed (store.TypedPeople) into details.
func TypeInto(ci *metadata.ComicInfo, typed map[string]string) {
	for field, names := range typed {
		if is := peopleField(ci, field); is != nil {
			*is = names
		}
	}
}
