package web

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"testing"
)

func TestFaviconIsServedAtTheRoot(t *testing.T) {
	t.Parallel()
	rec := serveStatic(t, "/favicon.ico", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/x-icon" {
		t.Errorf("Content-Type = %q, want image/x-icon", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), embeddedFile(t, "favicon.ico")) {
		t.Error("body differs from the embedded file")
	}
}

func TestManifestNamesAServedIcon(t *testing.T) {
	t.Parallel()
	rec := serveStatic(t, "/site.webmanifest", "")

	if got := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || got != "application/manifest+json" {
		t.Fatalf("got %d as %q, want 200 as application/manifest+json", rec.Code, got)
	}
	var m struct{ Icons []manifestIcon }
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || len(m.Icons) != 1 {
		t.Fatalf("manifest %q: %v, want one icon", rec.Body, err)
	}
	if got := serveStatic(t, m.Icons[0].Src, "").Code; got != http.StatusOK {
		t.Errorf("GET %s = %d, want 200", m.Icons[0].Src, got)
	}
}

// A browser stretches an icon that isn't square.
func TestIconsAreSquare(t *testing.T) {
	t.Parallel()
	for name, size := range map[string]int{"apple-touch-icon.png": 180, "icon-192.png": 192} {
		c, err := png.DecodeConfig(bytes.NewReader(embeddedFile(t, name)))
		if err != nil || c.Width != size || c.Height != size {
			t.Errorf("%s is %dx%d (%v), want %dx%d", name, c.Width, c.Height, err, size, size)
		}
	}
}
