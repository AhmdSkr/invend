// Package config reads the server's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// The log formats INVEND_LOG_FORMAT accepts.
const (
	LogFormatText = "text"
	LogFormatJSON = "json"
)

// The server listens on loopback unless told otherwise, so that starting it
// never exposes it to the network by accident.
const (
	defaultHost = "127.0.0.1"
	defaultPort = 8080
)

// defaultDBPath is relative so that a server started by hand keeps its data
// beside where it was started, rather than somewhere it has to be told about.
const defaultDBPath = "invend.db"

// Config is everything the server reads from the environment.
type Config struct {
	Host      string
	Port      int
	LogFormat string
	DBPath    string

	// TrustedProxies are the peers whose X-Forwarded-For is believed. Empty by
	// default, because a header anyone can send must not pick the client.
	TrustedProxies []netip.Prefix
}

// Load reads and validates the environment. Every variable is optional, so
// Invend starts with no setup at all. A value that is set but wrong is an
// error naming the variable: guessing a replacement would leave the server
// running differently from what the operator asked for.
//
// It takes getenv rather than reading the process environment so the rules
// can be tested without touching global state.
func Load(getenv func(string) string) (Config, error) {
	cfg, err := LoadAddress(getenv)
	if err != nil {
		return Config{}, err
	}

	switch raw := getenv("INVEND_LOG_FORMAT"); raw {
	case "":
	case LogFormatText, LogFormatJSON:
		cfg.LogFormat = raw
	default:
		return Config{}, fmt.Errorf("INVEND_LOG_FORMAT must be %s or %s, got %q", LogFormatText, LogFormatJSON, raw)
	}

	cfg.DBPath = LoadDBPath(getenv)

	if raw := getenv("INVEND_TRUSTED_PROXIES"); raw != "" {
		if cfg.TrustedProxies, err = parseTrustedProxies(raw); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

// parseTrustedProxies reads a comma-separated list of addresses and CIDR
// prefixes. An empty entry is an error rather than skipped, like any other
// value that isn't what was asked for.
func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for entry := range strings.SplitSeq(raw, ",") {
		prefix, err := parseProxy(strings.TrimSpace(entry))
		if err != nil {
			return nil, fmt.Errorf("INVEND_TRUSTED_PROXIES %w, got %q", err, entry)
		}
		prefixes = append(prefixes, prefix)
	}
	return prefixes, nil
}

var (
	errNotProxy    = errors.New("must be comma-separated IP addresses or CIDR prefixes")
	errShortMapped = errors.New("must not hold an IPv4-mapped prefix shorter than /96")
)

// parseProxy trusts a lone address as itself. Mapped IPv4, as an address or a
// prefix, is unmapped because clients are compared unmapped. A mapped prefix
// shorter than /96 reaches past the IPv4 range, so it has no IPv4 form and is
// refused. A zone is refused: it never matches a prefix.
func parseProxy(entry string) (netip.Prefix, error) {
	if strings.Contains(entry, "/") {
		prefix, err := netip.ParsePrefix(entry)
		switch {
		case err != nil:
			return netip.Prefix{}, errNotProxy
		case !prefix.Addr().Is4In6():
			return prefix.Masked(), nil
		case prefix.Bits() < 96:
			return netip.Prefix{}, errShortMapped
		}
		return netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96).Masked(), nil
	}
	addr, err := netip.ParseAddr(entry)
	if err != nil || addr.Zone() != "" {
		return netip.Prefix{}, errNotProxy
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// LoadAddress reads only where the server listens, for callers that need
// nothing else: a health check must not fail over an unrelated setting.
func LoadAddress(getenv func(string) string) (Config, error) {
	cfg := Config{Host: defaultHost, Port: defaultPort, LogFormat: LogFormatText}

	if raw := getenv("INVEND_HOST"); raw != "" {
		if net.ParseIP(raw) == nil {
			return Config{}, fmt.Errorf("INVEND_HOST must be an IP address, got %q", raw)
		}
		cfg.Host = raw
	}

	if raw := getenv("INVEND_PORT"); raw != "" {
		port, err := strconv.ParseUint(raw, 10, 16)
		if err != nil || port == 0 {
			return Config{}, fmt.Errorf("INVEND_PORT must be a port number between 1 and 65535, got %q", raw)
		}
		cfg.Port = int(port)
	}

	return cfg, nil
}

// LoadDBPath reads only where the database lives, for backup and restore: they
// must not fail over a setting the server needs and they do not.
func LoadDBPath(getenv func(string) string) string {
	if raw := getenv("INVEND_DB_PATH"); raw != "" {
		return raw
	}
	return defaultDBPath
}
