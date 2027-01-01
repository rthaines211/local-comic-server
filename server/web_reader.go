package server

import (
	_ "embed"
	"net/http"
)

//go:embed web_reader.html
var webReaderHTML []byte

// HandleWebReader serves GET /read: a trial of reading in a web browser. All it
// needs is in the page, and it asks what SpinRack asks.
func (s *Server) HandleWebReader(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(webReaderHTML)
}
