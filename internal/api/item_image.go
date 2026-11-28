package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/problem"
)

var (
	errNoImage   = &problem.Problem{Status: http.StatusNotFound, Detail: "The item has no image."}
	errImageType = &problem.Problem{
		Status: http.StatusUnsupportedMediaType,
		Detail: "An image must be a PNG, JPEG or WebP file, as read from its content.",
	}
	errImageTooLarge = &problem.Problem{
		Status: http.StatusRequestEntityTooLarge,
		Detail: "An image is at most 512,000 bytes.",
	}
)

// getItemImage answers the item's image as stored, with the item's ETag, or
// 304 when If-None-Match already names that ETag.
func (a *api) getItemImage(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	img, err := a.o.Items.Image(r.Context(), id)
	if err != nil {
		return itemProblem(err)
	}
	serveImage(w, r, img, etag(img.Version))
	return nil
}

// serveImage writes img with tag as its ETag, or 304 when If-None-Match
// already names tag.
func serveImage(w http.ResponseWriter, r *http.Request, img catalog.Image, tag string) {
	h := w.Header()
	h.Set("ETag", tag)
	h.Set("Cache-Control", "private, no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	if noneMatches(r.Header.Values("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", img.Type)
	h.Set("Content-Length", strconv.Itoa(len(img.Bytes)))
	w.WriteHeader(http.StatusOK)
	// A failed write means the client has gone, so there is nobody to tell.
	_, _ = w.Write(img.Bytes)
}

// putItemImage replaces the item's image with the body's raw bytes, whose
// type is read from the content alone, and answers 204 with the new ETag.
// The checks run in the order a client is answered: If-Match, then a body
// too large, then the store's own refusals in its order.
func (a *api) putItemImage(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	// One byte past the limit is enough to know a body is too large, so a
	// larger one is never read in full.
	data, err := io.ReadAll(io.LimitReader(r.Body, catalog.MaxImageBytes+1))
	if err != nil {
		return fmt.Errorf("read image body: %w", err)
	}
	if len(data) > catalog.MaxImageBytes {
		return errImageTooLarge
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	item, err := a.o.Items.SetImage(r.Context(), a.actorOf(r), id, data, version)
	if err != nil {
		return itemProblem(err)
	}
	w.Header().Set("ETag", etag(item.Version))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// deleteItemImage removes the item's image and answers 204 with the new
// ETag.
func (a *api) deleteItemImage(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	item, err := a.o.Items.RemoveImage(r.Context(), a.actorOf(r), id, version)
	if err != nil {
		return itemProblem(err)
	}
	w.Header().Set("ETag", etag(item.Version))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// noneMatches reports whether If-None-Match header lines name tag, or any
// tag with *. As HTTP asks of If-None-Match, the comparison is weak: W/"2"
// names "2".
func noneMatches(lines []string, tag string) bool {
	for _, member := range etagList(lines) {
		if member == "*" || strings.TrimPrefix(member, "W/") == tag {
			return true
		}
	}
	return false
}

// getImage answers any stored image, current or past, by its ID. An image
// never changes, so its ID is its ETag.
func (a *api) getImage(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	img, err := a.o.Items.ImageByID(r.Context(), id)
	if errors.Is(err, catalog.ErrNoImage) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	serveImage(w, r, img, etag(img.ID))
	return nil
}
