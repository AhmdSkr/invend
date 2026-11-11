package config

import (
	"net/netip"
	"reflect"
	"strings"
	"testing"
)

func env(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

func TestLoadUsesDefaultsAndOverrides(t *testing.T) {
	tests := []struct {
		name string
		vars map[string]string
		want Config
	}{
		{
			name: "nothing set starts on loopback port 8080 with text logs",
			want: Config{Host: "127.0.0.1", Port: 8080, LogFormat: LogFormatText, DBPath: "invend.db"},
		},
		{
			name: "empty values count as unset",
			vars: map[string]string{"INVEND_HOST": "", "INVEND_PORT": "", "INVEND_LOG_FORMAT": "", "INVEND_DB_PATH": ""},
			want: Config{Host: "127.0.0.1", Port: 8080, LogFormat: LogFormatText, DBPath: "invend.db"},
		},
		{
			name: "host can be every interface",
			vars: map[string]string{"INVEND_HOST": "0.0.0.0"},
			want: Config{Host: "0.0.0.0", Port: 8080, LogFormat: LogFormatText, DBPath: "invend.db"},
		},
		{
			name: "host can be an IPv6 address",
			vars: map[string]string{"INVEND_HOST": "::1"},
			want: Config{Host: "::1", Port: 8080, LogFormat: LogFormatText, DBPath: "invend.db"},
		},
		{
			name: "port can be overridden",
			vars: map[string]string{"INVEND_PORT": "9090"},
			want: Config{Host: "127.0.0.1", Port: 9090, LogFormat: LogFormatText, DBPath: "invend.db"},
		},
		{
			name: "lowest port is accepted",
			vars: map[string]string{"INVEND_PORT": "1"},
			want: Config{Host: "127.0.0.1", Port: 1, LogFormat: LogFormatText, DBPath: "invend.db"},
		},
		{
			name: "highest port is accepted",
			vars: map[string]string{"INVEND_PORT": "65535"},
			want: Config{Host: "127.0.0.1", Port: 65535, LogFormat: LogFormatText, DBPath: "invend.db"},
		},
		{
			name: "text logs can be asked for by name",
			vars: map[string]string{"INVEND_LOG_FORMAT": "text"},
			want: Config{Host: "127.0.0.1", Port: 8080, LogFormat: LogFormatText, DBPath: "invend.db"},
		},
		{
			name: "json logs can be turned on",
			vars: map[string]string{"INVEND_LOG_FORMAT": "json"},
			want: Config{Host: "127.0.0.1", Port: 8080, LogFormat: LogFormatJSON, DBPath: "invend.db"},
		},
		{
			name: "the database can live elsewhere",
			vars: map[string]string{"INVEND_DB_PATH": "/data/inventory.db"},
			want: Config{Host: "127.0.0.1", Port: 8080, LogFormat: LogFormatText, DBPath: "/data/inventory.db"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Load(env(tt.vars))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Load() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadRejectsBadValuesAndNamesTheVariable(t *testing.T) {
	tests := []struct {
		name     string
		variable string
		value    string
	}{
		{name: "host that is a name", variable: "INVEND_HOST", value: "localhost"},
		{name: "host with a port", variable: "INVEND_HOST", value: "127.0.0.1:8080"},
		{name: "host with an octet out of range", variable: "INVEND_HOST", value: "999.0.0.1"},
		{name: "host in URL brackets", variable: "INVEND_HOST", value: "[::1]"},
		{name: "host with a space", variable: "INVEND_HOST", value: "127.0.0.1 "},
		{name: "port that is not a number", variable: "INVEND_PORT", value: "not-a-port"},
		{name: "port with trailing text", variable: "INVEND_PORT", value: "8080x"},
		{name: "port zero", variable: "INVEND_PORT", value: "0"},
		{name: "negative port", variable: "INVEND_PORT", value: "-1"},
		{name: "port with a plus sign", variable: "INVEND_PORT", value: "+8080"},
		{name: "port above the range", variable: "INVEND_PORT", value: "65536"},
		{name: "unknown log format", variable: "INVEND_LOG_FORMAT", value: "xml"},
		{name: "log format in the wrong case", variable: "INVEND_LOG_FORMAT", value: "JSON"},
		{name: "trusted proxy that is a name", variable: "INVEND_TRUSTED_PROXIES", value: "proxy.local"},
		{name: "trusted proxy with a port", variable: "INVEND_TRUSTED_PROXIES", value: "10.0.0.1:443"},
		{name: "trusted prefix too long", variable: "INVEND_TRUSTED_PROXIES", value: "10.0.0.0/33"},
		{name: "trusted proxy with a zone", variable: "INVEND_TRUSTED_PROXIES", value: "fe80::1%eth0"},
		{name: "mapped trusted prefix shorter than /96", variable: "INVEND_TRUSTED_PROXIES", value: "::ffff:0:0/95"},
		{name: "one bad trusted proxy among good ones", variable: "INVEND_TRUSTED_PROXIES", value: "127.0.0.1, nope"},
		{name: "empty trusted proxy entry", variable: "INVEND_TRUSTED_PROXIES", value: "127.0.0.1,"},
		{name: "trusted proxies that are only spaces", variable: "INVEND_TRUSTED_PROXIES", value: "  "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(map[string]string{tt.variable: tt.value}))
			if err == nil {
				t.Fatalf("Load() accepted %s=%q, want an error", tt.variable, tt.value)
			}
			if !strings.Contains(err.Error(), tt.variable) {
				t.Errorf("error %q does not name %s", err, tt.variable)
			}
		})
	}
}

func TestLoadTrustedProxies(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{name: "unset trusts nobody", raw: "", want: nil},
		{name: "an address is trusted as itself", raw: "127.0.0.1", want: []string{"127.0.0.1/32"}},
		{name: "an IPv6 address is trusted as itself", raw: "::1", want: []string{"::1/128"}},
		{name: "a mapped IPv4 address is unmapped", raw: "::ffff:10.0.0.1", want: []string{"10.0.0.1/32"}},
		{name: "a prefix is kept", raw: "10.0.0.0/8", want: []string{"10.0.0.0/8"}},
		{name: "a prefix with host bits is masked", raw: "192.168.1.7/24", want: []string{"192.168.1.0/24"}},
		{name: "a mapped prefix is unmapped", raw: "::ffff:10.0.0.0/104", want: []string{"10.0.0.0/8"}},
		{name: "a mapped prefix with host bits is unmapped and masked", raw: "::ffff:192.168.1.7/120", want: []string{"192.168.1.0/24"}},
		{name: "the whole mapped range is all of IPv4", raw: "::ffff:0:0/96", want: []string{"0.0.0.0/0"}},
		{
			name: "a list with spaces",
			raw:  " 127.0.0.1 , 10.0.0.0/8,\tfd00::/8 ",
			want: []string{"127.0.0.1/32", "10.0.0.0/8", "fd00::/8"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(env(map[string]string{"INVEND_TRUSTED_PROXIES": tt.raw}))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			var want []netip.Prefix
			for _, p := range tt.want {
				want = append(want, netip.MustParsePrefix(p))
			}
			if !reflect.DeepEqual(cfg.TrustedProxies, want) {
				t.Errorf("TrustedProxies = %v, want %v", cfg.TrustedProxies, want)
			}
		})
	}
}

func TestLoadAddressIgnoresUnrelatedSettings(t *testing.T) {
	cfg, err := LoadAddress(env(map[string]string{
		"INVEND_LOG_FORMAT":      "nonsense",
		"INVEND_DB_PATH":         "\x00not a path",
		"INVEND_TRUSTED_PROXIES": "not-a-proxy, ::ffff:0:0/8",
	}))
	if err != nil {
		t.Fatalf("LoadAddress() = %v, want nil", err)
	}
	want := Config{Host: defaultHost, Port: defaultPort, LogFormat: LogFormatText}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("LoadAddress() = %+v, want %+v", cfg, want)
	}
}

func TestLoadDBPathIgnoresUnrelatedSettings(t *testing.T) {
	tests := []struct {
		name string
		vars map[string]string
		want string
	}{
		{
			name: "bad server settings do not matter",
			vars: map[string]string{"INVEND_HOST": "nonsense", "INVEND_PORT": "nope", "INVEND_LOG_FORMAT": "xml"},
			want: "invend.db",
		},
		{
			name: "the configured path is used",
			vars: map[string]string{"INVEND_DB_PATH": "backup-target.db", "INVEND_PORT": "nope"},
			want: "backup-target.db",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LoadDBPath(env(tt.vars)); got != tt.want {
				t.Errorf("LoadDBPath() = %q, want %q", got, tt.want)
			}
		})
	}
}
