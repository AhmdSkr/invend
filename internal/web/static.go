package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
)

//go:embed static
var embeddedStatic embed.FS

// staticPrefix is where static files are served. The URL of each names its
// content hash, so a file can be cached for a year and a changed one is a new
// URL that no cache has seen.
const staticPrefix = "/static/"

// staticTypes lists the file types that may be served. Anything else in the
// static directory fails the load, so nothing ships with a guessed type.
var staticTypes = map[string]struct {
	contentType string
	compress    bool
}{
	".css": {"text/css; charset=utf-8", true},
	".js":  {"text/javascript; charset=utf-8", true},
	".txt": {"text/plain; charset=utf-8", true},
	".png": {"image/png", false}, // already compressed
	".ico": {"image/x-icon", false},
}

type staticFile struct {
	contentType string
	body        []byte
	gzipped     []byte // nil when the type is not compressed
}

// staticFiles serves the embedded static files under their hashed names.
type staticFiles struct {
	urls  map[string]string      // file name to hashed URL
	files map[string]*staticFile // hashed name to file
}

// loadStatic reads every file in fsys and compresses the text ones once, so
// no request pays for compression.
func loadStatic(fsys fs.FS) (*staticFiles, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("static files: %w", err)
	}
	s := &staticFiles{urls: map[string]string{}, files: map[string]*staticFile{}}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			return nil, fmt.Errorf("static files: %s is a directory; only files are served", name)
		}
		ext := path.Ext(name)
		kind, ok := staticTypes[ext]
		if !ok {
			return nil, fmt.Errorf("static files: %s has no known content type", name)
		}
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("static files: %w", err)
		}
		f := &staticFile{contentType: kind.contentType, body: body}
		if kind.compress {
			if f.gzipped, err = gzipBytes(body); err != nil {
				return nil, fmt.Errorf("static files: compress %s: %w", name, err)
			}
		}
		sum := sha256.Sum256(body)
		hashed := strings.TrimSuffix(name, ext) + "." + hex.EncodeToString(sum[:6]) + ext
		s.urls[name] = staticPrefix + hashed
		s.files[hashed] = f
	}
	return s, nil
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// url gives the hashed URL of a static file. An unknown name is an error, so
// a template naming a missing file fails to render instead of linking nowhere.
func (s *staticFiles) url(name string) (string, error) {
	u, ok := s.urls[name]
	if !ok {
		return "", fmt.Errorf("no static file %q", name)
	}
	return u, nil
}

// ServeHTTP serves a file by its hashed name. A stale hash is a 404 rather
// than the current file: a year-long cache must never hold one URL's old
// content under a new meaning.
func (s *staticFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f, ok := s.files[strings.TrimPrefix(r.URL.Path, staticPrefix)]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.contentType)
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("X-Content-Type-Options", "nosniff")
	body := f.body
	if f.gzipped != nil {
		// Set on both encodings, so a shared cache never hands the gzipped
		// copy to a client that cannot read it.
		h.Set("Vary", "Accept-Encoding")
		if acceptsGzip(r.Header.Values("Accept-Encoding")) {
			h.Set("Content-Encoding", "gzip")
			body = f.gzipped
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	// A failed write means the client has gone; there is nobody to tell.
	_, _ = w.Write(body)
}

// acceptsGzip reports whether an Accept-Encoding header allows gzip: named
// with a quality above zero. "*" is not honoured; browsers name gzip.
func acceptsGzip(headers []string) bool {
	for _, header := range headers {
		for coding := range strings.SplitSeq(header, ",") {
			name, params, _ := strings.Cut(coding, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
				continue
			}
			return quality(params) > 0
		}
	}
	return false
}

// quality reads the q parameter of one coding; a missing or unreadable q
// counts as 1, the default.
func quality(params string) float64 {
	for p := range strings.SplitSeq(params, ";") {
		key, value, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(key, "q") {
			if q, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
				return q
			}
		}
	}
	return 1
}
