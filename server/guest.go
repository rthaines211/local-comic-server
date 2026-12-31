package server

import (
	"net/http"
	"slices"

	"github.com/rthaines211/gutter-server/store"
)

// The guest password is for family and friends: they read the comics and change
// nothing. A guest's reading places stay on the guest's own device. The
// library's are its owner's: a guest can't change them and isn't shown them.
// /sync gives a guest no places but the ids of every comic, because SpinRack
// drops the places of comics that aren't among those ids.

type guestKey struct{}

// isGuest reports whether a request came with the guest password.
func isGuest(r *http.Request) bool { return r.Context().Value(guestKey{}) != nil }

// guestReads is all a guest can ask for. What isn't here is refused, so a new
// route has to be added here or to ownersOnly (guest_test.go).
var guestReads = []string{
	"GET /{$}",
	"GET /healthz",
	"GET /sources",
	"GET /browse",
	"GET /search",
	"GET /comics/{id}/download",
	"GET /comics/{id}/info",
	"GET /comics/{id}/manifest",
	"GET /comics/{id}/detect-chapters/status",
	"GET /comics/{id}/pages/{num}",
	"GET /comics/{id}/pages/{num}/thumbnail",
	"GET /comics/{id}/pages/{num}/bubbles",
	"GET /comics/{id}/bubbles",
	"GET /comics/{id}/cover",
	"GET /reading",
	"GET /sync",
	"GET /settings",
	"GET /facets/{facet}",
	"GET /library/{id}/cover",
	"GET /library/refresh/status",
	"GET /library/{id}",
	"GET /library",
	"GET /collections",
	"GET /queues",
	"GET /smart-filters",
	"GET /smart-filters/{id}/series",
	"GET /presets",
	"GET /creators/lookup",
	"GET /creators/volumes/{id}",
	"GET /creators/issues/{comicId}",
	"GET /creators/{personId}",
	"GET /creators",
	"GET /opds",
	"GET /opds/{$}",
	"GET /opds/opensearch.xml",
	"GET /opds/search",
	"GET /opds/search/issues",
	"GET /opds/series",
	"GET /opds/series/{id}",
	"GET /opds/recent",
	"GET /opds/reading",
	"GET /opds/next-up",
	"GET /opds/collections",
	"GET /opds/collections/{id}",
	"GET /opds/queues",
	"GET /opds/queues/{id}",
	"GET /opds/arcs",
	"GET /opds/arcs/{id}",
	"GET /opds/publishers",
	"GET /opds/writers",
	"GET /opds/years",
	"GET /opds/download/{id}",
}

const (
	guestChanges = "This is the guest password. It opens comics and changes nothing in the library."
	guestLooks   = "The guest password doesn't open this."
)

// onlyReads keeps a guest to guestReads.
//
// A change is answered with 405, not 403: SpinRack keeps what it couldn't send
// and tries again after a 403, so one refused change would hold up all later
// ones, and be made after all once the full password is typed in.
func onlyReads(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isGuest(r) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				writeJSONError(w, http.StatusMethodNotAllowed, guestChanges)
				return
			}
			// "": no such route, or one that takes no GET. The mux says so.
			if _, pattern := mux.Handler(r); pattern != "" && !slices.Contains(guestReads, pattern) {
				writeJSONError(w, http.StatusForbidden, guestLooks)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// readBy is how many issues of a series whoever asks has read, as far as LCS
// knows.
func (s *Server) readBy(r *http.Request, series store.Series) int {
	if isGuest(r) {
		return 0
	}
	return s.countReadIssues(series)
}

// issuesFor is buildIssueList without the owner's places for a guest.
func (s *Server) issuesFor(r *http.Request, series *store.Series) []IssueResponse {
	issues := s.buildIssueList(series)
	if isGuest(r) {
		for i := range issues {
			issues[i].Status, issues[i].CurrentPage = "unread", nil
		}
	}
	return issues
}
