package enrichment

import (
	"path/filepath"
	"slices"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// EditionOf is the language whose editions are looked for first for a series: the one
// someone reads in, unless the comics say they are in another. "" is for the originals,
// and for everyone who didn't choose a language.
func EditionOf(st *store.Store, s *store.Series, issues []store.Issue) string {
	reads := st.Reads()
	if reads == "" {
		return ""
	}
	language := metadata.NameLanguage(filepath.Base(s.FolderPath))
	if language == "" {
		count := map[string]int{}
		for _, i := range issues {
			if l := metadata.NameLanguage(i.Filename); l != "" {
				count[l]++
				if count[l]*2 >= len(issues) {
					language = l
				}
			}
		}
	}
	if language == "" && s.Publisher != "" {
		language = metadata.LanguageOf(s.Publisher)
		if language == "" && !metadata.ReprintPublisher(s.Publisher) {
			language = "en" // Image says it's the original
		}
	}
	switch language {
	case "":
		return reads
	case "en":
		return ""
	}
	return language
}

// own is whether a publisher's books are in the language that is looked for.
func (w Wanted) own(publisher string) bool {
	return w.Language != "" && metadata.LanguageOf(publisher) == w.Language
}

// LateEdition is how many years after the original an edition in another language
// still begins.
const LateEdition = 10

// settled is w for what was found: without the language when there is no edition in it,
// so that the original is matched as for everyone else.
func (w Wanted) settled(found []Facts) Wanted {
	if w.Language == "" || slices.ContainsFunc(found, func(v Facts) bool {
		if nameScore(w.Name, v.Name) != scoreExactName && !v.aliased(w.Name) {
			return false
		}
		if !w.own(v.Publisher) && (!metadata.ReprintPublisher(v.Publisher) || metadata.LanguageOf(v.Publisher) != "") {
			return false // Panini Comics may be it
		}
		return !w.YearNamed || v.Year == 0 || v.Year >= w.Year-1 && v.Year <= w.Year+LateEdition
	}) {
		return w
	}
	w.Language = ""
	return w
}

// inLanguage is the volumes of a title in the language, for a folder of books.
func inLanguage(language, title string, list []comicvine.Volume) []comicvine.Volume {
	w := Wanted{Name: title, Language: language}
	return slices.DeleteFunc(slices.Clone(list), func(v comicvine.Volume) bool {
		return !w.own(v.Publisher) || !namedLike(title, v) && !volumeFacts(v).aliased(title)
	})
}
