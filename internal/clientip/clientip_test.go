package clientip

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func prefixes(raw ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, p := range raw {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}

func TestResolve(t *testing.T) {
	proxies := prefixes("10.0.0.0/8", "fd00::/8")

	tests := []struct {
		name    string
		remote  string
		xff     []string
		trusted []netip.Prefix
		want    string
		// unreadable is set when a trusted peer sent an entry that
		// isn't an address.
		unreadable bool
	}{
		{name: "no proxies trusted uses the connection", remote: "203.0.113.7:4000", want: "203.0.113.7"},
		{
			name:   "a forwarded header is ignored when nobody is trusted",
			remote: "203.0.113.7:4000", xff: []string{"198.51.100.1"},
			want: "203.0.113.7",
		},
		{
			name:   "a forwarded header from an untrusted peer is ignored",
			remote: "203.0.113.7:4000", xff: []string{"198.51.100.1"}, trusted: proxies,
			want: "203.0.113.7",
		},
		{
			name:   "a trusted peer without a header is the client",
			remote: "10.0.0.2:4000", trusted: proxies,
			want: "10.0.0.2",
		},
		{
			name:   "a trusted peer names the client",
			remote: "10.0.0.2:4000", xff: []string{"203.0.113.7"}, trusted: proxies,
			want: "203.0.113.7",
		},
		{
			name:   "a client cannot prepend its way past the proxy",
			remote: "10.0.0.2:4000", xff: []string{"198.51.100.1, 203.0.113.7"}, trusted: proxies,
			want: "203.0.113.7",
		},
		{
			name:   "trusted hops on the right are skipped",
			remote: "10.0.0.2:4000", xff: []string{"198.51.100.1, 203.0.113.7, 10.0.0.9"}, trusted: proxies,
			want: "203.0.113.7",
		},
		{
			name:   "every header line is read, the last line rightmost",
			remote: "10.0.0.2:4000", xff: []string{"198.51.100.1", "203.0.113.7, 10.0.0.9"}, trusted: proxies,
			want: "203.0.113.7",
		},
		{
			name:   "a chain of only trusted hops gives the leftmost",
			remote: "10.0.0.2:4000", xff: []string{"10.0.0.5, 10.0.0.9"}, trusted: proxies,
			want: "10.0.0.5",
		},
		{
			name:   "garbage on the right falls back to the connection",
			remote: "10.0.0.2:4000", xff: []string{"203.0.113.7, not-an-ip"}, trusted: proxies,
			want: "10.0.0.2", unreadable: true,
		},
		{
			name:   "garbage between trusted hops falls back to the connection",
			remote: "10.0.0.2:4000", xff: []string{"203.0.113.7, unknown, 10.0.0.9"}, trusted: proxies,
			want: "10.0.0.2", unreadable: true,
		},
		{
			name:   "garbage left of the client is never reached",
			remote: "10.0.0.2:4000", xff: []string{"<script>, 203.0.113.7"}, trusted: proxies,
			want: "203.0.113.7",
		},
		{
			name:   "an empty entry falls back to the connection",
			remote: "10.0.0.2:4000", xff: []string{"203.0.113.7, "}, trusted: proxies,
			want: "10.0.0.2", unreadable: true,
		},
		{
			name:   "an empty header falls back to the connection",
			remote: "10.0.0.2:4000", xff: []string{""}, trusted: proxies,
			want: "10.0.0.2", unreadable: true,
		},
		{
			name:   "an entry with a port is not a bare address",
			remote: "10.0.0.2:4000", xff: []string{"203.0.113.7:5555"}, trusted: proxies,
			want: "10.0.0.2", unreadable: true,
		},
		{
			name:   "a mapped trusted peer and a mapped client are unmapped",
			remote: "[::ffff:10.0.0.2]:4000", xff: []string{"::ffff:203.0.113.7"}, trusted: proxies,
			want: "203.0.113.7",
		},
		{
			name:   "IPv6 through an IPv6 proxy",
			remote: "[fd00::1]:4000", xff: []string{"2001:db8::7"}, trusted: proxies,
			want: "2001:db8::7",
		},
		{
			name:   "a zoned trusted peer still matches",
			remote: "[fd00::1%eth0]:4000", xff: []string{"2001:db8::7"}, trusted: proxies,
			want: "2001:db8::7",
		},
		{name: "a remote address without a port is unknown", remote: "203.0.113.7", want: "invalid IP"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tt.remote
			for _, v := range tt.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			got, unreadable := Resolve(r, tt.trusted)
			if got.String() != tt.want || unreadable != tt.unreadable {
				t.Errorf("Resolve() = %s, %v; want %s, %v", got, unreadable, tt.want, tt.unreadable)
			}
		})
	}
}

func TestKey(t *testing.T) {
	tests := []struct {
		name string
		addr netip.Addr
		want string
	}{
		{name: "IPv4 is kept whole", addr: netip.MustParseAddr("203.0.113.7"), want: "203.0.113.7"},
		{name: "mapped IPv4 is unmapped", addr: netip.MustParseAddr("::ffff:203.0.113.7"), want: "203.0.113.7"},
		{name: "IPv6 is grouped by /64", addr: netip.MustParseAddr("2001:db8:1:2:aaaa::1"), want: "2001:db8:1:2::/64"},
		{name: "another host in the same /64 shares it", addr: netip.MustParseAddr("2001:db8:1:2:ffff::9"), want: "2001:db8:1:2::/64"},
		{name: "a zone is dropped", addr: netip.MustParseAddr("fe80::1%eth0"), want: "fe80::/64"},
		{name: "no address", addr: netip.Addr{}, want: "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Key(tt.addr); got != tt.want {
				t.Errorf("Key(%v) = %q, want %q", tt.addr, got, tt.want)
			}
		})
	}
}
