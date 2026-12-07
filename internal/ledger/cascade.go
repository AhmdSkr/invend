package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/timeline.sql
	timelineSQL string
	//go:embed queries/sale_version.sql
	saleVersionSQL string
	//go:embed queries/recost_sale_line.sql
	recostSaleLineSQL string
)

// The kinds of document a timeline row can come from.
const (
	kindPurchase = "purchase"
	kindSale     = "sale"
	kindRefund   = "refund"
)

// recostedEffect is the effect a cascade records on each sale it re-costs.
const recostedEffect = "cost.recosted"

// errStaleCascade means a sale line changed between planning a cascade and
// writing it.
var errStaleCascade = errors.New("a sale line changed since its new cost was worked out")

// timelineRow is one live line of an item's timeline, in ledger order. At is
// its document's date in Unix milliseconds, as stored. Quantity is positive;
// Kind says which way it moves. UnitCost is set on a purchase line, and
// LineCost, what the units taken out cost as stored, on a sale line. A refund
// line has no stored cost; TargetDocumentID and TargetLineNo name the sale
// line it brings units back from, and are set on it alone. A purchase line's
// Quantity is what is left of it after its returns.
type timelineRow struct {
	Kind             string
	DocumentID       int64
	LineNo           int
	At               int64
	Quantity         int64
	UnitCost         int64
	LineCost         int64
	TargetDocumentID int64
	TargetLineNo     int
}

// saleLineKey names a sale line: its sale's ID and its line number.
type saleLineKey struct {
	SaleID int64
	LineNo int
}

// recost is a sale line whose cost a cascade changes from Old to New.
type recost struct {
	SaleID int64
	LineNo int
	Old    int64
	New    int64
}

// cascadePlan is what replaying one item's timeline changes: the sale lines
// to re-cost, in ledger order, and the stock the item ends with.
type cascadePlan struct {
	ItemID  int64
	Recosts []recost
	After   costing.Stock
}

// cascadeAction is the action a cascade is written for, and when, in Unix
// milliseconds.
type cascadeAction struct {
	Rec *audit.Recorded
	Now int64
}

// loadTimeline reads the item's live lines in ledger order, in one
// statement. An item with no lines has an empty timeline.
func loadTimeline(ctx context.Context, q db.Querier, itemID int64) ([]timelineRow, error) {
	rows, err := q.QueryContext(ctx, timelineSQL, itemID)
	if err != nil {
		return nil, fmt.Errorf("read timeline of item %d: %w", itemID, err)
	}
	defer rows.Close()
	out := []timelineRow{}
	for rows.Next() {
		var r timelineRow
		err := rows.Scan(&r.Kind, &r.DocumentID, &r.LineNo, &r.At, &r.Quantity, &r.UnitCost, &r.LineCost, &r.TargetDocumentID, &r.TargetLineNo)
		if err != nil {
			return nil, fmt.Errorf("read timeline of item %d: %w", itemID, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read timeline of item %d: %w", itemID, err)
	}
	return out, nil
}

// costingRows turns the item's timeline rows into the rows costing replays.
// A refund row names the sale row it brings units back of, which must come
// before it; one that does not is an error, as is a row of an unknown kind.
func costingRows(itemID int64, rows []timelineRow) ([]costing.Row, error) {
	in := make([]costing.Row, 0, len(rows))
	// sales holds the index of each sale row seen so far.
	sales := map[saleLineKey]int{}
	for i, r := range rows {
		switch r.Kind {
		case kindPurchase:
			in = append(in, costing.Row{Incoming: true, Quantity: r.Quantity, UnitCost: r.UnitCost})
		case kindSale:
			sales[saleLineKey{SaleID: r.DocumentID, LineNo: r.LineNo}] = i
			in = append(in, costing.Row{Quantity: r.Quantity})
		case kindRefund:
			of, ok := sales[saleLineKey{SaleID: r.TargetDocumentID, LineNo: r.TargetLineNo}]
			if !ok {
				return nil, fmt.Errorf("plan item %d: refund %d names line %d of sale %d, which is not before it", itemID, r.DocumentID, r.TargetLineNo, r.TargetDocumentID)
			}
			in = append(in, costing.Row{Refund: true, Of: of, Quantity: r.Quantity})
		default:
			return nil, fmt.Errorf("plan item %d: unknown kind %q of document %d", itemID, r.Kind, r.DocumentID)
		}
	}
	return in, nil
}

// planCascade replays the item's timeline from no stock and returns the sale
// lines whose stored cost differs from the replayed one, and the stock at the
// end. A refund row brings back units of the sale row it names, which comes
// before it, at its share of that row's replayed cost; it is never re-costed.
// A row that takes the stock below zero is a *ShortfallError, and one that
// takes it over a limit a *TimelineLimitError, each naming that row. rows is
// only read: it is neither changed nor kept.
func planCascade(itemID int64, rows []timelineRow) (cascadePlan, error) {
	in, err := costingRows(itemID, rows)
	if err != nil {
		return cascadePlan{Recosts: []recost{}}, err
	}
	res, err := costing.Replay(in)
	if err != nil {
		return cascadePlan{Recosts: []recost{}}, replayError(itemID, rows, err)
	}
	if len(res.Costs) != len(rows) {
		return cascadePlan{Recosts: []recost{}}, fmt.Errorf("plan item %d: %d costs for %d rows", itemID, len(res.Costs), len(rows))
	}

	recosts := []recost{}
	for i, r := range rows {
		if r.Kind != kindSale || res.Costs[i] == r.LineCost {
			continue
		}
		recosts = append(recosts, recost{SaleID: r.DocumentID, LineNo: r.LineNo, Old: r.LineCost, New: res.Costs[i]})
	}
	return cascadePlan{ItemID: itemID, Recosts: recosts, After: res.Stock}, nil
}

// replayError turns a refused replay of the item's rows into the error that
// names the row that refused it.
func replayError(itemID int64, rows []timelineRow, err error) error {
	se, isShort := errors.AsType[*costing.ShortError](err)
	re, isRowError := errors.AsType[*costing.RowError](err)
	var i int
	switch {
	case isShort:
		i = se.Row
	case isRowError:
		i = re.Row
	default:
		return fmt.Errorf("replay item %d: %w", itemID, err)
	}
	if i < 0 || i >= len(rows) {
		return fmt.Errorf("replay item %d: row %d of %d: %w", itemID, i, len(rows), err)
	}

	r := rows[i]
	at := time.UnixMilli(r.At)
	if isShort {
		return &ShortfallError{
			ItemID: itemID, At: at, Stock: se.Stock,
			DocumentKind: r.Kind, DocumentID: r.DocumentID, LineNo: r.LineNo,
		}
	}
	var limit string
	switch {
	case errors.Is(err, costing.ErrQuantityLimit):
		limit = LimitQuantity
	case errors.Is(err, costing.ErrValueLimit):
		limit = LimitValue
	default:
		return fmt.Errorf("replay item %d: %w", itemID, err)
	}
	return &TimelineLimitError{
		ItemID: itemID, Limit: limit, At: at,
		DocumentKind: r.Kind, DocumentID: r.DocumentID, LineNo: r.LineNo, cause: err,
	}
}

// applyCascade writes the plans of one action in tx. Each sale with a line to
// re-cost gets one new version, one above its current one, which every
// re-costed line of it takes, and one cost.recosted effect of act; its header
// and its other lines are left alone. Sales are written in ID order. A line
// whose cost is no longer the one its plan was worked out from is
// errStaleCascade. Then every plan's item gets its new stock, even one with
// nothing to re-cost.
func applyCascade(ctx context.Context, tx *sql.Tx, act cascadeAction, plans []cascadePlan) error {
	bySale := map[int64][]recost{}
	for _, p := range plans {
		for _, r := range p.Recosts {
			bySale[r.SaleID] = append(bySale[r.SaleID], r)
		}
	}

	for _, saleID := range slices.Sorted(maps.Keys(bySale)) {
		var current int64
		if err := tx.QueryRowContext(ctx, saleVersionSQL, saleID).Scan(&current); err != nil {
			return fmt.Errorf("read version of sale %d: %w", saleID, err)
		}
		version := current + 1
		for _, r := range bySale[saleID] {
			res, err := tx.ExecContext(ctx, recostSaleLineSQL, r.New, version, act.Now, saleID, r.LineNo, r.Old)
			if err != nil {
				return fmt.Errorf("re-cost line %d of sale %d: %w", r.LineNo, saleID, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("re-cost line %d of sale %d: %w", r.LineNo, saleID, err)
			}
			if n != 1 {
				return fmt.Errorf("re-cost line %d of sale %d: %w", r.LineNo, saleID, errStaleCascade)
			}
		}
		err := act.Rec.VersionedEffect(ctx, tx, audit.VersionedEffect{
			Effect: recostedEffect, Resource: saleResource, ResourceID: saleID, Version: version,
		})
		if err != nil {
			return fmt.Errorf("record re-cost of sale %d: %w", saleID, err)
		}
	}

	for _, p := range plans {
		if err := costing.Apply(ctx, tx, p.ItemID, p.After); err != nil {
			return fmt.Errorf("store stock of item %d: %w", p.ItemID, err)
		}
	}
	return nil
}
