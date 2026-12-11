package web

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
)

var (
	pngImage = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	gifImage = []byte("GIF89a\x01\x00\x01\x00")
)

// postImage uploads data as the image of item id, carrying version, as the
// item page's form sends it.
func (s *testSite) postImage(t *testing.T, id, version int64, data []byte, token string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("version", strconv.FormatInt(version, 10)); err != nil {
		t.Fatal(err)
	}
	if data != nil {
		fw, err := mw.CreateFormFile("image", "picture.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, itemPath(id)+"/image", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

// removeImage posts the remove form of item id, carrying version.
func (s *testSite) removeImage(t *testing.T, id, version int64, token string) *httptest.ResponseRecorder {
	t.Helper()
	return s.do(t, http.MethodPost, itemPath(id)+"/image/remove", url.Values{"version": {strconv.FormatInt(version, 10)}}, token)
}

// storedItem reads item id straight from the catalog.
func (s *testSite) storedItem(t *testing.T, id int64) catalog.Item {
	t.Helper()
	item, err := s.items.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestUploadingAnItemImage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	clerk := s.signInClerk(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})

	wantRedirect(t, s.postImage(t, item.ID, item.Version, pngImage, clerk), itemPath(item.ID))
	got := s.storedItem(t, item.ID)
	if !got.HasImage || got.Version != item.Version+1 {
		t.Fatalf("after upload: has image %v at version %d, want an image at %d", got.HasImage, got.Version, item.Version+1)
	}
	body := s.do(t, http.MethodGet, itemPath(item.ID), nil, clerk).Body.String()
	if !strings.Contains(body, `<img src="`+itemPath(item.ID)+`/image"`) || !strings.Contains(body, `name="version" value="`+strconv.FormatInt(got.Version, 10)+`"`) {
		t.Error("the item page does not show the image with the new version in its forms")
	}

	tests := []struct {
		name    string
		version int64
		data    []byte
		message string
	}{
		{name: "a GIF", version: got.Version, data: gifImage, message: itemImageType},
		{name: "an empty file", version: got.Version, data: []byte{}, message: itemImageType},
		{name: "no file", version: got.Version, data: nil, message: itemNoImageFile},
		{name: "a file too large", version: got.Version, data: append(bytes.Clone(pngImage), make([]byte, catalog.MaxImageBytes)...), message: itemImageTooLarge},
		{name: "a body over the site's limit", version: got.Version, data: make([]byte, maxBodyBytes+1), message: itemImageTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s.wantItemRefused(t, s.postImage(t, item.ID, tt.version, tt.data, clerk), clerk, item.ID, tt.message)
			if after := s.storedItem(t, item.ID); after.Version != got.Version {
				t.Error("a refused upload changed the item")
			}
		})
	}
	t.Run("a version no page sent", func(t *testing.T) {
		if rec := s.postImage(t, item.ID, 0, pngImage, clerk); rec.Code != http.StatusBadRequest {
			t.Errorf("got %d, want 400", rec.Code)
		}
	})
}

func TestAStaleImageChangeShowsTheItemAsItIsNow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	// Someone else adds an image after this page was read at item.Version.
	now, err := s.items.SetImage(t.Context(), s.actor(t), item.ID, pngImage, item.Version)
	if err != nil {
		t.Fatal(err)
	}

	for name, send := range map[string]func() *httptest.ResponseRecorder{
		"upload": func() *httptest.ResponseRecorder { return s.postImage(t, item.ID, item.Version, pngImage, root) },
		"remove": func() *httptest.ResponseRecorder { return s.removeImage(t, item.ID, item.Version, root) },
	} {
		t.Run(name, func(t *testing.T) {
			body := s.wantItemRefused(t, send(), root, item.ID, itemStale)
			if !strings.Contains(body, `name="version" value="`+strconv.FormatInt(now.Version, 10)+`"`) || !strings.Contains(body, ">Replace image<") {
				t.Error("the page does not show the item as it is now")
			}
		})
	}
	if got := s.storedItem(t, item.ID); got.Version != now.Version || !got.HasImage {
		t.Error("a stale change changed the item")
	}
}

func TestRemovingAnItemImage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	item, err := s.items.SetImage(t.Context(), s.actor(t), item.ID, pngImage, item.Version)
	if err != nil {
		t.Fatal(err)
	}

	wantRedirect(t, s.removeImage(t, item.ID, item.Version, root), itemPath(item.ID))
	got := s.storedItem(t, item.ID)
	if got.HasImage {
		t.Fatal("the image was not removed")
	}
	s.wantItemRefused(t, s.removeImage(t, item.ID, got.Version, root), root, item.ID, itemNoImage)

	t.Run("an archived item", func(t *testing.T) {
		archived, err := s.items.Archive(t.Context(), s.actor(t), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		s.wantItemRefused(t, s.postImage(t, item.ID, archived.Version, pngImage, root), root, item.ID, itemImageArchived)
		body := s.do(t, http.MethodGet, itemPath(item.ID), nil, root).Body.String()
		if strings.Contains(body, `action="`+itemPath(item.ID)+`/image"`) {
			t.Error("an archived item's page offers to change its image")
		}
	})
}

func TestImageChangesAreConfirmedInADialog(t *testing.T) {
	t.Parallel()
	body := renderPage(t, itemPage{viewer: viewer{Username: "clerk"}, Item: catalog.Item{
		ID: 7, SKU: "LMP", Name: "Desk lamp", Tags: []string{}, HasImage: true, Version: 4, CreatedAt: signedIn, UpdatedAt: signedIn,
	}}).Body.String()
	wantConfirmDialog(t, body, confirmDialog{
		id: "confirm-remove-image", trigger: "Remove", title: "Remove image",
		says: "The image of Desk lamp is removed.", action: "/items/7/image/remove", confirm: "btn-error",
	})
	if !strings.Contains(body, `<form method="post" action="/items/7/image/remove"><input type="hidden" name="version" value="4">`) {
		t.Error("the remove form does not carry the version")
	}
}

func TestTheItemImageIsServedToSignedInUsers(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	clerk := s.signInClerk(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	bare := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	item, err := s.items.SetImage(t.Context(), s.actor(t), item.ID, pngImage, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	target := itemPath(item.ID) + "/image"
	tag := `"` + strconv.FormatInt(item.Version, 10) + `"`

	rec := s.do(t, http.MethodGet, target, nil, clerk)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), pngImage) {
		t.Fatalf("got %d with %d bytes, want 200 with the image", rec.Code, rec.Body.Len())
	}
	for header, want := range map[string]string{
		"Content-Type":           "image/png",
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "private, no-cache",
		"ETag":                   tag,
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}

	for _, match := range []string{tag, "W/" + tag, `"1", ` + tag, "*"} {
		t.Run("If-None-Match "+match, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.Header.Set("If-None-Match", match)
			req.AddCookie(session(clerk))
			rec := httptest.NewRecorder()
			s.h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 || rec.Header().Get("ETag") != tag {
				t.Errorf("got %d with %d bytes and ETag %q, want 304 with none and %s", rec.Code, rec.Body.Len(), rec.Header().Get("ETag"), tag)
			}
		})
	}
	t.Run("an old ETag", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("If-None-Match", `"1"`)
		req.AddCookie(session(clerk))
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("got %d, want 200", rec.Code)
		}
	})
	for _, target := range []string{itemPath(bare.ID) + "/image", "/items/999/image", "/items/07/image"} {
		t.Run(target, func(t *testing.T) {
			wantNotFound(t, s.do(t, http.MethodGet, target, nil, clerk))
		})
	}
	t.Run("signed out", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, target, nil, ""), "/sign-in")
	})
}

func TestAnyStoredImageIsServedByItsID(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	clerk := s.signInClerk(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	item, err := s.items.SetImage(t.Context(), s.actor(t), item.ID, pngImage, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	past := *item.ImageID
	// The item moves on to another image; the first stays reachable.
	jpeg := []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00")
	if _, err := s.items.SetImage(t.Context(), s.actor(t), item.ID, jpeg, item.Version); err != nil {
		t.Fatal(err)
	}
	target := "/images/" + strconv.FormatInt(past, 10)
	tag := `"` + strconv.FormatInt(past, 10) + `"`

	rec := s.do(t, http.MethodGet, target, nil, clerk)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), pngImage) {
		t.Fatalf("got %d with %d bytes, want 200 with the replaced image", rec.Code, rec.Body.Len())
	}
	for header, want := range map[string]string{
		"Content-Type":           "image/png",
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "private, no-cache",
		"ETag":                   tag,
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}

	tests := []struct {
		name        string
		target      string
		ifNoneMatch string
		wantStatus  int
	}{
		{"its ETag", target, tag, http.StatusNotModified},
		{"its weak ETag", target, "W/" + tag, http.StatusNotModified},
		{"any", target, "*", http.StatusNotModified},
		{"another image's ETag", target, `"999"`, http.StatusOK},
		{"an unknown image", "/images/999", "", http.StatusNotFound},
		{"an ID that is not canonical", "/images/07", "", http.StatusNotFound},
		{"not a number", "/images/abc", "", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if tt.ifNoneMatch != "" {
				req.Header.Set("If-None-Match", tt.ifNoneMatch)
			}
			req.AddCookie(session(clerk))
			rec := httptest.NewRecorder()
			s.h.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("got %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusNotModified && rec.Body.Len() != 0 {
				t.Errorf("body = %d bytes, want none", rec.Body.Len())
			}
		})
	}
	t.Run("signed out", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, target, nil, ""), "/sign-in")
	})
}
