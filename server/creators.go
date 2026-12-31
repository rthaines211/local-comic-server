package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/creators"
	"github.com/rthaines211/gutter-server/store"
)

// CreatorListEntry is one entry of GET /creators: a library creator grouped
// by ComicVine person ID (or by lowercased name when the matcher hasn't
// backfilled an ID yet).
type CreatorListEntry struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Roles     []string `json:"roles"`
	SeriesIds []string `json:"seriesIds"`
}

// creatorAgg accumulates one CreatorListEntry's roles/series across the
// series_enrichment rows that credit them.
type creatorAgg struct {
	id        int64
	name      string
	roles     map[string]bool
	seriesIds map[string]bool
}

// libraryCreators walks every series_enrichment row's creators JSON and
// returns only in-scope (RoleGroup != "") credits, keyed by ComicVine person
// ID when it's set, otherwise by lowercased trimmed name.
func (s *Server) libraryCreators() (map[string]*creatorAgg, error) {
	enrichment, err := s.Store.ListSeriesEnrichmentMap()
	if err != nil {
		return nil, err
	}

	parents, err := s.Store.AnnualParents()
	if err != nil {
		return nil, err
	}

	hidden, err := s.Store.HiddenSeriesIDs()
	if err != nil {
		return nil, err
	}

	byKey := make(map[string]*creatorAgg)
	for seriesID, e := range enrichment {
		if hidden[seriesID] {
			continue
		}
		if p := parents[seriesID]; p != "" {
			seriesID = p // an annual's credits count for the series it is in
		}
		var credits []store.Creator
		if e.Creators == "" {
			continue
		}
		if err := json.Unmarshal([]byte(e.Creators), &credits); err != nil {
			continue // malformed creators JSON is data, not a bug
		}
		for _, c := range onePerson(credits) {
			// c.Role is ComicVine's raw field and can carry several
			// comma-separated roles ("penciler, inker"); scope each one
			// individually, same as the cv_credit index build does for
			// issue-level credits (creators/index.go).
			for _, role := range creators.SplitRoles(c.Role) {
				if creators.RoleGroup(role) == "" {
					continue
				}
				key := creatorKey(c.ID, c.Name)
				a, ok := byKey[key]
				if !ok {
					a = &creatorAgg{id: c.ID, name: c.Name, roles: map[string]bool{}, seriesIds: map[string]bool{}}
					byKey[key] = a
				}
				a.roles[role] = true
				a.seriesIds[seriesID] = true
			}
		}
	}
	return byKey, nil
}

// onePerson takes apart what older versions kept as one person: the names someone
// typed into one box, "Tom King, Clay Mann". Those have no ComicVine number.
func onePerson(credits []store.Creator) []store.Creator {
	out := make([]store.Creator, 0, len(credits))
	for _, c := range credits {
		names := []string{c.Name}
		if c.ID == 0 {
			names = nil
			for _, n := range splitCreators(c.Name) {
				if last := len(names) - 1; last >= 0 && (strings.EqualFold(strings.TrimSuffix(n, "."), "jr") || strings.EqualFold(strings.TrimSuffix(n, "."), "sr")) {
					names[last] += ", " + n // "John Romita, Jr."
					continue
				}
				names = append(names, n)
			}
		}
		for _, n := range names {
			c.Name = n
			out = append(out, c)
		}
	}
	return out
}

// creatorKey groups by ComicVine person ID when it's known (> 0), otherwise
// by lowercased trimmed name — the same rule for both /creators and
// /creators/lookup's library fallback.
func creatorKey(id int64, name string) string {
	if id > 0 {
		return "id:" + strconv.FormatInt(id, 10)
	}
	return "name:" + strings.ToLower(strings.TrimSpace(name))
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// HandleCreatorsList handles GET /creators.
func (s *Server) HandleCreatorsList(w http.ResponseWriter, r *http.Request) {
	byKey, err := s.libraryCreators()
	if err != nil {
		writeInternalError(w, err)
		return
	}

	entries := make([]CreatorListEntry, 0, len(byKey))
	for _, a := range byKey {
		entries = append(entries, CreatorListEntry{
			ID:        a.id,
			Name:      a.name,
			Roles:     sortedKeys(a.roles),
			SeriesIds: sortedKeys(a.seriesIds),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if len(entries[i].SeriesIds) != len(entries[j].SeriesIds) {
			return len(entries[i].SeriesIds) > len(entries[j].SeriesIds)
		}
		return entries[i].Name < entries[j].Name
	})

	writeJSON(w, entries)
}

// CreatorDetailResponse is the JSON payload for GET /creators/{personId}.
type CreatorDetailResponse struct {
	ID                  int64             `json:"id"`
	Name                string            `json:"name"`
	Roles               []string          `json:"roles"`
	SeriesIds           []string          `json:"seriesIds"`
	VolumesOwned        int               `json:"volumesOwned"`
	VolumesTotal        int               `json:"volumesTotal"`
	Bibliography        []creators.Volume `json:"bibliography"`
	BibliographyPending bool              `json:"bibliographyPending"`
}

// HandleCreatorDetail handles GET /creators/{personId}.
func (s *Server) HandleCreatorDetail(w http.ResponseWriter, r *http.Request) {
	personID, err := strconv.ParseInt(r.PathValue("personId"), 10, 64)
	if err != nil || personID <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid person id")
		return
	}

	byKey, err := s.libraryCreators()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	agg, inLibrary := byKey[creatorKey(personID, "")]

	name := ""
	knownToIndex := false
	// During a rebuild the single pinned connection PersonName reads from is
	// busy for ~15s; skip the index entirely rather than blocking the
	// request on it, and fall back to the library-derived name below.
	if s.creators() != nil && s.creators().Ready() {
		if n, err := s.creators().PersonName(personID); err == nil {
			name = n
			knownToIndex = true
		}
	}
	if name == "" && inLibrary {
		name = agg.name
	}
	if !knownToIndex && !inLibrary {
		writeJSONError(w, http.StatusNotFound, "creator not found")
		return
	}

	resp := CreatorDetailResponse{ID: personID, Name: name}
	if inLibrary {
		resp.Roles = sortedKeys(agg.roles)
		resp.SeriesIds = sortedKeys(agg.seriesIds)
	} else {
		resp.Roles = []string{}
		resp.SeriesIds = []string{}
	}

	if s.creators() != nil && s.creators().Ready() {
		owned, err := s.Store.OwnedCVIssues()
		if err != nil {
			writeInternalError(w, err)
			return
		}
		ownership, err := s.creators().Ownership(owned)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		bibliography, err := s.creators().Bibliography(personID, ownership)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if parents, err := s.Store.AnnualParents(); err == nil {
			for i := range bibliography {
				if p := parents[bibliography[i].SeriesID]; p != "" {
					bibliography[i].SeriesID = p
				}
			}
		}
		resp.Bibliography = bibliography
		resp.VolumesTotal = len(bibliography)
		for _, v := range bibliography {
			if v.Owned != "none" {
				resp.VolumesOwned++
			}
		}
	} else {
		resp.VolumesOwned = len(resp.SeriesIds)
		resp.VolumesTotal = 0
		resp.BibliographyPending = s.creators() != nil && !s.creators().Ready()
	}

	writeJSON(w, resp)
}

// creatorMatchJSON is the shape of every /creators/lookup entry, used both
// for a real index match and the no-index library fallback so the two paths
// never drift apart.
type creatorMatchJSON struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Volumes int    `json:"volumes"`
}

// HandleCreatorLookup handles GET /creators/lookup?name=.
func (s *Server) HandleCreatorLookup(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "missing name")
		return
	}

	matches := []creatorMatchJSON{}
	if s.creators() != nil && s.creators().Ready() {
		found, err := s.creators().LookupByName(name)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		for _, m := range found {
			matches = append(matches, creatorMatchJSON{ID: m.ID, Name: m.Name, Volumes: m.Volumes})
		}
	} else {
		byKey, err := s.libraryCreators()
		if err != nil {
			writeInternalError(w, err)
			return
		}
		for _, a := range byKey {
			if strings.EqualFold(strings.TrimSpace(a.name), name) {
				matches = append(matches, creatorMatchJSON{ID: a.id, Name: a.name, Volumes: 0})
			}
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].ID < matches[j].ID })

	writeJSON(w, matches)
}

// HandleCreatorVolume handles GET /creators/volumes/{id}.
func (s *Server) HandleCreatorVolume(w http.ResponseWriter, r *http.Request) {
	if s.creators() == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "creator index unavailable")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid volume id")
		return
	}

	detail, err := s.creators().VolumeInfo(id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSONError(w, http.StatusNotFound, "volume not found")
			return
		}
		writeInternalError(w, err)
		return
	}
	writeJSON(w, detail)
}

// HandleCreatorIssueCredits handles GET /creators/issues/{comicId}.
func (s *Server) HandleCreatorIssueCredits(w http.ResponseWriter, r *http.Request) {
	comicID := r.PathValue("comicId")
	cvIssueID, err := s.Store.IssueComicVineID(comicID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "comic has no matched comicvine issue")
			return
		}
		writeInternalError(w, err)
		return
	}

	indexed := s.creators() != nil
	if indexed {
		credits, err := s.creators().IssueCredits(cvIssueID)
		if err == nil && len(credits) > 0 {
			writeJSON(w, credits)
			return
		}
		// A CV issue id stored on the comic that's missing from localcv
		// (newer than the file, stale sidecar, partial rebuild) surfaces as
		// sql.ErrNoRows. ComicVine may know it.
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			writeInternalError(w, err)
			return
		}
	}
	// Who the match named, from a file that isn't there any more or an earlier answer.
	if e, err := s.Store.GetIssueEnrichment(comicID); err == nil {
		if credits := readCreators(e.Creators); len(credits) > 0 {
			writeJSON(w, credits)
			return
		}
	}
	if s.Enrichment != nil {
		credits, err := s.Enrichment.People(cvIssueID)
		if err == nil {
			writeJSON(w, append([]store.Creator{}, credits...))
			return
		}
		if !comicvine.Outage(err) {
			writeInternalError(w, err)
			return
		}
		if !indexed {
			writeJSONError(w, http.StatusServiceUnavailable, "ComicVine isn't answering just now.")
			return
		}
	}
	if !indexed {
		writeJSONError(w, http.StatusServiceUnavailable, "creator index unavailable")
		return
	}
	writeJSONError(w, http.StatusNotFound, "comicvine issue not found")
}

// creators is the index of who made what, nil without a matching data file.
func (s *Server) creators() *creators.Index {
	if s.Creators != nil {
		return s.Creators
	}
	return s.lateCreators.Load()
}

// SetCreators gives a server that runs the index of a data file that came later.
func (s *Server) SetCreators(x *creators.Index) { s.lateCreators.Store(x) }
