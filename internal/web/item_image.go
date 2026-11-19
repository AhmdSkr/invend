package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// Each refusal of an image change is worded here, never by the error's own
// text, which carries the wrapping of the layers below.
const (
	itemStale         = "This item changed since the page was loaded. Check it and try again."
	itemImageType     = "An image must be a PNG, JPEG or WebP file."
	itemImageTooLarge = "An image is at most 500 KiB."
	itemImageArchived = "This item is archived. Unarchive it to change its image."
	itemNoImage       = "This item has no image to remove."
	itemNoImageFile   = "Choose an image file to upload."
)

// multipartMemory is how much of an upload is held in memory: the whole
// body, which limitBody caps, so no part is ever spilled to a file on disk.
const multipartMemory = maxBodyBytes

// itemImage answers the item's image as stored, with the item's version as
// its ETag, or 304 when If-None-Match already names that ETag. The browser
// must check before reusing it, as the image can change at any time.
func (s *site) itemImage(w http.ResponseWriter, r *http.Request) {
	id, ok := s.itemID(w, r)
	if !ok {
		return
	}
	img, err := s.items.Image(r.Context(), id)
	if errors.Is(err, catalog.ErrNoItem) || errors.Is(err, catalog.ErrNoImage) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	serveImage(w, r, img, itemETag(img.Version))
}

// serveImage writes img with tag as its ETag, or 304 when If-None-Match
// already names tag.
func serveImage(w http.ResponseWriter, r *http.Request, img catalog.Image, tag string) {
	h := w.Header()
	h.Set("ETag", tag)
	h.Set("Cache-Control", "private, no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	if anyETagMatches(r.Header.Values("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", img.Type)
	h.Set("Content-Length", strconv.Itoa(len(img.Bytes)))
	w.WriteHeader(http.StatusOK)
	// A failed write means the client has gone, so there is nobody to tell.
	_, _ = w.Write(img.Bytes)
}

// setItemImage replaces the item's image with the uploaded file, at the
// version the page was read at, and returns to the item's page. A body over
// the site's limit is refused as an image too large: no image fits in one.
func (s *site) setItemImage(w http.ResponseWriter, r *http.Request) {
	id, ok := s.itemID(w, r)
	if !ok {
		return
	}
	if err := r.ParseMultipartForm(multipartMemory); err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			s.refuse(w, r, &url.URL{Path: itemPath(id)}, itemImageTooLarge, "", nil)
			return
		}
		s.renderError(w, r, http.StatusBadRequest, "The request could not be read.")
		return
	}
	// The form is held in memory, so there are no files to remove; this only
	// guards against that ever changing.
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	data, err := uploadedImage(r)
	if err != nil {
		s.refuseItemChange(w, r, id, err, imageRefusal(err))
		return
	}
	if _, err := s.items.SetImage(r.Context(), s.actorOf(r), id, data, version); err != nil {
		s.refuseItemChange(w, r, id, err, imageRefusal(err))
		return
	}
	http.Redirect(w, r, itemPath(id), http.StatusSeeOther)
}

// removeItemImage removes the item's image, at the version the page was
// read at, and returns to the item's page.
func (s *site) removeItemImage(w http.ResponseWriter, r *http.Request) {
	id, ok := s.itemID(w, r)
	if !ok || !s.parseForm(w, r) {
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	if _, err := s.items.RemoveImage(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refuseItemChange(w, r, id, err, imageRefusal(err))
		return
	}
	http.Redirect(w, r, itemPath(id), http.StatusSeeOther)
}

// errNoImageFile is an upload that holds no file.
var errNoImageFile = errors.New("no image file uploaded")

// uploadedImage reads the file in the form's image field. One byte past the
// limit is enough to know it is too large, so no more is read.
func uploadedImage(r *http.Request) ([]byte, error) {
	files := r.MultipartForm.File["image"]
	if len(files) == 0 {
		return nil, errNoImageFile
	}
	f, err := files[0].Open()
	if err != nil {
		return nil, fmt.Errorf("open uploaded image: %w", err)
	}
	// Closing a file read from memory cannot fail in a way that matters.
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, catalog.MaxImageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read uploaded image: %w", err)
	}
	if len(data) > catalog.MaxImageBytes {
		return nil, catalog.ErrImageTooLarge
	}
	return data, nil
}

// imageRefusal is what the item page says when an image change is refused
// with err, or "" for an error that is not a refusal.
func imageRefusal(err error) string {
	switch {
	case errors.Is(err, catalog.ErrStale):
		// The page then shows the item as it is now, with its new version.
		return itemStale
	case errors.Is(err, catalog.ErrImageType):
		return itemImageType
	case errors.Is(err, catalog.ErrImageTooLarge):
		return itemImageTooLarge
	case errors.Is(err, catalog.ErrArchived):
		return itemImageArchived
	case errors.Is(err, catalog.ErrNoImage):
		return itemNoImage
	case errors.Is(err, errNoImageFile):
		return itemNoImageFile
	}
	return ""
}

// formVersion reads the version a form carries, of the item or user it
// changes, answering 400 for one no page could have sent.
func (s *site) formVersion(w http.ResponseWriter, r *http.Request) (int64, bool) {
	version, err := strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	if err != nil || version < 1 {
		s.renderError(w, r, http.StatusBadRequest, "The request could not be read.")
		return 0, false
	}
	return version, true
}

// itemETag is the strong ETag of an item's version, as the API gives it.
func itemETag(version int64) string {
	return `"` + strconv.FormatInt(version, 10) + `"`
}

// anyETagMatches reports whether If-None-Match lines name tag, compared
// weakly: W/ is ignored, and * matches anything. Splitting at every comma
// can cut a quoted tag holding one, but a cut piece never equals tag, which
// holds none.
func anyETagMatches(lines []string, tag string) bool {
	for _, line := range lines {
		for member := range strings.SplitSeq(line, ",") {
			member = strings.TrimSpace(member)
			if member == "*" || strings.TrimPrefix(member, "W/") == tag {
				return true
			}
		}
	}
	return false
}

// image answers any stored image, current or past, by its ID. An image never
// changes, so its ID is its ETag.
func (s *site) image(w http.ResponseWriter, r *http.Request) {
	id, ok := s.itemID(w, r)
	if !ok {
		return
	}
	img, err := s.items.ImageByID(r.Context(), id)
	if errors.Is(err, catalog.ErrNoImage) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	serveImage(w, r, img, itemETag(img.ID))
}
