package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
)

var (
	//go:embed queries/stocktake_versions.sql
	stocktakeVersionsSQL string
	//go:embed queries/count_stocktake_versions.sql
	countStocktakeVersionsSQL string
)

// StocktakeVersion is a stocktake as one version held it, what that version
// changed and the action that made it, nil when none was recorded. A version a
// re-costing made has no action of its own: RecostBy names the action whose
// cascade made it, and is nil for any other version. A stocktake shows no cost,
// so the marker only says a cost was recalculated and changes no field.
//
// Stocktake.Version is the version, and Stocktake.UpdatedAt the latest time a
// row of it was written. Stocktake.Lines holds only the lines live at it.
// LastChangedByID is the user of Action, 0 when it is nil. Header lists the
// header fields the version changed, a void and a restore among them as
// voided_at, and Lines the lines it added, removed or changed, in line order,
// each with its counts and its typed unit cost before and after; a line only
// re-costed is left out, and the first version changes no field and adds every
// line.
type StocktakeVersion struct {
	Stocktake Stocktake
	Action    *catalog.VersionAction
	RecostBy  *RecostBy
	Header    []FieldChange
	Lines     []StocktakeLineChange
}

// Versions returns a page of stocktake id's versions, newest first, and how
// many it has in all. An unknown stocktake gets ErrNoStocktake. The count and
// the page are separate reads, as List's are.
func (s *Stocktakes) Versions(ctx context.Context, id int64, offset, limit int) ([]StocktakeVersion, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("read stocktake versions: offset %d and limit %d are out of range", offset, limit)
	}
	total, err := s.countVersions(ctx, id)
	if err != nil {
		return nil, 0, fmt.Errorf("read stocktake %d versions: %w", id, err)
	}
	versions, _, err := s.versionPage(ctx, id, 0, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("read stocktake %d versions: %w", id, err)
	}
	return versions, total, nil
}

// VersionsBefore returns up to limit of stocktake id's versions below before,
// newest first, or from the newest when before is 0. An unknown stocktake gets
// ErrNoStocktake.
func (s *Stocktakes) VersionsBefore(ctx context.Context, id, before int64, limit int) ([]StocktakeVersion, error) {
	if before < 0 || limit < 1 {
		return nil, fmt.Errorf("read stocktake versions: before %d and limit %d are out of range", before, limit)
	}
	versions, _, err := s.versionPage(ctx, id, before, limit, 0)
	if err != nil {
		return nil, fmt.Errorf("read stocktake %d versions: %w", id, err)
	}
	if len(versions) == 0 {
		if _, err := s.countVersions(ctx, id); err != nil {
			return nil, fmt.Errorf("read stocktake %d versions: %w", id, err)
		}
	}
	return versions, nil
}

// Version returns version n of stocktake id, the version before it, or nil when
// n is the first, and the stocktake's current version. An unknown stocktake
// gets ErrNoStocktake, and a version below 1 or above the current one
// ErrNoVersion. Both versions come from one statement.
func (s *Stocktakes) Version(ctx context.Context, id, n int64) (StocktakeVersion, *StocktakeVersion, int64, error) {
	cur, prev, latest, err := s.version(ctx, id, n)
	if err != nil {
		return StocktakeVersion{}, nil, 0, fmt.Errorf("read stocktake %d version %d: %w", id, n, err)
	}
	return cur, prev, latest, nil
}

func (s *Stocktakes) version(ctx context.Context, id, n int64) (StocktakeVersion, *StocktakeVersion, int64, error) {
	// The two versions below n+1 are n and the one before it. A version
	// below 1 reads below 1, where there is none.
	versions, latest, err := s.versionPage(ctx, id, max(n, 0)+1, 2, 0)
	if err != nil {
		return StocktakeVersion{}, nil, 0, err
	}
	if len(versions) == 0 {
		if _, err := s.countVersions(ctx, id); err != nil {
			return StocktakeVersion{}, nil, 0, err
		}
		return StocktakeVersion{}, nil, 0, ErrNoVersion
	}
	// Above the current version, the page starts at the current one.
	if versions[0].Stocktake.Version != n {
		return StocktakeVersion{}, nil, 0, ErrNoVersion
	}
	if len(versions) == 1 {
		return versions[0], nil, latest, nil
	}
	return versions[0], &versions[1], latest, nil
}

func (s *Stocktakes) countVersions(ctx context.Context, id int64) (int, error) {
	var total int
	err := s.db.QueryRowContext(ctx, countStocktakeVersionsSQL, id).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoStocktake
	}
	return total, err
}

// versionPage reads up to limit of stocktake id's versions below before, or
// from the newest when before is 0, after skipping offset, newest first, in one
// statement, and the stocktake's current version, 0 when the page is empty.
func (s *Stocktakes) versionPage(ctx context.Context, id, before int64, limit, offset int) ([]StocktakeVersion, int64, error) {
	rows, err := s.db.QueryContext(ctx, stocktakeVersionsSQL, id, before, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	versions := []StocktakeVersion{}
	var latest int64
	for rows.Next() {
		var r stocktakeVersionRow
		if err := r.scan(rows); err != nil {
			return nil, 0, err
		}
		latest = r.latest
		if len(versions) == 0 || versions[len(versions)-1].Stocktake.Version != r.n {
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

// stocktakeVersionRow is one row of stocktake_versions.sql: one line of a
// version, with the version's header.
type stocktakeVersionRow struct {
	n, latest                                               int64
	note                                                    sql.NullString
	voided                                                  sql.NullInt64
	headerVersion, created, updated                         int64
	prevHeaderVersion                                       sql.NullInt64
	prevNote                                                sql.NullString
	prevVoided                                              sql.NullInt64
	userID, at, madeByID                                    sql.NullInt64
	via, action, madeByName                                 sql.NullString
	recostResource, recostVia, recostAction                 sql.NullString
	recostID, recostVersion, recostUserID, recostAt         sql.NullInt64
	isRecost                                                sql.NullBool
	lineID, lineNo, itemID, expected, counted, unitCost     sql.NullInt64
	cause                                                   sql.NullString
	lineVersion, removed, lineCreated, lineUpdated          sql.NullInt64
	prevLineVersion, prevCounted, prevUnitCost, prevRemoved sql.NullInt64
	itemSKU, itemName, itemUnit, currencyCode               sql.NullString
	currencyExponent                                        sql.NullInt64
}

func (r *stocktakeVersionRow) scan(rows *sql.Rows) error {
	return rows.Scan(&r.n, &r.latest,
		&r.note, &r.voided, &r.headerVersion, &r.created, &r.updated,
		&r.prevHeaderVersion, &r.prevNote, &r.prevVoided,
		&r.userID, &r.via, &r.at, &r.action, &r.madeByID, &r.madeByName,
		&r.recostResource, &r.recostID, &r.recostVersion, &r.recostUserID, &r.recostVia, &r.recostAt, &r.recostAction,
		&r.isRecost,
		&r.lineID, &r.lineNo, &r.itemID, &r.expected, &r.counted, &r.unitCost, &r.cause, &r.lineVersion, &r.removed,
		&r.lineCreated, &r.lineUpdated,
		&r.prevLineVersion, &r.prevCounted, &r.prevUnitCost, &r.prevRemoved,
		&r.itemSKU, &r.itemName, &r.itemUnit,
		&r.currencyCode, &r.currencyExponent)
}

// version is the version of stocktake id the row's header columns hold, with
// no line yet.
func (r *stocktakeVersionRow) version(id int64) StocktakeVersion {
	s := Stocktake{
		ID: id, Note: r.note.String, Lines: []StocktakeLine{}, Version: r.n, CreatedAt: time.UnixMilli(r.created),
		MadeByID: r.madeByID.Int64, MadeByName: r.madeByName.String, LastChangedByID: r.userID.Int64,
	}
	if r.voided.Valid {
		s.VoidedAt = time.UnixMilli(r.voided.Int64)
	}
	v := StocktakeVersion{
		Stocktake: s,
		Action:    versionAction(r.userID, r.via, r.action, r.at),
		Header:    []FieldChange{},
		Lines:     []StocktakeLineChange{},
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
	v.Stocktake.UpdatedAt = time.UnixMilli(r.updated)
	if r.prevHeaderVersion.Valid {
		v.Header = appendText(v.Header, "note", r.prevNote, r.note)
		v.Header = appendTime(v.Header, "voided_at", r.prevVoided, r.voided)
	}
	return v
}

// unitCostText writes a typed unit cost, NULL as empty, in cur, which is nil
// while no currency is set.
func unitCostText(unitCost sql.NullInt64, cur *currency.Currency) (string, error) {
	if !unitCost.Valid {
		return "", nil
	}
	if cur == nil {
		return "", errNoCurrency
	}
	return cur.Format(unitCost.Int64), nil
}

// addLine adds the row's line to v: to its stocktake when it is live, and to
// its changes when the version wrote it and changed something to show. A line
// that only had its stored cost recalculated shows no change.
func (r *stocktakeVersionRow) addLine(v *StocktakeVersion) error {
	if !r.lineID.Valid {
		return nil // a version that holds no line
	}
	cur := currencyOf(r.currencyCode, r.currencyExponent)
	isRemoved := r.removed.Valid
	newUnitCost, err := unitCostText(r.unitCost, cur)
	if err != nil {
		return fmt.Errorf("line %d: %w", r.lineNo.Int64, err)
	}
	if !isRemoved {
		v.Stocktake.Lines = append(v.Stocktake.Lines, StocktakeLine{
			ID: r.lineID.Int64, LineNo: r.lineNo.Int64, ItemID: r.itemID.Int64,
			SKU: r.itemSKU.String, Name: r.itemName.String, Unit: r.itemUnit.String,
			Expected: r.expected.Int64, Counted: r.counted.Int64, Change: r.counted.Int64 - r.expected.Int64,
			UnitCost: newUnitCost, Cause: r.cause.String, Version: r.lineVersion.Int64,
			CreatedAt: time.UnixMilli(r.lineCreated.Int64), UpdatedAt: time.UnixMilli(r.lineUpdated.Int64),
		})
	}
	if r.lineVersion.Int64 != r.n {
		return nil
	}
	if updated := time.UnixMilli(r.lineUpdated.Int64); updated.After(v.Stocktake.UpdatedAt) {
		v.Stocktake.UpdatedAt = updated
	}
	c := StocktakeLineChange{
		LineChange: LineChange{
			LineNo: r.lineNo.Int64, ItemID: r.itemID.Int64, ItemSKU: r.itemSKU.String, ItemName: r.itemName.String,
			Kind:   lineKind(r.prevLineVersion, r.prevRemoved.Valid, isRemoved),
			Fields: []FieldChange{},
		},
		Expected: r.expected.Int64,
	}
	if c.Kind != LineAdded {
		c.OldCounted = r.prevCounted.Int64
		if c.OldUnitCost, err = unitCostText(r.prevUnitCost, cur); err != nil {
			return fmt.Errorf("line %d: %w", c.LineNo, err)
		}
	}
	if c.Kind != LineRemoved {
		c.NewCounted, c.NewUnitCost = r.counted.Int64, newUnitCost
	}
	if c.Kind == LineChanged {
		c.Fields = appendCount(c.Fields, "counted", r.prevCounted.Int64, r.counted.Int64)
		c.Fields = appendText(c.Fields, "unit_cost", sql.NullString{String: c.OldUnitCost, Valid: true},
			sql.NullString{String: c.NewUnitCost, Valid: true})
	}
	// A restore brings a removed line back, which is a change with no field.
	isRecostOnly := c.Kind == LineChanged && len(c.Fields) == 0 && !r.prevRemoved.Valid
	if isRecostOnly {
		return nil
	}
	v.Lines = append(v.Lines, c)
	return nil
}
