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
	//go:embed queries/purchase_return_versions.sql
	purchaseReturnVersionsSQL string
	//go:embed queries/count_purchase_return_versions.sql
	countPurchaseReturnVersionsSQL string
)

// PurchaseReturnVersion is a return as one version held it, what that
// version changed and the action that made it, nil when none was recorded.
//
// PurchaseReturn.Version is the version, and PurchaseReturn.UpdatedAt the
// latest time a row of it was written. PurchaseReturn.Lines holds only the
// lines live at it, each costed at its purchase line's unit cost as it is
// now, and Total is theirs. Header lists the header fields the version
// changed and Lines the lines it added, removed or changed, in line order; a
// changed line's field is its quantity. The first version changes no field
// and adds every line. No other cost is shown.
type PurchaseReturnVersion struct {
	PurchaseReturn PurchaseReturn
	Action         *catalog.VersionAction
	// By names the void or the restore of the return's purchase that made a
	// version no action of its own made, and is nil for any other version.
	By     *RecostBy
	Header []FieldChange
	Lines  []LineChange
}

// Versions returns a page of return id's versions, newest first, and how
// many it has in all. An unknown return gets ErrNoPurchaseReturn. The count
// and the page are separate reads, as List's are.
func (r *PurchaseReturns) Versions(ctx context.Context, id int64, offset, limit int) ([]PurchaseReturnVersion, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("read return versions: offset %d and limit %d are out of range", offset, limit)
	}
	total, err := r.countVersions(ctx, id)
	if err != nil {
		return nil, 0, fmt.Errorf("read return %d versions: %w", id, err)
	}
	versions, _, err := r.versionPage(ctx, id, 0, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("read return %d versions: %w", id, err)
	}
	return versions, total, nil
}

// VersionsBefore returns up to limit of return id's versions below before,
// newest first, or from the newest when before is 0. An unknown return gets
// ErrNoPurchaseReturn.
func (r *PurchaseReturns) VersionsBefore(ctx context.Context, id, before int64, limit int) ([]PurchaseReturnVersion, error) {
	if before < 0 || limit < 1 {
		return nil, fmt.Errorf("read return versions: before %d and limit %d are out of range", before, limit)
	}
	versions, _, err := r.versionPage(ctx, id, before, limit, 0)
	if err != nil {
		return nil, fmt.Errorf("read return %d versions: %w", id, err)
	}
	if len(versions) == 0 {
		if _, err := r.countVersions(ctx, id); err != nil {
			return nil, fmt.Errorf("read return %d versions: %w", id, err)
		}
	}
	return versions, nil
}

// Version returns version n of return id, the version before it, or nil when
// n is the first, and the return's current version. An unknown return gets
// ErrNoPurchaseReturn, and a version below 1 or above the current one
// ErrNoVersion. Both versions come from one statement.
func (r *PurchaseReturns) Version(ctx context.Context, id, n int64) (PurchaseReturnVersion, *PurchaseReturnVersion, int64, error) {
	cur, prev, latest, err := r.version(ctx, id, n)
	if err != nil {
		return PurchaseReturnVersion{}, nil, 0, fmt.Errorf("read return %d version %d: %w", id, n, err)
	}
	return cur, prev, latest, nil
}

func (r *PurchaseReturns) version(ctx context.Context, id, n int64) (PurchaseReturnVersion, *PurchaseReturnVersion, int64, error) {
	// The two versions below n+1 are n and the one before it. A version
	// below 1 reads below 1, where there is none.
	versions, latest, err := r.versionPage(ctx, id, max(n, 0)+1, 2, 0)
	if err != nil {
		return PurchaseReturnVersion{}, nil, 0, err
	}
	if len(versions) == 0 {
		if _, err := r.countVersions(ctx, id); err != nil {
			return PurchaseReturnVersion{}, nil, 0, err
		}
		return PurchaseReturnVersion{}, nil, 0, ErrNoVersion
	}
	// Above the current version, the page starts at the current one.
	if versions[0].PurchaseReturn.Version != n {
		return PurchaseReturnVersion{}, nil, 0, ErrNoVersion
	}
	if len(versions) == 1 {
		return versions[0], nil, latest, nil
	}
	return versions[0], &versions[1], latest, nil
}

func (r *PurchaseReturns) countVersions(ctx context.Context, id int64) (int, error) {
	var total int
	err := r.db.QueryRowContext(ctx, countPurchaseReturnVersionsSQL, id).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoPurchaseReturn
	}
	return total, err
}

// versionPage reads up to limit of return id's versions below before, or
// from the newest when before is 0, after skipping offset, newest first, in
// one statement, and the return's current version, 0 when the page is empty.
func (r *PurchaseReturns) versionPage(ctx context.Context, id, before int64, limit, offset int) ([]PurchaseReturnVersion, int64, error) {
	rows, err := r.db.QueryContext(ctx, purchaseReturnVersionsSQL, id, before, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	versions := []PurchaseReturnVersion{}
	var latest int64
	for rows.Next() {
		var row purchaseReturnVersionRow
		if err := row.scan(rows); err != nil {
			return nil, 0, err
		}
		latest = row.latest
		if len(versions) == 0 || versions[len(versions)-1].PurchaseReturn.Version != row.n {
			versions = append(versions, row.version(id))
		}
		row.addLine(&versions[len(versions)-1])
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return versions, latest, nil
}

// purchaseReturnVersionRow is one row of purchase_return_versions.sql: one
// line of a version, with the version's header.
type purchaseReturnVersionRow struct {
	n, latest                                          int64
	purchaseID                                         int64
	note                                               sql.NullString
	voided                                             sql.NullInt64
	headerVersion, created, updated                    int64
	prevHeaderVersion                                  sql.NullInt64
	prevNote                                           sql.NullString
	prevVoided                                         sql.NullInt64
	userID, at, madeByID                               sql.NullInt64
	via, action, madeByName                            sql.NullString
	byResource, byVia, byAction                        sql.NullString
	byID, byVersion, byUserID, byAt                    sql.NullInt64
	lineNo, purchaseLineNo, itemID, quantity, unitCost sql.NullInt64
	lineVersion, removed, lineUpdated                  sql.NullInt64
	prevLineVersion, prevQuantity, prevRemoved         sql.NullInt64
	itemSKU, itemName                                  sql.NullString
}

func (r *purchaseReturnVersionRow) scan(rows *sql.Rows) error {
	return rows.Scan(&r.n, &r.latest,
		&r.purchaseID, &r.note, &r.voided, &r.headerVersion, &r.created, &r.updated,
		&r.prevHeaderVersion, &r.prevNote, &r.prevVoided,
		&r.userID, &r.via, &r.at, &r.action, &r.madeByID, &r.madeByName,
		&r.byResource, &r.byID, &r.byVersion, &r.byUserID, &r.byVia, &r.byAt, &r.byAction,
		&r.lineNo, &r.purchaseLineNo, &r.itemID, &r.quantity, &r.unitCost, &r.lineVersion, &r.removed,
		&r.lineUpdated, &r.prevLineVersion, &r.prevQuantity, &r.prevRemoved,
		&r.itemSKU, &r.itemName)
}

// version is the version of return id the row's header columns hold, with
// no line yet.
func (r *purchaseReturnVersionRow) version(id int64) PurchaseReturnVersion {
	ret := PurchaseReturn{
		ID: id, PurchaseID: r.purchaseID, Note: r.note.String, Lines: []PurchaseReturnLine{}, Version: r.n,
		CreatedAt: time.UnixMilli(r.created), MadeByID: r.madeByID.Int64, MadeByName: r.madeByName.String,
	}
	if r.voided.Valid {
		ret.VoidedAt = time.UnixMilli(r.voided.Int64)
	}
	v := PurchaseReturnVersion{
		PurchaseReturn: ret,
		Action:         versionAction(r.userID, r.via, r.action, r.at),
		Header:         []FieldChange{},
		Lines:          []LineChange{},
	}
	if by := versionAction(r.byUserID, r.byVia, r.byAction, r.byAt); by != nil {
		v.By = &RecostBy{Resource: r.byResource.String, ResourceID: r.byID.Int64, Version: r.byVersion.Int64, Action: *by}
	}
	if r.headerVersion != r.n {
		return v
	}
	v.PurchaseReturn.UpdatedAt = time.UnixMilli(r.updated)
	if r.prevHeaderVersion.Valid {
		v.Header = appendText(v.Header, "note", r.prevNote, r.note)
		v.Header = appendTime(v.Header, "voided_at", r.prevVoided, r.voided)
	}
	return v
}

// addLine adds the row's line to v: to its return when it is live, and to
// its changes when the version wrote it.
func (r *purchaseReturnVersionRow) addLine(v *PurchaseReturnVersion) {
	if !r.lineNo.Valid {
		return // a version that holds no line
	}
	isRemoved := r.removed.Valid
	if !isRemoved {
		// A returned quantity is at most its purchase line's, whose cost is
		// held within the limit of a line, so this cannot overflow.
		total := r.quantity.Int64 * r.unitCost.Int64
		v.PurchaseReturn.Lines = append(v.PurchaseReturn.Lines, PurchaseReturnLine{
			LineNo: r.lineNo.Int64, PurchaseLineNo: r.purchaseLineNo.Int64, ItemID: r.itemID.Int64,
			Quantity: r.quantity.Int64, UnitCost: r.unitCost.Int64, LineTotal: total,
			Version: r.lineVersion.Int64,
		})
		v.PurchaseReturn.Total += total
	}
	if r.lineVersion.Int64 != r.n {
		return
	}
	if updated := time.UnixMilli(r.lineUpdated.Int64); updated.After(v.PurchaseReturn.UpdatedAt) {
		v.PurchaseReturn.UpdatedAt = updated
	}
	c := LineChange{
		LineNo: r.lineNo.Int64, ItemID: r.itemID.Int64, ItemSKU: r.itemSKU.String, ItemName: r.itemName.String,
		Kind:   lineKind(r.prevLineVersion, r.prevRemoved.Valid, isRemoved),
		Fields: []FieldChange{},
	}
	if c.Kind == LineChanged {
		c.Fields = appendCount(c.Fields, "quantity", r.prevQuantity.Int64, r.quantity.Int64)
	}
	v.Lines = append(v.Lines, c)
}
