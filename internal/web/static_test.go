package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// serveStatic sends one request through the routes, with a recorder rather
// than a client: Go's client would add and undo gzip on its own.
func serveStatic(t *testing.T, target, acceptEncoding string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	rec := httptest.NewRecorder()
	newRoutes(t, nil, healthy, discard).ServeHTTP(rec, req)
	return rec
}

func embeddedFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(embeddedStatic, "static/"+name)
	if err != nil {
		t.Fatalf("read embedded %s: %v", name, err)
	}
	return b
}

func TestLoadStatic(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		fsys    fstest.MapFS
		wantErr bool
	}{
		{name: "known types load", fsys: fstest.MapFS{"a.css": {Data: []byte("a{}")}, "b.png": {Data: []byte("png")}}},
		{name: "scripts load", fsys: fstest.MapFS{"a.js": {Data: []byte("x")}}},
		{name: "text files load", fsys: fstest.MapFS{"a.txt": {Data: []byte("x")}}},
		{name: "an unknown type is refused", fsys: fstest.MapFS{"a.md": {Data: []byte("x")}}, wantErr: true},
		{name: "a directory is refused", fsys: fstest.MapFS{"sub/a.css": {Data: []byte("a{}")}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadStatic(tt.fsys)
			if (err != nil) != tt.wantErr {
				t.Errorf("loadStatic() error = %v, want error %v", err, tt.wantErr)
			}
		})
	}
}

func TestStaticURLsNameTheContent(t *testing.T) {
	t.Parallel()
	a, err := loadStatic(fstest.MapFS{"app.css": {Data: []byte("a{}")}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := loadStatic(fstest.MapFS{"app.css": {Data: []byte("b{}")}})
	if err != nil {
		t.Fatal(err)
	}
	urlA, _ := a.url("app.css")
	urlB, _ := b.url("app.css")
	if urlA == urlB {
		t.Errorf("different content got the same URL %q", urlA)
	}
	if !strings.HasPrefix(urlA, "/static/app.") || !strings.HasSuffix(urlA, ".css") {
		t.Errorf("url = %q, want /static/app.<hash>.css", urlA)
	}
	if _, err := a.url("missing.css"); err == nil {
		t.Error("url(missing.css) succeeded, want an error")
	}
}

func TestStaticServesEveryFile(t *testing.T) {
	t.Parallel()
	if len(siteStatic.urls) < 4 {
		t.Fatalf("embedded %d static files, want app.css, htmx and both logos", len(siteStatic.urls))
	}
	for name, url := range siteStatic.urls {
		t.Run(name, func(t *testing.T) {
			rec := serveStatic(t, url, "")

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if !bytes.Equal(rec.Body.Bytes(), embeddedFile(t, name)) {
				t.Error("body differs from the embedded file")
			}
			for header, want := range map[string]string{
				"Cache-Control":          "public, max-age=31536000, immutable",
				"X-Content-Type-Options": "nosniff",
				"Content-Encoding":       "",
			} {
				if got := rec.Header().Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
		})
	}
}

func TestStaticRefusesWrongNames(t *testing.T) {
	t.Parallel()
	css, err := siteStatic.url("app.css")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		target string
	}{
		{name: "the plain name", target: "/static/app.css"},
		{name: "a stale hash", target: "/static/app.000000000000.css"},
		{name: "a hash with another extension", target: strings.TrimSuffix(css, ".css") + ".png"},
		{name: "an unknown file", target: "/static/nothing.css"},
		{name: "a path below a file", target: css + "/x"},
		{name: "the directory", target: "/static/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := serveStatic(t, tt.target, "gzip"); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", tt.target, rec.Code)
			}
		})
	}
}

func TestStaticCompression(t *testing.T) {
	t.Parallel()
	css, _ := siteStatic.url("app.css")
	logo, _ := siteStatic.url("logo.png")
	tests := []struct {
		name           string
		target         string
		acceptEncoding string
		wantGzip       bool
		wantVary       bool
	}{
		{name: "css to a gzip client", target: css, acceptEncoding: "gzip, deflate, br", wantGzip: true, wantVary: true},
		{name: "css to a client without gzip", target: css, acceptEncoding: "br", wantVary: true},
		{name: "css to a client refusing gzip", target: css, acceptEncoding: "gzip;q=0, br", wantVary: true},
		{name: "css to a client naming nothing", target: css, wantVary: true},
		{name: "an image to a gzip client", target: logo, acceptEncoding: "gzip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serveStatic(t, tt.target, tt.acceptEncoding)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if gotGzip := rec.Header().Get("Content-Encoding") == "gzip"; gotGzip != tt.wantGzip {
				t.Errorf("gzipped = %v, want %v", gotGzip, tt.wantGzip)
			}
			if gotVary := rec.Header().Get("Vary") == "Accept-Encoding"; gotVary != tt.wantVary {
				t.Errorf("Vary = %q, want Accept-Encoding: %v", rec.Header().Get("Vary"), tt.wantVary)
			}
			if got, want := rec.Header().Get("Content-Length"), len(rec.Body.Bytes()); got != strconv.Itoa(want) {
				t.Errorf("Content-Length = %s, body is %d bytes", got, want)
			}
		})
	}
}

func TestStaticGzipDecodesToTheOriginal(t *testing.T) {
	t.Parallel()
	css, _ := siteStatic.url("app.css")
	rec := serveStatic(t, css, "gzip")

	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	original := embeddedFile(t, "app.css")
	if !bytes.Equal(got, original) {
		t.Errorf("decoded %d bytes differ from the original %d", len(got), len(original))
	}
	if rec.Body.Len() >= len(original) {
		t.Errorf("gzipped %d bytes is not smaller than %d", rec.Body.Len(), len(original))
	}
}

func TestAcceptsGzip(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		headers []string
		want    bool
	}{
		{name: "none", want: false},
		{name: "gzip", headers: []string{"gzip"}, want: true},
		{name: "among others", headers: []string{"deflate, GZIP , br"}, want: true},
		{name: "with a quality", headers: []string{"gzip;q=0.5"}, want: true},
		{name: "refused", headers: []string{"gzip; q=0"}, want: false},
		{name: "refused with decimals", headers: []string{"gzip;q=0.000"}, want: false},
		{name: "in a second header", headers: []string{"br", "gzip"}, want: true},
		{name: "a lookalike", headers: []string{"x-gzip2"}, want: false},
		{name: "a wildcard", headers: []string{"*"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := acceptsGzip(tt.headers); got != tt.want {
				t.Errorf("acceptsGzip(%q) = %v, want %v", tt.headers, got, tt.want)
			}
		})
	}
}

// htmxSHA256 is the SHA-256 of htmx 2.0.4's htmx.min.js as published, so a
// changed or corrupted copy fails here rather than in a browser.
const htmxSHA256 = "e209dda5c8235479f3166defc7750e1dbcd5a5c1808b7792fc2e6733768fb447"

// Every script is served under a hashed name as JavaScript, so a browser
// told not to sniff types still runs it.
func TestScriptsAreServedHashedAsJavaScript(t *testing.T) {
	t.Parallel()
	hashed := regexp.MustCompile(`^/static/[a-z.-]+\.[0-9a-f]{12}\.js$`)
	for name, url := range siteStatic.urls {
		if !strings.HasSuffix(name, ".js") {
			continue
		}
		t.Run(name, func(t *testing.T) {
			if !hashed.MatchString(url) {
				t.Errorf("url = %q, want /static/<name>.<hash>.js", url)
			}
			rec := serveStatic(t, url, "")
			if got := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || got != "text/javascript; charset=utf-8" {
				t.Errorf("got %d as %q, want 200 as text/javascript; charset=utf-8", rec.Code, got)
			}
		})
	}
	for _, name := range []string{"local-time.js", "copy-key.js", "dialog-commands.js", "toast-close.js", "file-limit.js", "combobox.js", "tags-input.js", "item-form.js", "feed.js", "receipt-print.js", "cart.js", "zxing.min.js", "time-zone.js", "chart.umd.min.js", "filter-focus.js"} {
		if _, ok := siteStatic.urls[name]; !ok {
			t.Errorf("%s is not served", name)
		}
	}
}

func TestHTMXIsServedHashed(t *testing.T) {
	t.Parallel()
	url, err := siteStatic.url("htmx.min.js")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^/static/htmx\.min\.[0-9a-f]{12}\.js$`).MatchString(url) {
		t.Errorf("url = %q, want /static/htmx.min.<hash>.js", url)
	}
	rec := serveStatic(t, url, "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	sum := sha256.Sum256(rec.Body.Bytes())
	if got := hex.EncodeToString(sum[:]); got != htmxSHA256 {
		t.Errorf("served htmx has SHA-256 %s, want %s", got, htmxSHA256)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/javascript; charset=utf-8", got)
	}
	if !strings.Contains(rec.Body.String(), `version:"2.0.4"`) {
		t.Error("served htmx is not version 2.0.4")
	}
}

// The ZXing barcode reader is @zxing/library 0.21.3's umd/index.min.js as
// published on npm, unchanged, and its licence file is the LICENSE of that
// package (Apache 2.0, with the jai-imageio notice), unchanged. A changed or
// corrupted copy fails here rather than in a browser.
const (
	zxingSHA256        = "d7cc8f69dd70bdcf3ac00c9ae572bf2acb9f4132ba379c72df842e4db918652d"
	zxingLicenseSHA256 = "849b3ff4527ff587eecc78736b5685bbba7a44b071f3b944da914e832292f6c0"
)

func TestZXingAndItsLicenceAreServedUnchanged(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		file        string
		pattern     string
		contentType string
		sum         string
	}{
		{name: "the reader", file: "zxing.min.js", pattern: `^/static/zxing\.min\.[0-9a-f]{12}\.js$`, contentType: "text/javascript; charset=utf-8", sum: zxingSHA256},
		{name: "its licence", file: "zxing-license.txt", pattern: `^/static/zxing-license\.[0-9a-f]{12}\.txt$`, contentType: "text/plain; charset=utf-8", sum: zxingLicenseSHA256},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, err := siteStatic.url(tt.file)
			if err != nil {
				t.Fatal(err)
			}
			if !regexp.MustCompile(tt.pattern).MatchString(url) {
				t.Errorf("url = %q, want it to match %s", url, tt.pattern)
			}
			rec := serveStatic(t, url, "")

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			sum := sha256.Sum256(rec.Body.Bytes())
			if got := hex.EncodeToString(sum[:]); got != tt.sum {
				t.Errorf("served %s has SHA-256 %s, want %s", tt.file, got, tt.sum)
			}
			if got := rec.Header().Get("Content-Type"); got != tt.contentType {
				t.Errorf("Content-Type = %q, want %q", got, tt.contentType)
			}
		})
	}
}

// The chart library is chart.js 4.6.3's dist/chart.umd.min.js as published on
// npm, unchanged. @kurkle/color 0.6.6 is bundled inside it. Each licence file
// is the licence of its package (MIT), unchanged.
const (
	chartjsSHA256            = "aa7281a46b2bee72d57d87f710ff7d4e085b6c44681b0eb79556dd2513c96ea8"
	chartjsLicenseSHA256     = "41a84aa2caba645f966a18d9c2056b73e6d3a81d80bc0046bc0011a2634d4cce"
	kurkleColorLicenseSHA256 = "89ba0032731489153d552db918b727feb05128cf9eca20092875a9ad14147671"
)

func TestChartJSAndItsLicencesAreServedUnchanged(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		file        string
		pattern     string
		contentType string
		sum         string
	}{
		{name: "the library", file: "chart.umd.min.js", pattern: `^/static/chart\.umd\.min\.[0-9a-f]{12}\.js$`, contentType: "text/javascript; charset=utf-8", sum: chartjsSHA256},
		{name: "its licence", file: "chartjs-license.txt", pattern: `^/static/chartjs-license\.[0-9a-f]{12}\.txt$`, contentType: "text/plain; charset=utf-8", sum: chartjsLicenseSHA256},
		{name: "the bundled colour library's licence", file: "kurkle-color-license.txt", pattern: `^/static/kurkle-color-license\.[0-9a-f]{12}\.txt$`, contentType: "text/plain; charset=utf-8", sum: kurkleColorLicenseSHA256},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, err := siteStatic.url(tt.file)
			if err != nil {
				t.Fatal(err)
			}
			if !regexp.MustCompile(tt.pattern).MatchString(url) {
				t.Errorf("url = %q, want it to match %s", url, tt.pattern)
			}
			rec := serveStatic(t, url, "")

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			sum := sha256.Sum256(rec.Body.Bytes())
			if got := hex.EncodeToString(sum[:]); got != tt.sum {
				t.Errorf("served %s has SHA-256 %s, want %s", tt.file, got, tt.sum)
			}
			if got := rec.Header().Get("Content-Type"); got != tt.contentType {
				t.Errorf("Content-Type = %q, want %q", got, tt.contentType)
			}
		})
	}
}

func TestTextFilesAreCompressed(t *testing.T) {
	t.Parallel()
	url, err := siteStatic.url("zxing-license.txt")
	if err != nil {
		t.Fatal(err)
	}
	rec := serveStatic(t, url, "gzip")

	if rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("Content-Encoding = %q, Vary = %q, want gzip and Accept-Encoding", rec.Header().Get("Content-Encoding"), rec.Header().Get("Vary"))
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !bytes.Equal(got, embeddedFile(t, "zxing-license.txt")) {
		t.Error("decoded licence differs from the embedded file")
	}
}

// Local times use the 0–23 hour cycle: hour12:false lets some engines pick
// 1–24 and show a few minutes past midnight as 24:05.
func TestLocalTimeUsesTheZeroBasedClock(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "local-time.js"))
	if !strings.Contains(js, `hourCycle: "h23"`) {
		t.Error(`local-time.js does not format with hourCycle "h23"`)
	}
	if strings.Contains(js, "hour12") {
		t.Error("local-time.js still sets hour12")
	}
}

// With script, a message's close control is a real button rather than the
// checkbox that works without it, and closing it keeps focus on the page.
func TestToastCloseIsAButton(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "toast-close.js"))
	for _, want := range []string{
		`document.createElement("button")`, `button.type = "button"`, `label.replaceWith(button)`,
		`button.addEventListener("click", close)`, `toast.hidden = true`, `.focus(`, `document.querySelector("main")`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("toast-close.js is missing %s", want)
		}
	}
}

// The item form's scripts only change how its fields are used: each writes
// what was picked or typed back into the fields the form sends without
// script, and builds its markup from the page's templates, never from HTML
// strings. combobox.js also searches the items list's category filter, whose
// pick fires the select's own change event.
func TestTheItemFormScriptsSendThePlainFields(t *testing.T) {
	t.Parallel()
	for name, wants := range map[string][]string{
		"combobox.js": {
			`select.value = o.value`, `fresh.value = o.value`, `fresh.value = ""`, `template[data-option]`, `addEventListener("submit", commitTyped)`,
			`getAttribute("data-picker") === "filter"`, `select.dispatchEvent(new Event("change", { bubbles: true }))`,
		},
		"tags-input.js": {`line.value = tags.join(", ")`, `line.type = "hidden"`, `template[data-tag-chip]`, `addEventListener("submit", commit)`},
		"item-form.js":  {`form.requestSubmit(`, `e.preventDefault()`, `reader.readAsDataURL(file)`, `input.files = chosen.files`},
	} {
		t.Run(name, func(t *testing.T) {
			js := string(embeddedFile(t, name))
			for _, want := range wants {
				if !strings.Contains(js, want) {
					t.Errorf("%s is missing %s", name, want)
				}
			}
			for _, banned := range []string{"innerHTML", "insertAdjacentHTML", "className", ".style", "fetch(", "XMLHttpRequest", "createObjectURL"} {
				if strings.Contains(js, banned) {
					t.Errorf("%s uses %s", name, banned)
				}
			}
		})
	}
}

func TestDialogCommandsScriptClosesDropdownMenusAfterAButtonPress(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "dialog-commands.js"))
	for _, want := range []string{`details.dropdown[open]`, `removeAttribute("open")`, `setTimeout(`} {
		if !strings.Contains(js, want) {
			t.Errorf("dialog-commands.js lacks %q", want)
		}
	}
}
