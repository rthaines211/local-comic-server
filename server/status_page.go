package server

import (
	_ "embed"
	"html/template"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

//go:embed status_page.html
var statusPageHTML string

var statusPageTmpl = template.Must(template.New("status").Parse(statusPageHTML))

// HandleStatusPage serves GET /: version, scan progress, and the URL to
// enter in SpinRack. Behind the global auth middleware like everything else.
func (s *Server) HandleStatusPage(w http.ResponseWriter, r *http.Request) {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	var snap admin.ScanSnapshot
	match := false
	var dirs []string
	if s.Admin != nil {
		dirs = s.chosenDirs()
		if s.Admin.ScanState != nil {
			snap = s.Admin.ScanState.Snapshot()
		}
		match = s.Admin.MatchesFromFile()
	}
	count, tucked := 0, 0
	var notices []store.Notice
	if s.Store != nil {
		if !isGuest(r) {
			notices, _ = s.Store.Notices()
		}
		count, _ = s.Store.SeriesCount()
		tucked, _ = s.Store.TuckedAnnuals()
	}
	if l := lentTo(r); l != nil {
		count, tucked, snap, match, dirs = len(l.series), 0, admin.ScanSnapshot{}, false, nil
	}
	port := "80"
	host := r.Host
	if h, p, err := net.SplitHostPort(r.Host); err == nil {
		host, port = h, p
	}
	urls := []string{scheme + "://" + r.Host}
	local := onlyThisComputer(host)
	if local {
		urls = nil
		if !inContainer() {
			for _, ip := range lanAddresses(networks()) {
				urls = append(urls, scheme+"://"+net.JoinHostPort(ip, port))
			}
		}
	}
	canConnect := s.AuthOff || s.deviceKeys != nil && !isGuest(r) && r.Context().Value(byKey{}) == nil
	var collections []store.Collection // to lend, which takes a password to keep the rest shut
	if canConnect && !s.AuthOff && s.Store != nil {
		collections, _ = s.Store.ListCollections()
	}
	source, exact := admin.SourceURL()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	statusPageTmpl.Execute(w, map[string]any{
		"Version":    admin.Version,
		"Source":     source,
		"Exact":      exact,
		"Scanning":   snap.IsScanning,
		"Scanned":    snap.Scanned,
		"Total":      snap.Total,
		"Count":      count,
		"Tucked":     tucked,
		"Failure":    snap.LastScanError,
		"Unreadable": snap.UnreadableFolders,
		"Notices":    notices,
		"Dirs":       strings.Join(dirs, ", "),
		"Match":      match,
		"URLs":       urls,
		"Local":      local,
		"Container":  inContainer(),
		"Port":       port,
		"CanConnect": canConnect,
		"Lend":       collections,
		"Digits":     !s.AuthOff,
		"First":      firstOf(urls),
	})
}

func firstOf(urls []string) string {
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

// onlyThisComputer says a host name means the computer it is typed on, so an
// iPad can't use it.
func onlyThisComputer(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	ip := net.ParseIP(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// inContainer: Docker's own network is all a container sees, not the
// computer's address.
var inContainer = func() bool {
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}

// InContainer reports whether this runs in Docker or the like.
func InContainer() bool { return inContainer() }

// network is one of the computer's network connections with an address on it.
type network struct {
	name string
	vpn  bool // point to point: a device at home isn't on it
	ip   net.IP
}

var networks = func() (out []network) {
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				out = append(out, network{i.Name, i.Flags&net.FlagPointToPoint != 0, n.IP})
			}
		}
	}
	return out
}

// lanAddresses picks the addresses other devices at home can use. A VPN's
// counts only when there is nothing else, and Docker's own networks never do.
func lanAddresses(all []network) []string {
	var home, vpn []string
	for _, n := range all {
		ip := n.ip.To4()
		if ip == nil || !ip.IsGlobalUnicast() ||
			strings.HasPrefix(n.name, "docker") || strings.HasPrefix(n.name, "br-") || strings.HasPrefix(n.name, "veth") {
			continue
		}
		if n.vpn {
			vpn = append(vpn, ip.String())
		} else {
			home = append(home, ip.String())
		}
	}
	if len(home) > 0 {
		return home
	}
	return vpn
}
