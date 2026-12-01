package catalog

import (
	"bytes"
	"errors"
	"github.com/AhmdSkr/invend/internal/db"
	"testing"
)

// Just enough of each format for its content to be recognised.
var (
	pngBytes  = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	jpegBytes = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00")
	webpBytes = []byte("RIFF\x24\x00\x00\x00WEBPVP8 ")
)

// padded returns prefix followed by zeros up to n bytes.
func padded(prefix []byte, n int) []byte {
	b := make([]byte, n)
	copy(b, prefix)
	return b
}

func mustSetImage(t *testing.T, s *Items, item Item, data []byte) Item {
	t.Helper()
	got, err := s.SetImage(t.Context(), actor, item.ID, data, item.Version)
	if err != nil {
		t.Fatalf("SetImage: %v", err)
	}
	return got
}

func TestImageOfAMissingItemAndOfOneWithout(t *testing.T) {
	s := NewItems(openDB(t))
	if _, err := s.Image(t.Context(), 42); !errors.Is(err, ErrNoItem) {
		t.Errorf("Image of a missing item = %v, want ErrNoItem", err)
	}
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	if _, err := s.Image(t.Context(), item.ID); !errors.Is(err, ErrNoImage) {
		t.Errorf("Image of an item without one = %v, want ErrNoImage", err)
	}
}

func TestSetImageStoresEachAcceptedTypeByContent(t *testing.T) {
	tests := []struct {
		name     string
		data     []byte
		wantType string
	}{
		{"png", pngBytes, "image/png"},
		{"jpeg", jpegBytes, "image/jpeg"},
		{"webp", webpBytes, "image/webp"},
		{"the largest allowed", padded(pngBytes, MaxImageBytes), "image/png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewItems(openDB(t))
			item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})

			got := mustSetImage(t, s, item, tt.data)
			if !got.HasImage || got.Version != item.Version+1 || got.UpdatedAt.Before(item.UpdatedAt) {
				t.Errorf("SetImage = %+v, want an image at version %d", got, item.Version+1)
			}
			wantItem(t, s, got)

			img, err := s.Image(t.Context(), item.ID)
			if err != nil {
				t.Fatalf("Image: %v", err)
			}
			if img.Type != tt.wantType || !bytes.Equal(img.Bytes, tt.data) || img.Version != got.Version {
				t.Errorf("Image = %s of %d bytes at version %d, want %s of %d bytes at version %d",
					img.Type, len(img.Bytes), img.Version, tt.wantType, len(tt.data), got.Version)
			}
		})
	}
}

func TestSetImageReplacesTheImage(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	item = mustSetImage(t, s, item, pngBytes)
	item = mustSetImage(t, s, item, jpegBytes)

	img, err := s.Image(t.Context(), item.ID)
	if err != nil {
		t.Fatalf("Image: %v", err)
	}
	if img.Type != "image/jpeg" || !bytes.Equal(img.Bytes, jpegBytes) || img.Version != 3 {
		t.Errorf("Image = %s at version %d, want the JPEG at version 3", img.Type, img.Version)
	}
}

func TestSetImageRefusesWhatIsNotAnAcceptedImage(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"empty", []byte{}, ErrImageType},
		{"gif", []byte("GIF89a\x01\x00\x01\x00"), ErrImageType},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), ErrImageType},
		{"text", []byte("not an image"), ErrImageType},
		{"one byte too large", padded(pngBytes, MaxImageBytes+1), ErrImageTooLarge},
	}
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.SetImage(t.Context(), actor, item.ID, tt.data, item.Version); !errors.Is(err, tt.want) {
				t.Errorf("SetImage = %v, want %v", err, tt.want)
			}
			wantItem(t, s, item)
		})
	}
}

func TestChangingAnImageChecksInOrder(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	item = mustSetImage(t, s, item, pngBytes)
	archived, err := s.Archive(t.Context(), actor, item.ID)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		id      int64
		version int64
		want    error
	}{
		{"a missing item beats a stale version", 999, 0, ErrNoItem},
		{"a stale version beats archived", item.ID, item.Version, ErrStale},
		{"archived", item.ID, archived.Version, ErrArchived},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.SetImage(t.Context(), actor, tt.id, jpegBytes, tt.version); !errors.Is(err, tt.want) {
				t.Errorf("SetImage = %v, want %v", err, tt.want)
			}
			if _, err := s.RemoveImage(t.Context(), actor, tt.id, tt.version); !errors.Is(err, tt.want) {
				t.Errorf("RemoveImage = %v, want %v", err, tt.want)
			}
			wantItem(t, s, archived)
		})
	}

	img, err := s.Image(t.Context(), item.ID)
	if err != nil {
		t.Fatalf("Image: %v", err)
	}
	if img.Type != "image/png" || img.Version != archived.Version {
		t.Errorf("Image = %s at version %d, want the PNG kept at version %d", img.Type, img.Version, archived.Version)
	}
}

func TestRemoveImage(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})

	if _, err := s.RemoveImage(t.Context(), actor, item.ID, item.Version); !errors.Is(err, ErrNoImage) {
		t.Errorf("RemoveImage without an image = %v, want ErrNoImage", err)
	}
	wantItem(t, s, item)

	withImage := mustSetImage(t, s, item, webpBytes)
	got, err := s.RemoveImage(t.Context(), actor, item.ID, withImage.Version)
	if err != nil {
		t.Fatalf("RemoveImage: %v", err)
	}
	if got.HasImage || got.Version != withImage.Version+1 || got.UpdatedAt.Before(withImage.UpdatedAt) {
		t.Errorf("RemoveImage = %+v, want no image at version %d", got, withImage.Version+1)
	}
	wantItem(t, s, got)
	if _, err := s.Image(t.Context(), item.ID); !errors.Is(err, ErrNoImage) {
		t.Errorf("Image after removing it = %v, want ErrNoImage", err)
	}
}

func countImages(t *testing.T, d *db.DB) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM images").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSetImageReusesAnImageWithTheSameBytes(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	first := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	second := mustCreate(t, s, NewItem{SKU: "KIT-2", Name: "Kit"})

	first = mustSetImage(t, s, first, pngBytes)
	second = mustSetImage(t, s, second, pngBytes)
	if first.ImageID == nil || second.ImageID == nil || *first.ImageID != *second.ImageID {
		t.Fatalf("image IDs = %v and %v, want one shared image", first.ImageID, second.ImageID)
	}
	if n := countImages(t, d); n != 1 {
		t.Errorf("%d images after the same bytes on two items, want 1", n)
	}

	// Back to an image the item once had, after another.
	jpegItem := mustSetImage(t, s, first, jpegBytes)
	if *jpegItem.ImageID == *first.ImageID {
		t.Fatalf("a different image kept ID %d", *first.ImageID)
	}
	back := mustSetImage(t, s, jpegItem, pngBytes)
	if *back.ImageID != *first.ImageID {
		t.Errorf("image ID = %d, want the first PNG's %d", *back.ImageID, *first.ImageID)
	}
	if n := countImages(t, d); n != 2 {
		t.Errorf("%d images, want 2", n)
	}
}

func TestSetImageToTheImageTheItemHasChangesNothing(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	item = mustSetImage(t, s, item, pngBytes)

	got, err := s.SetImage(t.Context(), actor, item.ID, pngBytes, item.Version)
	if err != nil {
		t.Fatalf("SetImage: %v", err)
	}
	if got.Version != item.Version || !got.UpdatedAt.Equal(item.UpdatedAt) {
		t.Errorf("SetImage = version %d, want the unchanged version %d", got.Version, item.Version)
	}
	wantItem(t, s, item)
}

func TestRemoveImageKeepsTheImage(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	item = mustSetImage(t, s, item, pngBytes)
	imageID := *item.ImageID

	got, err := s.RemoveImage(t.Context(), actor, item.ID, item.Version)
	if err != nil {
		t.Fatalf("RemoveImage: %v", err)
	}
	if got.ImageID != nil {
		t.Errorf("ImageID = %d, want none", *got.ImageID)
	}
	past, err := s.ImageByID(t.Context(), imageID)
	if err != nil || past.Type != "image/png" || !bytes.Equal(past.Bytes, pngBytes) {
		t.Errorf("ImageByID = %+v, %v, want the removed PNG", past, err)
	}
	if n := countImages(t, d); n != 1 {
		t.Errorf("%d images after removing, want 1", n)
	}
}

func TestImageByIDOfAnUnknownImage(t *testing.T) {
	s := NewItems(openDB(t))
	if _, err := s.ImageByID(t.Context(), 42); !errors.Is(err, ErrNoImage) {
		t.Errorf("ImageByID = %v, want ErrNoImage", err)
	}
}

func TestCreateWithAnImageIsOneVersion(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)

	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", Image: pngBytes})
	if item.Version != 1 {
		t.Errorf("Version = %d, want 1", item.Version)
	}
	if item.ImageID == nil || !item.HasImage {
		t.Fatalf("ImageID = %v, want the image set", item.ImageID)
	}
	if got := historyOf(t, d, item.ID); len(got) != 0 {
		t.Errorf("history = %v, want none", got)
	}
	img, err := s.Image(t.Context(), item.ID)
	if err != nil {
		t.Fatalf("Image: %v", err)
	}
	if img.Type != "image/png" || !bytes.Equal(img.Bytes, pngBytes) {
		t.Errorf("image = %q %q, want the PNG sent", img.Type, img.Bytes)
	}
}

func TestCreateRefusesABadImageBeforeWritingAnything(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"too large", padded(pngBytes, MaxImageBytes+1), ErrImageTooLarge},
		{"not an image", []byte("GIF89a"), ErrImageType},
		{"empty", []byte{}, ErrImageType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			s := NewItems(d)
			_, err := s.Create(t.Context(), actor, NewItem{SKU: "KIT-1", Name: "Kit", Image: tt.data})
			if !errors.Is(err, tt.want) {
				t.Errorf("Create = %v, want %v", err, tt.want)
			}
			if _, err := s.Get(t.Context(), 1); !errors.Is(err, ErrNoItem) {
				t.Errorf("Get = %v, want no item stored", err)
			}
			if n := countImages(t, d); n != 0 {
				t.Errorf("%d images, want none", n)
			}
		})
	}
}

func TestCreateReusesAnImageWithTheSameBytes(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	first := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", Image: pngBytes})
	second := mustCreate(t, s, NewItem{SKU: "KIT-2", Name: "Kit", Image: pngBytes})
	if first.ImageID == nil || second.ImageID == nil || *first.ImageID != *second.ImageID {
		t.Fatalf("image IDs = %v and %v, want one shared image", first.ImageID, second.ImageID)
	}
	if n := countImages(t, d); n != 1 {
		t.Errorf("%d images, want 1", n)
	}
}

func TestCreateLeavesNothingWhenTheImageCannotBeStored(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	_, err := d.ExecContext(t.Context(),
		"CREATE TRIGGER refuse_images BEFORE INSERT ON images BEGIN SELECT RAISE(ABORT, 'no images'); END")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Create(t.Context(), actor, NewItem{SKU: "KIT-1", Name: "Kit", Unit: "pcs", Image: pngBytes}); err == nil {
		t.Fatal("Create succeeded, want the image's failure")
	}
	if _, err := s.Get(t.Context(), 1); !errors.Is(err, ErrNoItem) {
		t.Errorf("Get = %v, want no item stored", err)
	}
	if n := countImages(t, d); n != 0 {
		t.Errorf("%d images, want none", n)
	}
}

func TestCreateWithATakenSKULeavesNoImage(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	if _, err := s.Create(t.Context(), actor, NewItem{SKU: "kit-1", Name: "Kit", Unit: "pcs", Image: pngBytes}); !errors.Is(err, ErrSKUTaken) {
		t.Errorf("Create = %v, want ErrSKUTaken", err)
	}
	if n := countImages(t, d); n != 0 {
		t.Errorf("%d images, want none", n)
	}
}
