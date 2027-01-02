package server

import (
	_ "embed"
	"html/template"
	"net/http"
	"strings"
)

// The server's few web pages share one look, the Mac app's: its colors are those
// of lib/config/shop_colors.dart in rthaines211/spinrack, light and dark. Each page
// is sent whole, with nothing to load: a page may have no password for a second file.
var (
	//go:embed page_style.css
	pageStyle string
	// Made once with segno (error correction M) for the pages' App Store link, and
	// read back with OpenCV.
	//go:embed store_code.svg
	storeCode string
	//go:embed lcs_mark.svg
	lcsMark string
)

func webPage(html string) string {
	return strings.NewReplacer("/*page style*/", pageStyle, "<!--store code-->", storeCode, "<!--mark-->", lcsMark).Replace(html)
}

//go:embed welcome.html
var welcomeHTML string

var welcomeTmpl = template.Must(template.New("welcome").Parse(webPage(welcomeHTML)))

// wantsWelcome is a browser that opens the bare address and has no password yet.
// "/?sign-in" is the same address with the browser's password box. Apps ask for no
// web page, so they get the 401 they always got.
func wantsWelcome(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/" && !r.URL.Query().Has("sign-in") &&
		r.Header.Get("Authorization") == "" && strings.Contains(r.Header.Get("Accept"), "text/html")
}

// welcome says what this is and which app opens it. Anyone can see it, so it tells
// nothing of the library, the version or the network: only the address that was typed.
func welcome(w http.ResponseWriter, r *http.Request) {
	address := ""
	if !onlyThisComputer(hostOnly(r.Host)) {
		address = schemeOf(r) + "://" + r.Host
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store") // the same address is the status page once signed in
	welcomeTmpl.Execute(w, address)
}
