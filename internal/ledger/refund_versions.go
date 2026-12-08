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
	//go:embed queries/refund_versions.sql
	refundVersionsSQL string
	//go:embed queries/count_refund_versions.sql
	countRefundVersionsSQL string
)

// RefundVersion is a refund as one version held it, what that version
// changed and the action that made it, nil when none was recorded.
//
// Refund.Version is the version, and Refund.UpdatedAt the latest time a row
// of it was written. Refund.Lines holds only the lines live at it, each
// priced at its sale line's unit price as it is now, and Total is theirs.
// Header lists the header fields the version changed and Lines the lines it
// added, removed or changed, in line order; a changed line's field is its
// quantity. The first version changes no field and adds every line. No cost
// is shown.
type RefundVersion struct {
	Refund Refund
	Action *catalog.VersionAction
	// By names the void or the restore of the refund's sale that made a
	// version no action of its own made, and is nil for any other version.
	By     *RecostBy
	Header []FieldChange
	Lines  []LineChange
}

// Versions returns a page of refund id's versions, newest first, and how
// many it has in all. An unknown refund gets ErrNoRefund. The count and the
// page are separate reads, as List's are.
func (r *Refunds) Versions(ctx context.Context, id int64, offset, limit int) ([]RefundVersion, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("read refund versions: offset %d and limit %d are out of range", offset, limit)
	}
	total, err := r.countVersions(ctx, id)
	if err != nil {
		return nil, 0, fmt.Errorf("read refund %d versions: %w", id, err)
	}
	versions, _, err := r.versionPage(ctx, id, 0, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("read refund %d versions: %w", id, err)
	}
	return versions, total, nil
}

// VersionsBefore returns up to limit of refund id's versions below before,
// newest first, or from the newest when before is 0. An unknown refund gets
// ErrNoRefund.
func (r *Refunds) VersionsBefore(ctx context.Context, id, before int64, limit int) ([]RefundVersion, error) {
	if before < 0 || limit < 1 {
		return nil, fmt.Errorf("read refund versions: before %d and limit %d are out of range", before, limit)
	}
	versions, _, err := r.versionPage(ctx, id, before, limit, 0)
	if err != nil {
		return nil, fmt.Errorf("read refund %d versions: %w", id, err)
	}
	if len(versions) == 0 {
		if _, err := r.countVersions(ctx, id); err != nil {
			return nil, fmt.Errorf("read refund %d versions: %w", id, err)
		}
	}
	return versions, nil
}

// Version returns version n of refund id, the version before it, or nil when
// n is the first, and the refund's current version. An unknown refund gets
// ErrNoRefund, and a version below 1 or above the current one ErrNoVersion.
// Both versions come from one statement.
func (r *Refunds) Version(ctx context.Context, id, n int64) (RefundVersion, *RefundVersion, int64, error) {
	cur, prev, latest, err := r.version(ctx, id, n)
	if err != nil {
		return RefundVersion{}, nil, 0, fmt.Errorf("read refund %d version %d: %w", id, n, err)
	}
	return cur, prev, latest, nil
}

func (r *Refunds) version(ctx context.Context, id, n int64) (RefundVersion, *RefundVersion, int64, error) {
	// The two versions below n+1 are n and the one before it. A version
	// below 1 reads below 1, where there is none.
	versions, latest, err := r.versionPage(ctx, id, max(n, 0)+1, 2, 0)
	if err != nil {
		return RefundVersion{}, nil, 0, err
	}
	if len(versions) == 0 {
		if _, err := r.countVersions(ctx, id); err != nil {
			return RefundVersion{}, nil, 0, err
		}
		return RefundVersion{}, nil, 0, ErrNoVersion
	}
	// Above the current version, the page starts at the current one.
	if versions[0].Refund.Version != n {
		return RefundVersion{}, nil, 0, ErrNoVersion
	}
	if len(versions) == 1 {
		return versions[0], nil, latest, nil
	}
	return versions[0], &versions[1], latest, nil
}

func (r *Refunds) countVersions(ctx context.Context, id int64) (int, error) {
	var total int
	err := r.db.QueryRowContext(ctx, countRefundVersionsSQL, id).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoRefund
	}
	return total, err
}

// versionPage reads up to limit of refund id's versions below before, or
// from the newest when before is 0, after skipping offset, newest first, in
// one statement, and the refund's current version, 0 when the page is empty.
func (r *Refunds) versionPage(ctx context.Context, id, before int64, limit, offset int) ([]RefundVersion, int64, error) {
	rows, err := r.db.QueryContext(ctx, refundVersionsSQL, id, before, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	versions := []RefundVersion{}
	var latest int64
	for rows.Next() {
		var row refundVersionRow
		if err := row.scan(rows); err != nil {
			return nil, 0, err
		}
		latest = row.latest
		if len(versions) == 0 || versions[len(versions)-1].Refund.Version != row.n {
			versions = append(versions, row.version(id))
		}
		row.addLine(&versions[len(versions)-1])
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return versions, latest, nil
}

// refundVersionRow is one row of refund_versions.sql: one line of a version,
// with the version's header.
type refundVersionRow struct {
	n, latest                                       int64
	saleID                                          int64
	note                                            sql.NullString
	voided                                          sql.NullInt64
	headerVersion, created, updated                 int64
	prevHeaderVersion                               sql.NullInt64
	prevNote                                        sql.NullString
	prevVoided                                      sql.NullInt64
	userID, at, madeByID                            sql.NullInt64
	via, action, madeByName                         sql.NullString
	byResource, byVia, byAction                     sql.NullString
	byID, byVersion, byUserID, byAt                 sql.NullInt64
	lineNo, saleLineNo, itemID, quantity, unitPrice sql.NullInt64
	lineVersion, removed, lineUpdated               sql.NullInt64
	prevLineVersion, prevQuantity, prevRemoved      sql.NullInt64
	itemSKU, itemName                               sql.NullString
}

func (r *refundVersionRow) scan(rows *sql.Rows) error {
	return rows.Scan(&r.n, &r.latest,
		&r.saleID, &r.note, &r.voided, &r.headerVersion, &r.created, &r.updated,
		&r.prevHeaderVersion, &r.prevNote, &r.prevVoided,
		&r.userID, &r.via, &r.at, &r.action, &r.madeByID, &r.madeByName,
		&r.byResource, &r.byID, &r.byVersion, &r.byUserID, &r.byVia, &r.byAt, &r.byAction,
		&r.lineNo, &r.saleLineNo, &r.itemID, &r.quantity, &r.unitPrice, &r.lineVersion, &r.removed,
		&r.lineUpdated, &r.prevLineVersion, &r.prevQuantity, &r.prevRemoved,
		&r.itemSKU, &r.itemName)
}

// version is the version of refund id the row's header columns hold, with no
// line yet.
func (r *refundVersionRow) version(id int64) RefundVersion {
	refund := Refund{
		ID: id, SaleID: r.saleID, Note: r.note.String, Lines: []RefundLine{}, Version: r.n,
		CreatedAt: time.UnixMilli(r.created), MadeByID: r.madeByID.Int64, MadeByName: r.madeByName.String,
	}
	if r.voided.Valid {
		refund.VoidedAt = time.UnixMilli(r.voided.Int64)
	}
	v := RefundVersion{
		Refund: refund,
		Action: versionAction(r.userID, r.via, r.action, r.at),
		Header: []FieldChange{},
		Lines:  []LineChange{},
	}
	if by := versionAction(r.byUserID, r.byVia, r.byAction, r.byAt); by != nil {
		v.By = &RecostBy{Resource: r.byResource.String, ResourceID: r.byID.Int64, Version: r.byVersion.Int64, Action: *by}
	}
	if r.headerVersion != r.n {
		return v
	}
	v.Refund.UpdatedAt = time.UnixMilli(r.updated)
	if r.prevHeaderVersion.Valid {
		v.Header = appendText(v.Header, "note", r.prevNote, r.note)
		v.Header = appendTime(v.Header, "voided_at", r.prevVoided, r.voided)
	}
	return v
}

// addLine adds the row's line to v: to its refund when it is live, and to
// its changes when the version wrote it.
func (r *refundVersionRow) addLine(v *RefundVersion) {
	if !r.lineNo.Valid {
		return // a version that holds no line
	}
	isRemoved := r.removed.Valid
	if !isRemoved {
		// A refunded quantity is at most its sale line's, whose total was
		// checked within the limit of a line, so this cannot overflow.
		total := r.quantity.Int64 * r.unitPrice.Int64
		v.Refund.Lines = append(v.Refund.Lines, RefundLine{
			LineNo: r.lineNo.Int64, SaleLineNo: r.saleLineNo.Int64, ItemID: r.itemID.Int64,
			Quantity: r.quantity.Int64, UnitPrice: r.unitPrice.Int64, LineTotal: total,
			Version: r.lineVersion.Int64,
		})
		v.Refund.Total += total
	}
	if r.lineVersion.Int64 != r.n {
		return
	}
	if updated := time.UnixMilli(r.lineUpdated.Int64); updated.After(v.Refund.UpdatedAt) {
		v.Refund.UpdatedAt = updated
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
