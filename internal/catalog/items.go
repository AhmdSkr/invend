package catalog

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
)

var (
	//go:embed queries/item.sql
	itemSQL string
	//go:embed queries/insert_item.sql
	insertItemSQL string
	//go:embed queries/insert_item_tag.sql
	insertItemTagSQL string
	//go:embed queries/delete_item_tags.sql
	deleteItemTagsSQL string
	//go:embed queries/update_item.sql
	updateItemSQL string
	//go:embed queries/set_item_archived.sql
	setItemArchivedSQL string
	//go:embed queries/sku_taken.sql
	skuTakenSQL string
)

var (
	ErrNoItem   = errors.New("no such item")
	ErrSKUTaken = errors.New("that SKU is taken")
	// ErrArchived refuses changing an archived item until it is unarchived.
	ErrArchived = errors.New("the item is archived; unarchive it to change it")
	// ErrWrongState refuses archiving an archived item or unarchiving an
	// active one.
	ErrWrongState = errors.New("the item is already in that state")
)

// Item is an item as stored. Optional text that is absent is empty: the
// store never keeps an empty string.
type Item struct {
	ID          int64
	SKU         string
	Name        string
	Description string
	Unit        string
	Category    string
	// Tags are sorted ignoring ASCII case, and never nil.
	Tags []string
	// SellingPrice is in minor units of the stored currency, or nil when the
	// item has no price. Zero is a price.
	SellingPrice *int64
	// LowStockThreshold is the stock on hand at or below which the item is
	// low, or nil when it has none.
	LowStockThreshold *int64
	// ImageID is the item's current image, or nil when it has none.
	ImageID  *int64
	HasImage bool
	// Version goes up by one with every change, which the database does. A
	// patch must carry the version it was read at.
	Version int64
	// ArchivedAt is the zero time while the item is active.
	ArchivedAt time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// IsArchived reports whether the item is archived.
func (it Item) IsArchived() bool { return !it.ArchivedAt.IsZero() }

// Items stores items and their tags.
type Items struct{ db *db.DB }

func NewItems(d *db.DB) *Items { return &Items{db: d} }

// Create stores a new item at version 1. Every field is checked: SKU, name
// and unit are required, trimmed, 1 to 64, 1 to 200 and 1 to 50
// characters; description is up to 2,000 with line breaks and tabs;
// category is up to 100; up to 20 tags of 1 to 50 characters with no comma, none the same
// as another ignoring ASCII case; and the price is read in the stored
// currency. Text is trimmed, must be valid UTF-8 and hold no control
// character, and lengths count code points. A low-stock threshold is 0 to
// 1,000,000,000. Every refused field is reported
// together in a *ValidationError. A SKU in use, ignoring ASCII case, gets
// ErrSKUTaken. An image is checked first, as SetImage checks one, and
// refused with ErrImageTooLarge or ErrImageType before anything is written;
// one that passes is stored with the item, which is then at version 1 with
// the image already set.
func (s *Items) Create(ctx context.Context, who audit.Actor, in NewItem) (Item, error) {
	imageType := ""
	if in.Image != nil {
		var err error
		if imageType, err = checkImage(in.Image); err != nil {
			return Item{}, fmt.Errorf("create item: %w", err)
		}
	}
	var item Item
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		fe := fieldcheck.Collector{Subject: validationSubject}
		sku := fe.Check(FieldSKU, in.SKU, checkSKU)
		name := fe.Check(FieldName, in.Name, checkName)
		description := fe.Check(FieldDescription, in.Description, checkDescription)
		unit := fe.Check(FieldUnit, in.Unit, checkUnit)
		category := fe.Check(FieldCategory, in.Category, checkCategory)
		tags, err := checkTags(in.Tags)
		fe.Add(FieldTags, err)
		var price *int64
		if in.SellingPrice != nil {
			p, err := readPrice(ctx, tx, *in.SellingPrice, &fe)
			if err != nil {
				return err
			}
			price = p
		}
		if in.LowStockThreshold != nil {
			fe.Add(FieldLowStockThreshold, checkLowStockThreshold(*in.LowStockThreshold))
		}
		if err := fe.Err(); err != nil {
			return err
		}
		if err := checkSKUFree(ctx, tx, sku, 0); err != nil {
			return err
		}

		var imageID any
		if in.Image != nil {
			if imageID, err = imageIDOf(ctx, tx, imageType, in.Image); err != nil {
				return err
			}
		}
		var id int64
		err = tx.QueryRowContext(
			ctx,
			insertItemSQL,
			sku,
			name,
			nullText(description),
			unit,
			nullText(category),
			price,
			time.Now().UnixMilli(),
			imageID,
			in.LowStockThreshold,
		).Scan(&id)
		if err != nil {
			return writeRefusal(err)
		}
		if err := insertTags(ctx, tx, id, tags); err != nil {
			return err
		}
		item, err = getItem(ctx, tx, id)
		if err != nil {
			return err
		}
		return recordItem(ctx, tx, who, "item.create", item)
	})
	if err != nil {
		return Item{}, fmt.Errorf("create item: %w", err)
	}
	return item, nil
}

// Get returns the item with id, or ErrNoItem.
func (s *Items) Get(ctx context.Context, id int64) (Item, error) {
	item, err := getItem(ctx, s.db, id)
	if err != nil {
		return Item{}, fmt.Errorf("get item %d: %w", id, err)
	}
	return item, nil
}

// Patch changes the fields p holds, checked as Create checks them. A patch
// that changes nothing writes nothing and returns the item as it is, at its
// version. version is the version the caller read. It refuses, in this
// order: a missing item with ErrNoItem, a version that no longer matches
// with ErrStale, an archived item with ErrArchived, bad fields with a
// *ValidationError, and a SKU in use with ErrSKUTaken. A refusal changes
// nothing.
func (s *Items) Patch(ctx context.Context, who audit.Actor, id int64, p Patch, version int64) (Item, error) {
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

		next, err := applyPatch(ctx, tx, cur, p)
		if err != nil {
			return err
		}
		if err := checkSKUFree(ctx, tx, next.SKU, id); err != nil {
			return err
		}
		tagsChanged := !sameTags(cur.Tags, next.Tags)
		if sameFields(cur, next) && !tagsChanged {
			item = cur
			return nil
		}

		// The row is updated even when only the tags differ: that raises
		// the version and keeps the old tags in the history before they
		// are rewritten below.
		res, err := tx.ExecContext(ctx, updateItemSQL,
			next.SKU, next.Name, nullText(next.Description), next.Unit, nullText(next.Category),
			next.SellingPrice, next.LowStockThreshold, time.Now().UnixMilli(), id, version,
		)
		if err != nil {
			return writeRefusal(err)
		}
		if err := wantOneRow(res); err != nil {
			return err
		}
		if tagsChanged {
			if _, err := tx.ExecContext(ctx, deleteItemTagsSQL, id); err != nil {
				return err
			}
			if err := insertTags(ctx, tx, id, next.Tags); err != nil {
				return err
			}
		}
		item, err = getItem(ctx, tx, id)
		if err != nil {
			return err
		}
		return recordItem(ctx, tx, who, "item.edit", item)
	})
	if err != nil {
		return Item{}, fmt.Errorf("patch item %d: %w", id, err)
	}
	return item, nil
}

// Archive archives an active item, raising its version. It refuses a
// missing item with ErrNoItem and an archived one with ErrWrongState.
func (s *Items) Archive(ctx context.Context, who audit.Actor, id int64) (Item, error) {
	item, err := s.setArchived(ctx, who, id, true)
	if err != nil {
		return Item{}, fmt.Errorf("archive item %d: %w", id, err)
	}
	return item, nil
}

// Unarchive makes an archived item active again, raising its version. It
// refuses a missing item with ErrNoItem and an active one with
// ErrWrongState.
func (s *Items) Unarchive(ctx context.Context, who audit.Actor, id int64) (Item, error) {
	item, err := s.setArchived(ctx, who, id, false)
	if err != nil {
		return Item{}, fmt.Errorf("unarchive item %d: %w", id, err)
	}
	return item, nil
}

func (s *Items) setArchived(ctx context.Context, who audit.Actor, id int64, isArchived bool) (Item, error) {
	var item Item
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		cur, err := getItem(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.IsArchived() == isArchived {
			return ErrWrongState
		}
		now := time.Now().UnixMilli()
		var archivedAt any
		if isArchived {
			archivedAt = now
		}
		res, err := tx.ExecContext(ctx, setItemArchivedSQL, archivedAt, now, id, cur.Version)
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
		name := "item.unarchive"
		if isArchived {
			name = "item.archive"
		}
		return recordItem(ctx, tx, who, name, item)
	})
	return item, err
}

// recordItem records the action that produced item's current version, in the
// transaction that wrote it.
func recordItem(ctx context.Context, tx *sql.Tx, who audit.Actor, name string, item Item) error {
	_, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       name,
		Resource:   "items",
		ResourceID: item.ID,
		Version:    &item.Version,
	})
	return err
}

// sameFields reports whether a and b hold the same values in every column of
// the item row that a patch can change.
func sameFields(a, b Item) bool {
	return a.SKU == b.SKU && a.Name == b.Name && a.Description == b.Description &&
		a.Unit == b.Unit && a.Category == b.Category &&
		(a.SellingPrice == nil) == (b.SellingPrice == nil) &&
		(a.SellingPrice == nil || *a.SellingPrice == *b.SellingPrice) &&
		(a.LowStockThreshold == nil) == (b.LowStockThreshold == nil) &&
		(a.LowStockThreshold == nil || *a.LowStockThreshold == *b.LowStockThreshold)
}

// sameTags reports whether a and b hold the same tags, spelled the same way,
// in any order.
func sameTags(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// applyPatch returns cur with p applied and checked. Bad fields come back
// together as a *ValidationError.
func applyPatch(ctx context.Context, tx *sql.Tx, cur Item, p Patch) (Item, error) {
	fe := fieldcheck.Collector{Subject: validationSubject}
	next := cur
	next.SKU = patchText(&fe, FieldSKU, cur.SKU, p.SKU, checkSKU)
	next.Name = patchText(&fe, FieldName, cur.Name, p.Name, checkName)
	next.Description = patchText(&fe, FieldDescription, cur.Description, p.Description, checkDescription)
	next.Unit = patchText(&fe, FieldUnit, cur.Unit, p.Unit, checkUnit)
	next.Category = patchText(&fe, FieldCategory, cur.Category, p.Category, checkCategory)
	if p.Tags.IsPresent {
		var tags []string
		if !p.Tags.IsNull {
			tags = p.Tags.Value
		}
		checked, err := checkTags(tags)
		fe.Add(FieldTags, err)
		next.Tags = checked
	}
	if p.SellingPrice.IsPresent {
		next.SellingPrice = nil
		if !p.SellingPrice.IsNull {
			price, err := readPrice(ctx, tx, p.SellingPrice.Value, &fe)
			if err != nil {
				return Item{}, err
			}
			next.SellingPrice = price
		}
	}
	if p.LowStockThreshold.IsPresent {
		next.LowStockThreshold = nil
		if !p.LowStockThreshold.IsNull {
			threshold := p.LowStockThreshold.Value
			fe.Add(FieldLowStockThreshold, checkLowStockThreshold(threshold))
			next.LowStockThreshold = &threshold
		}
	}
	if err := fe.Err(); err != nil {
		return Item{}, err
	}
	return next, nil
}

// patchText returns the stored value c keeps, or the one it sets, checked
// by f. Clearing runs f on the empty string, so a required field refuses it.
func patchText(fe *fieldcheck.Collector, field, stored string, c Change[string], f func(string) (string, error)) string {
	if !c.IsPresent {
		return stored
	}
	if c.IsNull {
		return fe.Check(field, "", f)
	}
	return fe.Check(field, c.Value, f)
}

// readPrice reads s in the stored currency. A refused price is recorded in
// fe and comes back nil with a nil error; the error is for a failed read.
func readPrice(ctx context.Context, tx *sql.Tx, s string, fe *fieldcheck.Collector) (*int64, error) {
	setting, err := scanSetting(tx.QueryRowContext(ctx, currencySQL))
	hasCurrency := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	price, err := checkPrice(s, setting.Currency, hasCurrency)
	if err != nil {
		fe.Add(FieldSellingPrice, err)
		return nil, nil
	}
	return &price, nil
}

// checkSKUFree returns ErrSKUTaken if an item other than exceptID has sku,
// ignoring ASCII case.
func checkSKUFree(ctx context.Context, tx *sql.Tx, sku string, exceptID int64) error {
	var isTaken bool
	if err := tx.QueryRowContext(ctx, skuTakenSQL, sku, exceptID).Scan(&isTaken); err != nil {
		return err
	}
	if isTaken {
		return ErrSKUTaken
	}
	return nil
}

func insertTags(ctx context.Context, tx *sql.Tx, id int64, tags []string) error {
	for _, tag := range tags {
		if _, err := tx.ExecContext(ctx, insertItemTagSQL, id, tag); err != nil {
			return err
		}
	}
	return nil
}

// writeRefusal maps the schema's refusals of an item row to what the checks
// before it should already have caught; the schema is the backstop.
func writeRefusal(err error) error {
	switch {
	case db.IsTriggerRefusal(err):
		return &ValidationError{Subject: validationSubject, Fields: []FieldError{{Field: FieldSellingPrice, Reason: errPriceNeedsCurrency.Error()}}}
	case db.IsUniqueViolation(err):
		// The only unique column of items besides its ID is the SKU.
		return ErrSKUTaken
	}
	return err
}

// wantOneRow returns ErrStale unless res changed exactly one row.
func wantOneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStale
	}
	return nil
}

// getItem returns the item with id and its tags, or ErrNoItem.
func getItem(ctx context.Context, q db.Querier, id int64) (Item, error) {
	item, err := scanItemTags(q.QueryRowContext(ctx, itemSQL, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Item{}, ErrNoItem
	}
	return item, err
}

// scanItemTags reads the columns of item.sql, in order: scanItem's, then the
// tags joined by commas.
func scanItemTags(row rowScanner) (Item, error) {
	var tags string
	item, err := scanItem(extraScanner{row: row, extra: []any{&tags}})
	if err != nil {
		return Item{}, err
	}
	item.Tags = splitTags(tags)
	return item, nil
}

// scanItem reads the columns of item.sql before its tags, in order. Tags are
// left empty.
func scanItem(row rowScanner) (Item, error) {
	item := Item{Tags: []string{}}
	var description, unit, category sql.NullString
	var price, threshold, archived, imageID sql.NullInt64
	var created, updated int64
	err := row.Scan(
		&item.ID, &item.SKU, &item.Name, &description, &unit, &category, &price,
		&threshold, &imageID, &item.Version, &archived, &created, &updated,
	)
	if err != nil {
		return Item{}, err
	}
	item.Description, item.Unit, item.Category = description.String, unit.String, category.String
	if price.Valid {
		item.SellingPrice = &price.Int64
	}
	if threshold.Valid {
		item.LowStockThreshold = &threshold.Int64
	}
	if imageID.Valid {
		item.ImageID, item.HasImage = &imageID.Int64, true
	}
	if archived.Valid {
		item.ArchivedAt = time.UnixMilli(archived.Int64)
	}
	item.CreatedAt, item.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
	return item, nil
}

// nullText stores empty optional text as NULL.
func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}
