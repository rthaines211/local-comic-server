package server

import (
	"net"
	"net/http"
	"strings"
)

// fromOutside is the address of a device that connected over the internet with
// nothing to protect the password on the way, or "". It can only tell when the
// device's own address gets here: Docker on a Mac or Windows shows its own.
func fromOutside(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	from := net.ParseIP(dropZone(host))
	if from == nil || r.TLS != nil {
		return ""
	}
	if from.IsLoopback() {
		// A proxy on this computer. Only one that says it was plain http counts:
		// many don't say, and are there for https.
		if !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "http") {
			return ""
		}
		from = net.ParseIP(clientAddr(r))
	}
	if from == nil || !isPublic(from) || besideUs(from, ownNets()) {
		return ""
	}
	return from.String()
}

func dropZone(host string) string {
	host, _, _ = strings.Cut(host, "%")
	return host
}

// sharedNet is what Tailscale gives its devices, and providers their customers.
var sharedNet = net.IPNet{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}

func isPublic(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !sharedNet.Contains(ip)
}

// ownNets is the networks this computer is on; a var for tests.
var ownNets = func() (nets []*net.IPNet) {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			nets = append(nets, n)
		}
	}
	return nets
}

// homePrefix is how much of an IPv6 address all devices of a home share, whose
// every device has a public one.
const homePrefix = 56

// besideUs reports whether ip is on a network of this computer.
func besideUs(ip net.IP, nets []*net.IPNet) bool {
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
		if n.IP.To4() == nil && ip.To4() == nil {
			mask := net.CIDRMask(homePrefix, 128)
			if n.IP.Mask(mask).Equal(ip.Mask(mask)) {
				return true
			}
		}
	}
	return false
}
