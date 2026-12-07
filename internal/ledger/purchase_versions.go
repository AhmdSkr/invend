package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
)

var (
	//go:embed queries/purchase_versions.sql
	purchaseVersionsSQL string
	//go:embed queries/count_purchase_versions.sql
	countPurchaseVersionsSQL string
)

// PurchaseVersion is a purchase as one version held it, what that version
// changed and the action that made it, nil when none was recorded.
//
// Purchase.Version is the version, and Purchase.UpdatedAt the latest time a
// row of it was written. Purchase.Lines holds only the lines live at it, and
// Total is theirs. LastChangedByID is the user of Action, 0 when it is nil.
// Header lists the header fields the version changed and Lines the lines it
// added, removed or changed, in line order; the first version changes no
// field and adds every line. A changed line shows its quantity, its returned
// count and its unit cost where they change.
type PurchaseVersion struct {
	Purchase Purchase
	Action   *catalog.VersionAction
	// RecostBy names the return action that made a version no action of its
	// own made, and is nil for any other version: a purchase is never
	// re-costed.
	RecostBy *RecostBy
	Header   []FieldChange
	Lines    []LineChange
}

// Versions returns a page of purchase id's versions, newest first, and how
// many it has in all. An unknown purchase gets ErrNoPurchase. The count and
// the page are separate reads, as List's are.
func (s *Purchases) Versions(ctx context.Context, id int64, offset, limit int) ([]PurchaseVersion, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("read purchase versions: offset %d and limit %d are out of range", offset, limit)
	}
	total, err := s.countVersions(ctx, id)
	if err != nil {
		return nil, 0, fmt.Errorf("read purchase %d versions: %w", id, err)
	}
	versions, _, err := s.versionPage(ctx, id, 0, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("read purchase %d versions: %w", id, err)
	}
	return versions, total, nil
}

// VersionsBefore returns up to limit of purchase id's versions below before,
// newest first, or from the newest when before is 0. An unknown purchase gets
// ErrNoPurchase.
func (s *Purchases) VersionsBefore(ctx context.Context, id, before int64, limit int) ([]PurchaseVersion, error) {
	if before < 0 || limit < 1 {
		return nil, fmt.Errorf("read purchase versions: before %d and limit %d are out of range", before, limit)
	}
	versions, _, err := s.versionPage(ctx, id, before, limit, 0)
	if err != nil {
		return nil, fmt.Errorf("read purchase %d versions: %w", id, err)
	}
	if len(versions) == 0 {
		if _, err := s.countVersions(ctx, id); err != nil {
			return nil, fmt.Errorf("read purchase %d versions: %w", id, err)
		}
	}
	return versions, nil
}

// Version returns version n of purchase id, the version before it, or nil
// when n is the first, and the purchase's current version. An unknown
// purchase gets ErrNoPurchase, and a version below 1 or above the current one
// ErrNoVersion. Both versions come from one statement.
func (s *Purchases) Version(ctx context.Context, id, n int64) (PurchaseVersion, *PurchaseVersion, int64, error) {
	cur, prev, latest, err := s.version(ctx, id, n)
	if err != nil {
		return PurchaseVersion{}, nil, 0, fmt.Errorf("read purchase %d version %d: %w", id, n, err)
	}
	return cur, prev, latest, nil
}

func (s *Purchases) version(ctx context.Context, id, n int64) (PurchaseVersion, *PurchaseVersion, int64, error) {
	// The two versions below n+1 are n and the one before it. A version
	// below 1 reads below 1, where there is none.
	versions, latest, err := s.versionPage(ctx, id, max(n, 0)+1, 2, 0)
	if err != nil {
		return PurchaseVersion{}, nil, 0, err
	}
	if len(versions) == 0 {
		if _, err := s.countVersions(ctx, id); err != nil {
			return PurchaseVersion{}, nil, 0, err
		}
		return PurchaseVersion{}, nil, 0, ErrNoVersion
	}
	// Above the current version, the page starts at the current one.
	if versions[0].Purchase.Version != n {
		return PurchaseVersion{}, nil, 0, ErrNoVersion
	}
	if len(versions) == 1 {
		return versions[0], nil, latest, nil
	}
	return versions[0], &versions[1], latest, nil
}

func (s *Purchases) countVersions(ctx context.Context, id int64) (int, error) {
	var total int
	err := s.db.QueryRowContext(ctx, countPurchaseVersionsSQL, id).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoPurchase
	}
	return total, err
}

// versionPage reads up to limit of purchase id's versions below before, or
// from the newest when before is 0, after skipping offset, newest first, in
// one statement, and the purchase's current version, 0 when the page is
// empty.
func (s *Purchases) versionPage(ctx context.Context, id, before int64, limit, offset int) ([]PurchaseVersion, int64, error) {
	rows, err := s.db.QueryContext(ctx, purchaseVersionsSQL, id, before, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	versions := []PurchaseVersion{}
	var latest int64
	for rows.Next() {
		var r purchaseVersionRow
		if err := r.scan(rows); err != nil {
			return nil, 0, err
		}
		latest = r.latest
		if len(versions) == 0 || versions[len(versions)-1].Purchase.Version != r.n {
			versions = append(versions, r.version(id))
		}
		if err := r.addLine(&versions[len(versions)-1]); err != nil {
			return nil, 0, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return versions, latest, nil
}

// purchaseVersionRow is one row of purchase_versions.sql: one line of a
// version, with the version's header.
type purchaseVersionRow struct {
	n, latest                                                int64
	supplier, reference, note                                sql.NullString
	voided                                                   sql.NullInt64
	headerVersion, created, updated                          int64
	prevHeaderVersion                                        sql.NullInt64
	prevSupplier, prevReference, prevNote                    sql.NullString
	prevVoided                                               sql.NullInt64
	userID, at, madeByID                                     sql.NullInt64
	via, action, madeByName                                  sql.NullString
	byResource, byVia, byAction                              sql.NullString
	byID, byVersion, byUserID, byAt                          sql.NullInt64
	lineID, lineNo, itemID, quantity, returned, unitCost     sql.NullInt64
	cause                                                    sql.NullString
	lineVersion, removed, lineCreated, lineUpdated           sql.NullInt64
	prevLineVersion, prevQuantity, prevUnitCost, prevRemoved sql.NullInt64
	prevReturned                                             sql.NullInt64
	itemSKU, itemName, itemUnit, currencyCode                sql.NullString
	currencyExponent                                         sql.NullInt64
}

func (r *purchaseVersionRow) scan(rows *sql.Rows) error {
	return rows.Scan(&r.n, &r.latest,
		&r.supplier, &r.reference, &r.note, &r.voided, &r.headerVersion, &r.created, &r.updated,
		&r.prevHeaderVersion, &r.prevSupplier, &r.prevReference, &r.prevNote, &r.prevVoided,
		&r.userID, &r.via, &r.at, &r.action, &r.madeByID, &r.madeByName,
		&r.byResource, &r.byID, &r.byVersion, &r.byUserID, &r.byVia, &r.byAt, &r.byAction,
		&r.lineID, &r.lineNo, &r.itemID, &r.quantity, &r.returned, &r.unitCost, &r.cause, &r.lineVersion, &r.removed,
		&r.lineCreated, &r.lineUpdated,
		&r.prevLineVersion, &r.prevQuantity, &r.prevReturned, &r.prevUnitCost, &r.prevRemoved,
		&r.itemSKU, &r.itemName, &r.itemUnit,
		&r.currencyCode, &r.currencyExponent)
}

// version is the version of purchase id the row's header columns hold, with
// no line yet.
func (r *purchaseVersionRow) version(id int64) PurchaseVersion {
	p := Purchase{
		ID: id, Supplier: r.supplier.String, Reference: r.reference.String, Note: r.note.String,
		Lines: []Line{}, Version: r.n, CreatedAt: time.UnixMilli(r.created),
		MadeByID: r.madeByID.Int64, MadeByName: r.madeByName.String, LastChangedByID: r.userID.Int64,
	}
	if r.voided.Valid {
		p.VoidedAt = time.UnixMilli(r.voided.Int64)
	}
	v := PurchaseVersion{
		Purchase: p,
		Action:   versionAction(r.userID, r.via, r.action, r.at),
		Header:   []FieldChange{},
		Lines:    []LineChange{},
	}
	if by := versionAction(r.byUserID, r.byVia, r.byAction, r.byAt); by != nil {
		v.RecostBy = &RecostBy{
			Resource: r.byResource.String, ResourceID: r.byID.Int64, Version: r.byVersion.Int64, Action: *by,
		}
	}
	if r.headerVersion != r.n {
		return v
	}
	v.Purchase.UpdatedAt = time.UnixMilli(r.updated)
	if r.prevHeaderVersion.Valid {
		v.Header = appendText(v.Header, "supplier", r.prevSupplier, r.supplier)
		v.Header = appendText(v.Header, "reference", r.prevReference, r.reference)
		v.Header = appendText(v.Header, "note", r.prevNote, r.note)
		v.Header = appendTime(v.Header, "voided_at", r.prevVoided, r.voided)
	}
	return v
}

// addLine adds the row's line to v: to its purchase when it is live, and to
// its changes when the version wrote it.
func (r *purchaseVersionRow) addLine(v *PurchaseVersion) error {
	if !r.lineID.Valid {
		return nil // a version that holds no line
	}
	isRemoved := r.removed.Valid
	if !isRemoved {
		v.Purchase.Lines = append(v.Purchase.Lines, Line{
			ID: r.lineID.Int64, LineNo: r.lineNo.Int64, ItemID: r.itemID.Int64,
			ItemSKU: r.itemSKU.String, ItemName: r.itemName.String, ItemUnit: r.itemUnit.String,
			Quantity: r.quantity.Int64, Returned: r.returned.Int64, UnitCost: r.unitCost.Int64,
			Cause: r.cause.String, Version: r.lineVersion.Int64,
			CreatedAt: time.UnixMilli(r.lineCreated.Int64), UpdatedAt: time.UnixMilli(r.lineUpdated.Int64),
		})
		v.Purchase.Total += r.quantity.Int64 * r.unitCost.Int64
	}
	if r.lineVersion.Int64 != r.n {
		return nil
	}
	if updated := time.UnixMilli(r.lineUpdated.Int64); updated.After(v.Purchase.UpdatedAt) {
		v.Purchase.UpdatedAt = updated
	}
	c := LineChange{
		LineNo: r.lineNo.Int64, ItemID: r.itemID.Int64, ItemSKU: r.itemSKU.String, ItemName: r.itemName.String,
		Kind:   lineKind(r.prevLineVersion, r.prevRemoved.Valid, isRemoved),
		Fields: []FieldChange{},
	}
	if c.Kind == LineChanged {
		c.Fields = appendCount(c.Fields, "quantity", r.prevQuantity.Int64, r.quantity.Int64)
		c.Fields = appendCount(c.Fields, "returned", r.prevReturned.Int64, r.returned.Int64)
		fields, err := appendMoney(c.Fields, "unit_cost", r.prevUnitCost.Int64, r.unitCost.Int64,
			currencyOf(r.currencyCode, r.currencyExponent))
		if err != nil {
			return fmt.Errorf("line %d: %w", c.LineNo, err)
		}
		c.Fields = fields
	}
	v.Lines = append(v.Lines, c)
	return nil
}
