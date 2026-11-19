package api

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

var (
	pngImage  = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	jpegImage = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00")
	webpImage = []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")
)

// paddedPNG is a PNG signature padded with zeros to n bytes.
func paddedPNG(n int) []byte {
	b := make([]byte, n)
	copy(b, pngImage)
	return b
}

func imagePath(id int64) string {
	return itemPath(id) + "/image"
}

// sendImage sends body as an image declared as PNG, with ifMatch as If-Match
// unless it is empty.
func (f *fixture) sendImage(method, target, secret string, body io.Reader, ifMatch string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, body)
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("Content-Type", "image/png")
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	return f.serve(r)
}

// countingReader counts the bytes read from it.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestGetItemImageServesTheStoredBytes(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	if _, err := f.items.SetImage(t.Context(), f.actor(), it.ID, pngImage, 1); err != nil {
		t.Fatal(err)
	}

	rec := f.get(imagePath(it.ID), secret)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), pngImage) {
		t.Fatalf("status = %d, body %q; want 200 and the image", rec.Code, rec.Body)
	}
	for name, want := range map[string]string{
		"Content-Type":           "image/png",
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "private, no-cache",
		"ETag":                   `"2"`,
	} {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestGetItemImageAnswers304WhenIfNoneMatchNamesTheETag(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	if _, err := f.items.SetImage(t.Context(), f.actor(), it.ID, pngImage, 1); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		ifNoneMatch string
		want        int
	}{
		{"the ETag", `"2"`, http.StatusNotModified},
		{"any", "*", http.StatusNotModified},
		{"a list holding it", `"1", "2"`, http.StatusNotModified},
		{"its weak form", `W/"2"`, http.StatusNotModified},
		{"an older ETag", `"1"`, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, imagePath(it.ID), nil)
			r.Header.Set("Authorization", "Bearer "+secret)
			r.Header.Set("If-None-Match", tt.ifNoneMatch)
			rec := f.serve(r)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
			if got := rec.Header().Get("ETag"); got != `"2"` {
				t.Errorf("ETag = %q, want %q", got, `"2"`)
			}
			if tt.want == http.StatusNotModified && rec.Body.Len() != 0 {
				t.Errorf("body = %q, want none", rec.Body)
			}
		})
	}
}

func TestGetItemImageAnswers404WithoutOne(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	readProblem(t, f.get(imagePath(it.ID), secret), http.StatusNotFound)
	readProblem(t, f.get(imagePath(999), secret), http.StatusNotFound)
	readProblem(t, f.get("/api/v1/items/abc/image", secret), http.StatusNotFound)
}

func TestPutItemImageStoresPNGJPEGAndWebP(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	tests := []struct {
		name string
		body []byte
		want string
	}{
		{"a PNG", pngImage, "image/png"},
		{"a JPEG sent as PNG", jpegImage, "image/jpeg"},
		{"a WebP sent as PNG", webpImage, "image/webp"},
	}
	version := it.Version
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.sendImage(http.MethodPut, imagePath(it.ID), secret, bytes.NewReader(tt.body), etag(version))
			if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
				t.Fatalf("status = %d, body %q; want 204 and none", rec.Code, rec.Body)
			}
			version++
			if got := rec.Header().Get("ETag"); got != etag(version) {
				t.Errorf("ETag = %q, want %q", got, etag(version))
			}
			img, err := f.items.Image(t.Context(), it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if img.Type != tt.want || !bytes.Equal(img.Bytes, tt.body) {
				t.Errorf("stored %s %q, want %s %q", img.Type, img.Bytes, tt.want, tt.body)
			}
		})
	}
}

func TestPutItemImageRefusesWhatIsNotAnAllowedImage(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	for name, body := range map[string][]byte{
		"a GIF":         []byte("GIF89a\x01\x00\x01\x00"),
		"an SVG":        []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		"an empty body": nil,
	} {
		t.Run(name, func(t *testing.T) {
			readProblem(t, f.sendImage(http.MethodPut, imagePath(it.ID), secret, bytes.NewReader(body), `"1"`),
				http.StatusUnsupportedMediaType)
		})
	}
	if cur, err := f.items.Get(t.Context(), it.ID); err != nil || cur.Version != 1 || cur.HasImage {
		t.Errorf("item = %+v, %v; want it unchanged", cur, err)
	}
}

func TestPutItemImageTakesAtMost512000Bytes(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	rec := f.sendImage(http.MethodPut, imagePath(it.ID), secret, bytes.NewReader(paddedPNG(512000)), `"1"`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("512,000 bytes: status = %d, want 204 (body %q)", rec.Code, rec.Body)
	}
	readProblem(t, f.sendImage(http.MethodPut, imagePath(it.ID), secret, bytes.NewReader(paddedPNG(512001)), `"2"`),
		http.StatusRequestEntityTooLarge)

	body := &countingReader{r: bytes.NewReader(paddedPNG(900000))}
	readProblem(t, f.sendImage(http.MethodPut, imagePath(it.ID), secret, body, `"2"`), http.StatusRequestEntityTooLarge)
	if body.n > catalog.MaxImageBytes+1 {
		t.Errorf("read %d bytes of a body too large, want at most %d", body.n, catalog.MaxImageBytes+1)
	}
}

func TestItemImageWritesNeedTheOneCurrentETag(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	if _, err := f.items.SetImage(t.Context(), f.actor(), it.ID, pngImage, 1); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		ifMatch []string
		want    int
	}{
		{"missing", nil, http.StatusPreconditionRequired},
		{"any", []string{"*"}, http.StatusPreconditionRequired},
		{"a list", []string{`"2", "1"`}, http.StatusPreconditionRequired},
		{"stale", []string{`"1"`}, http.StatusPreconditionFailed},
		{"weak", []string{`W/"2"`}, http.StatusPreconditionFailed},
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		for _, tt := range tests {
			t.Run(method+" "+tt.name, func(t *testing.T) {
				r := httptest.NewRequest(method, imagePath(it.ID), bytes.NewReader(jpegImage))
				r.Header.Set("Authorization", "Bearer "+secret)
				for _, v := range tt.ifMatch {
					r.Header.Add("If-Match", v)
				}
				readProblem(t, f.serve(r), tt.want)
			})
		}
	}
	if img, err := f.items.Image(t.Context(), it.ID); err != nil || img.Version != 2 || img.Type != "image/png" {
		t.Errorf("image = %s at version %d, %v; want the PNG unchanged", img.Type, img.Version, err)
	}
}

func TestItemImageOfAnArchivedItemCannotChange(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	if _, err := f.items.SetImage(t.Context(), f.actor(), it.ID, pngImage, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.Archive(t.Context(), f.actor(), it.ID); err != nil {
		t.Fatal(err)
	}

	readProblem(t, f.sendImage(http.MethodPut, imagePath(it.ID), secret, bytes.NewReader(jpegImage), `"3"`),
		http.StatusConflict)
	readProblem(t, f.sendImage(http.MethodDelete, imagePath(it.ID), secret, nil, `"3"`), http.StatusConflict)
}

func TestDeleteItemImageRemovesIt(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	if _, err := f.items.SetImage(t.Context(), f.actor(), it.ID, pngImage, 1); err != nil {
		t.Fatal(err)
	}

	rec := f.sendImage(http.MethodDelete, imagePath(it.ID), secret, nil, `"2"`)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("status = %d, body %q; want 204 and none", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("ETag"); got != `"3"` {
		t.Errorf("ETag = %q, want %q", got, `"3"`)
	}
	readProblem(t, f.get(imagePath(it.ID), secret), http.StatusNotFound)
	readProblem(t, f.sendImage(http.MethodDelete, imagePath(it.ID), secret, nil, `"3"`), http.StatusNotFound)
	readProblem(t, f.sendImage(http.MethodDelete, imagePath(999), secret, nil, `"1"`), http.StatusNotFound)
}

func TestPutItemImageAnswersTheFirstCheckThatFails(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	gif := []byte("GIF89a\x01\x00\x01\x00")

	tests := []struct {
		name    string
		target  string
		body    []byte
		ifMatch string
		want    int
	}{
		{"no If-Match before a body too large", imagePath(999), paddedPNG(512001), "", http.StatusPreconditionRequired},
		{"a body too large before a missing item", imagePath(999), paddedPNG(512001), `"1"`, http.StatusRequestEntityTooLarge},
		{"a wrong type before a missing item", imagePath(999), gif, `"1"`, http.StatusUnsupportedMediaType},
		{"a missing item", imagePath(999), pngImage, `"1"`, http.StatusNotFound},
		{"an id that isn't one", "/api/v1/items/abc/image", pngImage, `"1"`, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, f.sendImage(http.MethodPut, tt.target, secret, bytes.NewReader(tt.body), tt.ifMatch), tt.want)
		})
	}
}

func TestGetImageServesAnyStoredImage(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	withPNG, err := f.items.SetImage(t.Context(), f.actor(), it.ID, pngImage, it.Version)
	if err != nil {
		t.Fatal(err)
	}
	pngID := *withPNG.ImageID
	// The item moves on to another image; the first stays reachable.
	if _, err := f.items.SetImage(t.Context(), f.actor(), it.ID, jpegImage, withPNG.Version); err != nil {
		t.Fatal(err)
	}
	target := "/api/v1/images/" + strconv.FormatInt(pngID, 10)
	tag := `"` + strconv.FormatInt(pngID, 10) + `"`

	rec := f.get(target, secret)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), pngImage) {
		t.Fatalf("status = %d, body %q; want 200 and the replaced image", rec.Code, rec.Body)
	}
	for name, want := range map[string]string{
		"Content-Type":           "image/png",
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "private, no-cache",
		"ETag":                   tag,
	} {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	tests := []struct {
		name        string
		target      string
		secret      string
		ifNoneMatch string
		want        int
	}{
		{"its ETag", target, secret, tag, http.StatusNotModified},
		{"another image's ETag", target, secret, `"999"`, http.StatusOK},
		{"an unknown image", "/api/v1/images/999", secret, "", http.StatusNotFound},
		{"not a number", "/api/v1/images/abc", secret, "", http.StatusNotFound},
		{"no token", target, "", "", http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if tt.secret != "" {
				r.Header.Set("Authorization", "Bearer "+tt.secret)
			}
			if tt.ifNoneMatch != "" {
				r.Header.Set("If-None-Match", tt.ifNoneMatch)
			}
			if got := f.serve(r); got.Code != tt.want {
				t.Errorf("status = %d, want %d", got.Code, tt.want)
			}
		})
	}
}
