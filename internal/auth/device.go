package auth

import "strings"

// uaScanLimit bounds how much of a User-Agent is searched. Real ones are a
// few hundred bytes; the rest of a longer one is noise or abuse.
const uaScanLimit = 512

type uaMatch struct{ marker, name string }

// Order matters: Edge, Opera and Samsung Internet also claim Chrome, and
// Chrome claims Safari.
var browsers = []uaMatch{
	{"Edg", "Edge"},
	{"OPR/", "Opera"},
	{"SamsungBrowser/", "Samsung Internet"},
	{"Firefox/", "Firefox"},
	{"FxiOS/", "Firefox"},
	{"CriOS/", "Chrome"},
	{"Chrome/", "Chrome"},
	{"Safari/", "Safari"},
}

// Android claims Linux, and iOS claims Mac OS X.
var systems = []uaMatch{
	{"Android", "Android"},
	{"iPhone", "iOS"},
	{"iPad", "iPadOS"},
	{"CrOS", "ChromeOS"},
	{"Windows", "Windows"},
	{"Mac OS X", "macOS"},
	{"Linux", "Linux"},
}

// DeviceName names a device coarsely from its User-Agent, such as "Firefox on
// Android", so a person can tell their sessions apart. The result is built
// from fixed names, so it is short and safe to show.
func DeviceName(userAgent string) string {
	if len(userAgent) > uaScanLimit {
		userAgent = userAgent[:uaScanLimit]
	}
	browser, system := firstMatch(userAgent, browsers), firstMatch(userAgent, systems)
	switch {
	case browser != "" && system != "":
		return browser + " on " + system
	case browser != "":
		return browser
	case system != "":
		return "Unknown browser on " + system
	}
	return "Unknown device"
}

func firstMatch(ua string, table []uaMatch) string {
	for _, m := range table {
		if strings.Contains(ua, m.marker) {
			return m.name
		}
	}
	return ""
}
