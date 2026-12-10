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
	//go:embed queries/waste_versions.sql
	wasteVersionsSQL string
	//go:embed queries/count_waste_versions.sql
	countWasteVersionsSQL string
)

// WasteVersion is a waste as one version held it, what that version changed
// and the action that made it, nil when none was recorded. A version a
// re-costing made has no action of its own: RecostBy names the action whose
// cascade made it, and is nil for any other version.
//
// Waste.Version is the version, and Waste.UpdatedAt the latest time a row of
// it was written. Waste.Lines holds only the lines live at it, and TotalCost
// is theirs. LastChangedByID is the user of Action, 0 when it is nil. Header
// lists the header fields the version changed, a void and a restore among them
// as voided_at, and Lines the lines it added, removed or changed, in line
// order, each with its cost before and after; the first version changes no
// field and adds every line.
type WasteVersion struct {
	Waste    Waste
	Action   *catalog.VersionAction
	RecostBy *RecostBy
	Header   []FieldChange
	Lines    []WasteLineChange
}

// Versions returns a page of waste id's versions, newest first, and how many
// it has in all. An unknown waste gets ErrNoWaste. The count and the page are
// separate reads, as List's are.
func (w *Wastes) Versions(ctx context.Context, id int64, offset, limit int) ([]WasteVersion, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("read waste versions: offset %d and limit %d are out of range", offset, limit)
	}
	total, err := w.countVersions(ctx, id)
	if err != nil {
		return nil, 0, fmt.Errorf("read waste %d versions: %w", id, err)
	}
	versions, _, err := w.versionPage(ctx, id, 0, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("read waste %d versions: %w", id, err)
	}
	return versions, total, nil
}

// VersionsBefore returns up to limit of waste id's versions below before,
// newest first, or from the newest when before is 0. An unknown waste gets
// ErrNoWaste.
func (w *Wastes) VersionsBefore(ctx context.Context, id, before int64, limit int) ([]WasteVersion, error) {
	if before < 0 || limit < 1 {
		return nil, fmt.Errorf("read waste versions: before %d and limit %d are out of range", before, limit)
	}
	versions, _, err := w.versionPage(ctx, id, before, limit, 0)
	if err != nil {
		return nil, fmt.Errorf("read waste %d versions: %w", id, err)
	}
	if len(versions) == 0 {
		if _, err := w.countVersions(ctx, id); err != nil {
			return nil, fmt.Errorf("read waste %d versions: %w", id, err)
		}
	}
	return versions, nil
}

// Version returns version n of waste id, the version before it, or nil when n
// is the first, and the waste's current version. An unknown waste gets
// ErrNoWaste, and a version below 1 or above the current one ErrNoVersion.
// Both versions come from one statement.
func (w *Wastes) Version(ctx context.Context, id, n int64) (WasteVersion, *WasteVersion, int64, error) {
	cur, prev, latest, err := w.version(ctx, id, n)
	if err != nil {
		return WasteVersion{}, nil, 0, fmt.Errorf("read waste %d version %d: %w", id, n, err)
	}
	return cur, prev, latest, nil
}

func (w *Wastes) version(ctx context.Context, id, n int64) (WasteVersion, *WasteVersion, int64, error) {
	// The two versions below n+1 are n and the one before it. A version
	// below 1 reads below 1, where there is none.
	versions, latest, err := w.versionPage(ctx, id, max(n, 0)+1, 2, 0)
	if err != nil {
		return WasteVersion{}, nil, 0, err
	}
	if len(versions) == 0 {
		if _, err := w.countVersions(ctx, id); err != nil {
			return WasteVersion{}, nil, 0, err
		}
		return WasteVersion{}, nil, 0, ErrNoVersion
	}
	// Above the current version, the page starts at the current one.
	if versions[0].Waste.Version != n {
		return WasteVersion{}, nil, 0, ErrNoVersion
	}
	if len(versions) == 1 {
		return versions[0], nil, latest, nil
	}
	return versions[0], &versions[1], latest, nil
}

func (w *Wastes) countVersions(ctx context.Context, id int64) (int, error) {
	var total int
	err := w.db.QueryRowContext(ctx, countWasteVersionsSQL, id).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoWaste
	}
	return total, err
}

// versionPage reads up to limit of waste id's versions below before, or from
// the newest when before is 0, after skipping offset, newest first, in one
// statement, and the waste's current version, 0 when the page is empty.
func (w *Wastes) versionPage(ctx context.Context, id, before int64, limit, offset int) ([]WasteVersion, int64, error) {
	rows, err := w.db.QueryContext(ctx, wasteVersionsSQL, id, before, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	versions := []WasteVersion{}
	var latest int64
	for rows.Next() {
		var r wasteVersionRow
		if err := r.scan(rows); err != nil {
			return nil, 0, err
		}
		latest = r.latest
		if len(versions) == 0 || versions[len(versions)-1].Waste.Version != r.n {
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

// wasteVersionRow is one row of waste_versions.sql: one line of a version,
// with the version's header.
type wasteVersionRow struct {
	n, latest                                                int64
	note                                                     sql.NullString
	voided                                                   sql.NullInt64
	headerVersion, created, updated                          int64
	prevHeaderVersion                                        sql.NullInt64
	prevNote                                                 sql.NullString
	prevVoided                                               sql.NullInt64
	userID, at, madeByID                                     sql.NullInt64
	via, action, madeByName                                  sql.NullString
	recostResource, recostVia, recostAction                  sql.NullString
	recostID, recostVersion, recostUserID, recostAt          sql.NullInt64
	isRecost                                                 sql.NullBool
	lineID, lineNo, itemID, quantity, lineCost               sql.NullInt64
	cause                                                    sql.NullString
	lineVersion, removed, lineCreated, lineUpdated           sql.NullInt64
	prevLineVersion, prevQuantity, prevLineCost, prevRemoved sql.NullInt64
	itemSKU, itemName, itemUnit, currencyCode                sql.NullString
	currencyExponent                                         sql.NullInt64
}

func (r *wasteVersionRow) scan(rows *sql.Rows) error {
	return rows.Scan(&r.n, &r.latest,
		&r.note, &r.voided, &r.headerVersion, &r.created, &r.updated,
		&r.prevHeaderVersion, &r.prevNote, &r.prevVoided,
		&r.userID, &r.via, &r.at, &r.action, &r.madeByID, &r.madeByName,
		&r.recostResource, &r.recostID, &r.recostVersion, &r.recostUserID, &r.recostVia, &r.recostAt, &r.recostAction,
		&r.isRecost,
		&r.lineID, &r.lineNo, &r.itemID, &r.quantity, &r.lineCost, &r.cause, &r.lineVersion, &r.removed,
		&r.lineCreated, &r.lineUpdated,
		&r.prevLineVersion, &r.prevQuantity, &r.prevLineCost, &r.prevRemoved,
		&r.itemSKU, &r.itemName, &r.itemUnit,
		&r.currencyCode, &r.currencyExponent)
}

// version is the version of waste id the row's header columns hold, with no
// line yet.
func (r *wasteVersionRow) version(id int64) WasteVersion {
	w := Waste{
		ID: id, Note: r.note.String, Lines: []WasteLine{}, Version: r.n, CreatedAt: time.UnixMilli(r.created),
		MadeByID: r.madeByID.Int64, MadeByName: r.madeByName.String, LastChangedByID: r.userID.Int64,
	}
	if r.voided.Valid {
		w.VoidedAt = time.UnixMilli(r.voided.Int64)
	}
	v := WasteVersion{
		Waste:  w,
		Action: versionAction(r.userID, r.via, r.action, r.at),
		Header: []FieldChange{},
		Lines:  []WasteLineChange{},
	}
	if by := versionAction(r.recostUserID, r.recostVia, r.recostAction, r.recostAt); by != nil {
		v.RecostBy = &RecostBy{
			Resource: r.recostResource.String, ResourceID: r.recostID.Int64, Version: r.recostVersion.Int64, Action: *by,
			IsCascade: r.isRecost.Bool,
		}
	}
	if r.headerVersion != r.n {
		return v
	}
	v.Waste.UpdatedAt = time.UnixMilli(r.updated)
	if r.prevHeaderVersion.Valid {
		v.Header = appendText(v.Header, "note", r.prevNote, r.note)
		v.Header = appendTime(v.Header, "voided_at", r.prevVoided, r.voided)
	}
	return v
}

// addLine adds the row's line to v: to its waste when it is live, and to its
// changes when the version wrote it.
func (r *wasteVersionRow) addLine(v *WasteVersion) error {
	if !r.lineID.Valid {
		return nil // a version that holds no line
	}
	isRemoved := r.removed.Valid
	if !isRemoved {
		v.Waste.Lines = append(v.Waste.Lines, WasteLine{
			ID: r.lineID.Int64, LineNo: r.lineNo.Int64, ItemID: r.itemID.Int64,
			ItemSKU: r.itemSKU.String, ItemName: r.itemName.String, ItemUnit: r.itemUnit.String,
			Quantity: r.quantity.Int64, LineCost: r.lineCost.Int64, Cause: r.cause.String, Version: r.lineVersion.Int64,
			CreatedAt: time.UnixMilli(r.lineCreated.Int64), UpdatedAt: time.UnixMilli(r.lineUpdated.Int64),
		})
		v.Waste.TotalCost += r.lineCost.Int64
	}
	if r.lineVersion.Int64 != r.n {
		return nil
	}
	if updated := time.UnixMilli(r.lineUpdated.Int64); updated.After(v.Waste.UpdatedAt) {
		v.Waste.UpdatedAt = updated
	}
	c := WasteLineChange{LineChange: LineChange{
		LineNo: r.lineNo.Int64, ItemID: r.itemID.Int64, ItemSKU: r.itemSKU.String, ItemName: r.itemName.String,
		Kind:   lineKind(r.prevLineVersion, r.prevRemoved.Valid, isRemoved),
		Fields: []FieldChange{},
	}}
	if c.Kind == LineChanged {
		c.Fields = appendCount(c.Fields, "quantity", r.prevQuantity.Int64, r.quantity.Int64)
	}
	if cur := currencyOf(r.currencyCode, r.currencyExponent); cur != nil {
		if c.Kind != LineAdded {
			c.OldCost = cur.Format(r.prevLineCost.Int64)
		}
		if c.Kind != LineRemoved {
			c.NewCost = cur.Format(r.lineCost.Int64)
		}
	}
	v.Lines = append(v.Lines, c)
	return nil
}
