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
	//go:embed queries/sale_versions.sql
	saleVersionsSQL string
	//go:embed queries/count_sale_versions.sql
	countSaleVersionsSQL string
)

// SaleVersion is a sale as one version held it, what that version changed
// and the action that made it, nil when none was recorded. A version a
// re-costing or a refund made has no action of its own: RecostBy names the
// action whose cascade or refund made it, and is nil for any other version.
//
// Sale.Version is the version, and Sale.UpdatedAt the latest time a row of it
// was written. Sale.Lines holds only the lines live at it, and Total is
// theirs. LastChangedByID is the user of Action, 0 when it is nil. Header
// lists the header fields the version changed and Lines the lines it added,
// removed or changed, in line order; the first version changes no field and
// adds every line. A changed line shows its quantity, its refunded count and
// its unit price where they change. What a line's goods cost is never shown:
// a re-costed line is changed with CostChanged true.
type SaleVersion struct {
	Sale     Sale
	Action   *catalog.VersionAction
	RecostBy *RecostBy
	Header   []FieldChange
	Lines    []LineChange
}

// Versions returns a page of sale id's versions, newest first, and how many
// it has in all. An unknown sale gets ErrNoSale. The count and the page are
// separate reads, as List's are.
func (s *Sales) Versions(ctx context.Context, id int64, offset, limit int) ([]SaleVersion, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("read sale versions: offset %d and limit %d are out of range", offset, limit)
	}
	total, err := s.countVersions(ctx, id)
	if err != nil {
		return nil, 0, fmt.Errorf("read sale %d versions: %w", id, err)
	}
	versions, _, err := s.versionPage(ctx, id, 0, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("read sale %d versions: %w", id, err)
	}
	return versions, total, nil
}

// VersionsBefore returns up to limit of sale id's versions below before,
// newest first, or from the newest when before is 0. An unknown sale gets
// ErrNoSale.
func (s *Sales) VersionsBefore(ctx context.Context, id, before int64, limit int) ([]SaleVersion, error) {
	if before < 0 || limit < 1 {
		return nil, fmt.Errorf("read sale versions: before %d and limit %d are out of range", before, limit)
	}
	versions, _, err := s.versionPage(ctx, id, before, limit, 0)
	if err != nil {
		return nil, fmt.Errorf("read sale %d versions: %w", id, err)
	}
	if len(versions) == 0 {
		if _, err := s.countVersions(ctx, id); err != nil {
			return nil, fmt.Errorf("read sale %d versions: %w", id, err)
		}
	}
	return versions, nil
}

// Version returns version n of sale id, the version before it, or nil when n
// is the first, and the sale's current version. An unknown sale gets
// ErrNoSale, and a version below 1 or above the current one ErrNoVersion.
// Both versions come from one statement.
func (s *Sales) Version(ctx context.Context, id, n int64) (SaleVersion, *SaleVersion, int64, error) {
	cur, prev, latest, err := s.version(ctx, id, n)
	if err != nil {
		return SaleVersion{}, nil, 0, fmt.Errorf("read sale %d version %d: %w", id, n, err)
	}
	return cur, prev, latest, nil
}

func (s *Sales) version(ctx context.Context, id, n int64) (SaleVersion, *SaleVersion, int64, error) {
	// The two versions below n+1 are n and the one before it. A version
	// below 1 reads below 1, where there is none.
	versions, latest, err := s.versionPage(ctx, id, max(n, 0)+1, 2, 0)
	if err != nil {
		return SaleVersion{}, nil, 0, err
	}
	if len(versions) == 0 {
		if _, err := s.countVersions(ctx, id); err != nil {
			return SaleVersion{}, nil, 0, err
		}
		return SaleVersion{}, nil, 0, ErrNoVersion
	}
	// Above the current version, the page starts at the current one.
	if versions[0].Sale.Version != n {
		return SaleVersion{}, nil, 0, ErrNoVersion
	}
	if len(versions) == 1 {
		return versions[0], nil, latest, nil
	}
	return versions[0], &versions[1], latest, nil
}

func (s *Sales) countVersions(ctx context.Context, id int64) (int, error) {
	var total int
	err := s.db.QueryRowContext(ctx, countSaleVersionsSQL, id).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoSale
	}
	return total, err
}

// versionPage reads up to limit of sale id's versions below before, or from
// the newest when before is 0, after skipping offset, newest first, in one
// statement, and the sale's current version, 0 when the page is empty.
func (s *Sales) versionPage(ctx context.Context, id, before int64, limit, offset int) ([]SaleVersion, int64, error) {
	rows, err := s.db.QueryContext(ctx, saleVersionsSQL, id, before, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	versions := []SaleVersion{}
	var latest int64
	for rows.Next() {
		var r saleVersionRow
		if err := r.scan(rows); err != nil {
			return nil, 0, err
		}
		latest = r.latest
		if len(versions) == 0 || versions[len(versions)-1].Sale.Version != r.n {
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

// saleVersionRow is one row of sale_versions.sql: one line of a version, with
// the version's header.
type saleVersionRow struct {
	n, latest                                                 int64
	client, reference, note                                   sql.NullString
	voided                                                    sql.NullInt64
	headerVersion, created, updated                           int64
	prevHeaderVersion                                         sql.NullInt64
	prevClient, prevReference, prevNote                       sql.NullString
	prevVoided                                                sql.NullInt64
	userID, at, madeByID                                      sql.NullInt64
	via, action, madeByName                                   sql.NullString
	recostResource, recostVia, recostAction                   sql.NullString
	recostID, recostVersion, recostUserID, recostAt           sql.NullInt64
	recostParentID                                            sql.NullInt64
	isRecost                                                  sql.NullBool
	lineID, lineNo, itemID, quantity, refunded, unitPrice     sql.NullInt64
	cause                                                     sql.NullString
	lineVersion, removed, lineCreated, lineUpdated            sql.NullInt64
	prevLineVersion, prevQuantity, prevUnitPrice, prevRemoved sql.NullInt64
	prevRefunded                                              sql.NullInt64
	isCostChanged                                             sql.NullBool
	itemSKU, itemName, itemUnit, currencyCode                 sql.NullString
	currencyExponent                                          sql.NullInt64
}

func (r *saleVersionRow) scan(rows *sql.Rows) error {
	return rows.Scan(&r.n, &r.latest,
		&r.client, &r.reference, &r.note, &r.voided, &r.headerVersion, &r.created, &r.updated,
		&r.prevHeaderVersion, &r.prevClient, &r.prevReference, &r.prevNote, &r.prevVoided,
		&r.userID, &r.via, &r.at, &r.action, &r.madeByID, &r.madeByName,
		&r.recostResource, &r.recostID, &r.recostVersion, &r.recostUserID, &r.recostVia, &r.recostAt, &r.recostAction,
		&r.recostParentID, &r.isRecost,
		&r.lineID, &r.lineNo, &r.itemID, &r.quantity, &r.refunded, &r.unitPrice, &r.cause, &r.lineVersion, &r.removed,
		&r.lineCreated, &r.lineUpdated,
		&r.prevLineVersion, &r.prevQuantity, &r.prevRefunded, &r.prevUnitPrice, &r.prevRemoved, &r.isCostChanged,
		&r.itemSKU, &r.itemName, &r.itemUnit,
		&r.currencyCode, &r.currencyExponent)
}

// version is the version of sale id the row's header columns hold, with no
// line yet.
func (r *saleVersionRow) version(id int64) SaleVersion {
	s := Sale{
		ID: id, Client: r.client.String, Reference: r.reference.String, Note: r.note.String,
		Lines: []SaleLine{}, Version: r.n, CreatedAt: time.UnixMilli(r.created),
		MadeByID: r.madeByID.Int64, MadeByName: r.madeByName.String, LastChangedByID: r.userID.Int64,
	}
	if r.voided.Valid {
		s.VoidedAt = time.UnixMilli(r.voided.Int64)
	}
	v := SaleVersion{
		Sale:   s,
		Action: versionAction(r.userID, r.via, r.action, r.at),
		Header: []FieldChange{},
		Lines:  []LineChange{},
	}
	if by := versionAction(r.recostUserID, r.recostVia, r.recostAction, r.recostAt); by != nil {
		v.RecostBy = &RecostBy{
			Resource: r.recostResource.String, ResourceID: r.recostID.Int64, Version: r.recostVersion.Int64, Action: *by,
			ParentID: r.recostParentID.Int64, IsCascade: r.isRecost.Bool,
		}
	}
	if r.headerVersion != r.n {
		return v
	}
	v.Sale.UpdatedAt = time.UnixMilli(r.updated)
	if r.prevHeaderVersion.Valid {
		v.Header = appendText(v.Header, "client", r.prevClient, r.client)
		v.Header = appendText(v.Header, "reference", r.prevReference, r.reference)
		v.Header = appendText(v.Header, "note", r.prevNote, r.note)
		v.Header = appendTime(v.Header, "voided_at", r.prevVoided, r.voided)
	}
	return v
}

// addLine adds the row's line to v: to its sale when it is live, and to its
// changes when the version wrote it.
func (r *saleVersionRow) addLine(v *SaleVersion) error {
	if !r.lineID.Valid {
		return nil // a version that holds no line
	}
	isRemoved := r.removed.Valid
	if !isRemoved {
		v.Sale.Lines = append(v.Sale.Lines, SaleLine{
			ID: r.lineID.Int64, LineNo: r.lineNo.Int64, ItemID: r.itemID.Int64,
			ItemSKU: r.itemSKU.String, ItemName: r.itemName.String, ItemUnit: r.itemUnit.String,
			Quantity: r.quantity.Int64, Refunded: r.refunded.Int64, UnitPrice: r.unitPrice.Int64,
			Cause: r.cause.String, Version: r.lineVersion.Int64,
			CreatedAt: time.UnixMilli(r.lineCreated.Int64), UpdatedAt: time.UnixMilli(r.lineUpdated.Int64),
		})
		v.Sale.Total += r.quantity.Int64 * r.unitPrice.Int64
	}
	if r.lineVersion.Int64 != r.n {
		return nil
	}
	if updated := time.UnixMilli(r.lineUpdated.Int64); updated.After(v.Sale.UpdatedAt) {
		v.Sale.UpdatedAt = updated
	}
	c := LineChange{
		LineNo: r.lineNo.Int64, ItemID: r.itemID.Int64, ItemSKU: r.itemSKU.String, ItemName: r.itemName.String,
		Kind:   lineKind(r.prevLineVersion, r.prevRemoved.Valid, isRemoved),
		Fields: []FieldChange{},
	}
	if c.Kind == LineChanged {
		c.Fields = appendCount(c.Fields, "quantity", r.prevQuantity.Int64, r.quantity.Int64)
		c.Fields = appendCount(c.Fields, "refunded", r.prevRefunded.Int64, r.refunded.Int64)
		fields, err := appendMoney(c.Fields, "unit_price", r.prevUnitPrice.Int64, r.unitPrice.Int64,
			currencyOf(r.currencyCode, r.currencyExponent))
		if err != nil {
			return fmt.Errorf("line %d: %w", c.LineNo, err)
		}
		c.Fields = fields
		c.CostChanged = r.isCostChanged.Bool
	}
	v.Lines = append(v.Lines, c)
	return nil
}
