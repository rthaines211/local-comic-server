package server

import (
	"net/http"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
)

// holdFilesWait is how long a rename waits for a scan to finish. It must stay
// below the HTTP server's ReadTimeout and SpinRack's 30 seconds; a var for tests.
var holdFilesWait = 12 * time.Second

// holdFiles keeps scans, organizing and writing details into files away until
// done is called, and waits for the one that is running. A scan reads the
// folders first and the database after, so to one that is under way a renamed
// comic would be gone and its series too. When it takes too long the request is
// answered and ok is false: nothing was changed, and asking again is safe.
//
// Read what is to be renamed after this: the scan can have changed it.
func (s *Server) holdFiles(w http.ResponseWriter) (done func(), ok bool) {
	if s.Admin == nil {
		return func() {}, true
	}
	for until := time.Now().Add(holdFilesWait); !s.Admin.BeginRename(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(until) {
			w.Header().Set("Retry-After", "30")
			writeJSONError(w, http.StatusServiceUnavailable, admin.RenameBusy(s.Admin.ScanState))
			return nil, false
		}
	}
	return s.Admin.EndRename, true
}
