// Package clientip decides which address a request came from, for throttling
// and logs.
package clientip

import (
	"net/http"
	"net/netip"
	"strings"
)

// Resolve returns the client's address. It is the connection's address unless
// that is a trusted proxy; then X-Forwarded-For is read from the right, since
// only the entries appended by trusted proxies can be believed, and the first
// untrusted address is the client. If every entry is trusted, the leftmost is.
//
// An entry that isn't a bare address stops the walk and the connection's
// address is used: text a client wrote must never become its identity.
// unreadable then reports it, since a trusted proxy sending such a header is
// misconfigured; the caller logs only the proxy's address, never the header,
// which may hold anything. It returns the zero Addr if RemoteAddr isn't an
// address and port.
func Resolve(r *http.Request, trusted []netip.Prefix) (client netip.Addr, unreadable bool) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	conn := normalize(peer.Addr())
	if !isTrusted(conn, trusted) {
		return conn, false
	}

	lines := r.Header.Values("X-Forwarded-For")
	if len(lines) == 0 {
		return conn, false
	}
	entries := strings.Split(strings.Join(lines, ","), ",")
	client = conn
	for i := len(entries) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(strings.TrimSpace(entries[i]))
		if err != nil {
			return conn, true
		}
		client = normalize(addr)
		if !isTrusted(client, trusted) {
			return client, false
		}
	}
	return client, false
}

// Key groups an address for throttling. IPv6 is grouped by /64 because one
// host is usually handed a whole /64 and could otherwise rotate through it.
func Key(addr netip.Addr) string {
	addr = normalize(addr)
	switch {
	case !addr.IsValid():
		return "unknown"
	case addr.Is4():
		return addr.String()
	}
	prefix, _ := addr.Prefix(64) // cannot fail: 64 fits an IPv6 address
	return prefix.String()
}

// normalize drops what would stop an address matching a prefix or another
// spelling of itself: a zone, or IPv4 written as IPv6.
func normalize(addr netip.Addr) netip.Addr {
	return addr.WithZone("").Unmap()
}

func isTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
