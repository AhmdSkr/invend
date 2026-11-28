package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/item_image.sql
	itemImageSQL string
	//go:embed queries/image.sql
	imageSQL string
	//go:embed queries/image_by_digest.sql
	imageByDigestSQL string
	//go:embed queries/insert_image.sql
	insertImageSQL string
	//go:embed queries/set_item_image.sql
	setItemImageSQL string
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
	// ID is the image's own ID; what it holds never changes.
	ID int64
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
	var imageID sql.NullInt64
	var imageType sql.NullString
	err := s.db.QueryRowContext(ctx, itemImageSQL, id).Scan(&img.Version, &imageID, &imageType, &img.Bytes)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		err = ErrNoItem
	case err == nil && !imageID.Valid:
		err = ErrNoImage
	}
	if err != nil {
		return Image{}, fmt.Errorf("get image of item %d: %w", id, err)
	}
	img.ID, img.Type = imageID.Int64, imageType.String
	return img, nil
}

// ImageByID returns the image with id, whether or not any item still has it
// as its image. It refuses an unknown image with ErrNoImage. The Version of
// the result is zero: an image belongs to no version.
func (s *Items) ImageByID(ctx context.Context, id int64) (Image, error) {
	img := Image{ID: id}
	err := s.db.QueryRowContext(ctx, imageSQL, id).Scan(&img.Type, &img.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNoImage
	}
	if err != nil {
		return Image{}, fmt.Errorf("get image %d: %w", id, err)
	}
	return img, nil
}

// SetImage makes data the item's image and raises the item's version. Bytes
// already stored as an image are reused rather than stored again, and an item
// that already has that image is left as it is, at its version. The type is read from the content alone. It
// refuses, in this order: content over MaxImageBytes with ErrImageTooLarge,
// content that is empty or not a PNG, JPEG or WebP image with ErrImageType,
// a missing item with ErrNoItem, a version that no longer matches with
// ErrStale, and an archived item with ErrArchived. A refusal changes nothing.
func (s *Items) SetImage(ctx context.Context, who audit.Actor, id int64, data []byte, version int64) (Item, error) {
	imageType, err := checkImage(data)
	if err != nil {
		return Item{}, fmt.Errorf("set image of item %d: %w", id, err)
	}
	item, err := s.changeImage(ctx, who, "item.set_image", id, version, func(tx *sql.Tx, cur Item) (any, bool, error) {
		imageID, err := imageIDOf(ctx, tx, imageType, data)
		if err != nil {
			return nil, false, err
		}
		return imageID, cur.ImageID == nil || *cur.ImageID != imageID, nil
	})
	if err != nil {
		return Item{}, fmt.Errorf("set image of item %d: %w", id, err)
	}
	return item, nil
}

// RemoveImage removes the item's image and raises its version. The image
// itself stays stored. It refuses,
// in this order: a missing item with ErrNoItem, a version that no longer
// matches with ErrStale, an archived item with ErrArchived, and an item
// without an image with ErrNoImage. A refusal changes nothing.
func (s *Items) RemoveImage(ctx context.Context, who audit.Actor, id int64, version int64) (Item, error) {
	item, err := s.changeImage(ctx, who, "item.remove_image", id, version, func(tx *sql.Tx, cur Item) (any, bool, error) {
		if !cur.HasImage {
			return nil, false, ErrNoImage
		}
		return nil, true, nil
	})
	if err != nil {
		return Item{}, fmt.Errorf("remove image of item %d: %w", id, err)
	}
	return item, nil
}

// imageIDOf returns the ID of the stored image with data's digest, storing
// data as a new image if there is none.
func imageIDOf(ctx context.Context, tx *sql.Tx, imageType string, data []byte) (int64, error) {
	sum := sha256.Sum256(data)
	var id int64
	err := tx.QueryRowContext(ctx, imageByDigestSQL, sum[:]).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	res, err := tx.ExecContext(ctx, insertImageSQL, sum[:], imageType, data, time.Now().UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// changeImage runs f on the item read at version. f returns the image ID to
// point the item at, nil for none, and whether that is a change; if it is,
// one update of the item sets the image and its updated time, in one
// transaction that also records action. It refuses a missing item, a stale version and an archived
// item, in that order, before f runs.
func (s *Items) changeImage(
	ctx context.Context,
	who audit.Actor,
	action string,
	id, version int64,
	f func(*sql.Tx, Item) (any, bool, error),
) (Item, error) {
	var item Item
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		cur, err := getItem(ctx, tx, id)
		switch {
		case err != nil:
			return err
		case cur.Version != version:
			return ErrStale
		case cur.IsArchived():
			return ErrArchived
		}
		imageID, changed, err := f(tx, cur)
		if err != nil {
			return err
		}
		if !changed {
			item = cur
			return nil
		}
		res, err := tx.ExecContext(ctx, setItemImageSQL, imageID, time.Now().UnixMilli(), id, version)
		if err != nil {
			return err
		}
		if err := wantOneRow(res); err != nil {
			return err
		}
		item, err = getItem(ctx, tx, id)
		if err != nil {
			return err
		}
		return recordItem(ctx, tx, who, action, item)
	})
	return item, err
}

// CheckImage returns why data is refused as an image, as SetImage and Create
// refuse it: ErrImageTooLarge or ErrImageType.
func CheckImage(data []byte) error {
	_, err := checkImage(data)
	return err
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
