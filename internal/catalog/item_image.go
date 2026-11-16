package catalog

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"
)

var (
	//go:embed queries/item_image.sql
	itemImageSQL string
	//go:embed queries/upsert_item_image.sql
	upsertItemImageSQL string
	//go:embed queries/delete_item_image.sql
	deleteItemImageSQL string
	//go:embed queries/touch_item.sql
	touchItemSQL string
)

// MaxImageBytes is the largest image an item may have.
const MaxImageBytes = 512000

var (
	ErrNoImage = errors.New("the item has no image")
	// ErrImageType refuses content that is not a PNG, JPEG or WebP image,
	// whatever it is called or claims to be.
	ErrImageType = errors.New("an image must be a PNG, JPEG or WebP file")
	// ErrImageTooLarge refuses an image over MaxImageBytes.
	ErrImageTooLarge = errors.New("an image is at most 500 KiB")
)

// imageTypes are the types an image may be, as sniffed from its content.
var imageTypes = []string{"image/png", "image/jpeg", "image/webp"}

// Image is an item's image as stored, with the item's version.
type Image struct {
	// Type is image/png, image/jpeg or image/webp.
	Type  string
	Bytes []byte
	// Version is the item's version, which every change to the image raises.
	Version int64
}

// Image returns the image of the item with id. It refuses a missing item
// with ErrNoItem and one without an image with ErrNoImage.
func (s *Items) Image(ctx context.Context, id int64) (Image, error) {
	var img Image
	var imageType sql.NullString
	err := s.db.QueryRowContext(ctx, itemImageSQL, id).Scan(&img.Version, &imageType, &img.Bytes)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		err = ErrNoItem
	case err == nil && !imageType.Valid:
		err = ErrNoImage
	}
	if err != nil {
		return Image{}, fmt.Errorf("get image of item %d: %w", id, err)
	}
	img.Type = imageType.String
	return img, nil
}

// SetImage stores data as the item's image, replacing any it has, and
// raises the item's version. The type is read from the content alone. It
// refuses, in this order: content over MaxImageBytes with ErrImageTooLarge,
// content that is empty or not a PNG, JPEG or WebP image with ErrImageType,
// a missing item with ErrNoItem, a version that no longer matches with
// ErrStale, and an archived item with ErrArchived. A refusal changes nothing.
func (s *Items) SetImage(ctx context.Context, id int64, data []byte, version int64) (Item, error) {
	imageType, err := checkImage(data)
	if err != nil {
		return Item{}, fmt.Errorf("set image of item %d: %w", id, err)
	}
	item, err := s.changeImage(ctx, id, version, func(tx *sql.Tx, _ Item) error {
		_, err := tx.ExecContext(ctx, upsertItemImageSQL, id, imageType, data)
		return err
	})
	if err != nil {
		return Item{}, fmt.Errorf("set image of item %d: %w", id, err)
	}
	return item, nil
}

// RemoveImage removes the item's image and raises its version. It refuses,
// in this order: a missing item with ErrNoItem, a version that no longer
// matches with ErrStale, an archived item with ErrArchived, and an item
// without an image with ErrNoImage. A refusal changes nothing.
func (s *Items) RemoveImage(ctx context.Context, id int64, version int64) (Item, error) {
	item, err := s.changeImage(ctx, id, version, func(tx *sql.Tx, cur Item) error {
		if !cur.HasImage {
			return ErrNoImage
		}
		_, err := tx.ExecContext(ctx, deleteItemImageSQL, id)
		return err
	})
	if err != nil {
		return Item{}, fmt.Errorf("remove image of item %d: %w", id, err)
	}
	return item, nil
}

// changeImage runs f on the item read at version, then raises its version
// and updated time, in one transaction. It refuses a missing item, a stale
// version and an archived item, in that order, before f runs.
func (s *Items) changeImage(ctx context.Context, id, version int64, f func(*sql.Tx, Item) error) (Item, error) {
	var item Item
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		cur, err := getItem(ctx, tx, id)
		switch {
		case err != nil:
			return err
		case cur.Version != version:
			return ErrStale
		case cur.IsArchived():
			return ErrArchived
		}
		if err := f(tx, cur); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, touchItemSQL, time.Now().UnixMilli(), id, version)
		if err != nil {
			return err
		}
		if err := wantOneRow(res); err != nil {
			return err
		}
		item, err = getItem(ctx, tx, id)
		return err
	})
	return item, err
}

// checkImage returns the type of data read from its content, or why it is
// refused.
func checkImage(data []byte) (string, error) {
	if len(data) > MaxImageBytes {
		return "", ErrImageTooLarge
	}
	if len(data) == 0 {
		return "", ErrImageType
	}
	imageType := http.DetectContentType(data)
	if !slices.Contains(imageTypes, imageType) {
		return "", ErrImageType
	}
	return imageType, nil
}
