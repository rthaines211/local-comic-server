package admin

import (
	_ "embed"
	"net/http"
)

//go:embed templates/in_app.html
var inAppPage []byte

// handleInApp takes the place of the console when the LCS app runs the server.
// The app does all that the console does, and a change made here went past it.
func (a *Admin) handleInApp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusGone) // nothing was changed
	}
	w.Write(inAppPage)
}
