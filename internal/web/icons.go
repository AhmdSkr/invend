package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// Browsers ask for /favicon.ico at the root whatever a page links, and the web
// app manifest names its icon by a hashed URL, so both are served from fixed
// paths rather than as static files.
const (
	faviconPath  = "/favicon.ico"
	manifestPath = "/site.webmanifest"
)

// fixedPathCache is a day: a fixed path can't be cached as long as a hashed one.
const fixedPathCache = "public, max-age=86400"

func (s *staticFiles) favicon(w http.ResponseWriter, _ *http.Request) {
	f := s.files[strings.TrimPrefix(s.urls["favicon.ico"], staticPrefix)]
	writeFixed(w, f.contentType, f.body)
}

type manifestIcon struct {
	Src   string `json:"src"`
	Sizes string `json:"sizes"`
	Type  string `json:"type"`
}

func (s *staticFiles) manifest(w http.ResponseWriter, _ *http.Request) {
	// A struct of strings always marshals.
	body, _ := json.Marshal(struct {
		Name      string         `json:"name"`
		ShortName string         `json:"short_name"`
		Icons     []manifestIcon `json:"icons"`
	}{"Invend", "Invend", []manifestIcon{{s.urls["icon-192.png"], "192x192", "image/png"}}})
	writeFixed(w, "application/manifest+json", body)
}

func writeFixed(w http.ResponseWriter, contentType string, body []byte) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", fixedPathCache)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	// A failed write means the client has gone; there is nobody to tell.
	_, _ = w.Write(body)
}
