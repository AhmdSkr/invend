package config

import (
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
			if got != tt.want {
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

func TestLoadAddressIgnoresUnrelatedSettings(t *testing.T) {
	cfg, err := LoadAddress(func(name string) string {
		if name == "INVEND_LOG_FORMAT" {
			return "nonsense"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("LoadAddress() = %v, want nil", err)
	}
	if cfg.Port != defaultPort {
		t.Errorf("Port = %d, want %d", cfg.Port, defaultPort)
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
