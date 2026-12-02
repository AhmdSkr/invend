package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// SaleLimits is the most units each line of a sale could take, and each item
// that could be added to it. Nothing here is stored.
type SaleLimits struct {
	// Lines are the sale's live lines, in line order.
	Lines []LineLimit
	// Extra are the items asked for, each once, in the order asked.
	Extra []ItemLimit
}

// LineLimit is the most units a live line of a sale could hold: its own
// quantity and what the item still has to give after it.
type LineLimit struct {
	LineNo int64
	ItemID int64
	Units  int64
}

// ItemLimit is the most units of an item that could be added to a sale.
type ItemLimit struct {
	ItemID int64
	Units  int64
}

// itemReplay is an item's timeline and the units left after each of its rows.
type itemReplay struct {
	rows []timelineRow
	left []int64
}

// Limits works out, for each live line of the sale saleID, the most units it
// could hold, and the same for each of extraItemIDs, items that would be
// added to the sale. Each item's timeline is read once, in one transaction.
//
// A line's limit is its own quantity plus the fewest units left at or after
// its row in the item's timeline as it stands. An extra item's limit is the
// fewest units left at or after where its row would sit, at the sale's date
// and after the sale's own lines, and no more than what is on hand just
// before that place; with no row after it, that is the item's stock now. An
// item named twice, or one that no timeline holds, is worked out as any
// other.
//
// An unknown sale is ErrNoSale, then a voided one ErrSaleVoided. A timeline
// the stored lines cannot replay is returned wrapped; valid data never gives
// one.
func (s *Sales) Limits(ctx context.Context, saleID int64, extraItemIDs []int64) (SaleLimits, error) {
	limits := SaleLimits{Lines: []LineLimit{}, Extra: []ItemLimit{}}
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		sale, err := loadSale(ctx, tx, saleID)
		if err != nil {
			return err
		}
		if !sale.VoidedAt.IsZero() {
			return ErrSaleVoided
		}

		replays := map[int64]itemReplay{}
		replayOf := func(itemID int64) (itemReplay, error) {
			if ir, ok := replays[itemID]; ok {
				return ir, nil
			}
			ir, err := replayItem(ctx, tx, itemID)
			if err != nil {
				return itemReplay{}, err
			}
			replays[itemID] = ir
			return ir, nil
		}

		// A new line goes after the sale's last, removed ones included, as
		// they keep their numbers.
		var lastLineNo int64
		for _, l := range sale.Lines {
			lastLineNo = max(lastLineNo, l.LineNo)
			if !l.RemovedAt.IsZero() {
				continue
			}
			ir, err := replayOf(l.ItemID)
			if err != nil {
				return err
			}
			units, err := lineUnits(ir, saleID, l)
			if err != nil {
				return err
			}
			limits.Lines = append(limits.Lines, LineLimit{LineNo: l.LineNo, ItemID: l.ItemID, Units: units})
		}

		if lastLineNo >= math.MaxInt {
			return fmt.Errorf("sale %d: line number %d is too large", saleID, lastLineNo)
		}
		place := timelineRow{Kind: kindSale, DocumentID: saleID, LineNo: int(lastLineNo) + 1, At: sale.CreatedAt.UnixMilli()}
		seen := map[int64]bool{}
		for _, itemID := range extraItemIDs {
			if seen[itemID] {
				continue
			}
			seen[itemID] = true
			ir, err := replayOf(itemID)
			if err != nil {
				return err
			}
			limits.Extra = append(limits.Extra, ItemLimit{ItemID: itemID, Units: unitsAt(ir, place)})
		}
		return nil
	})
	if err != nil {
		return SaleLimits{Lines: []LineLimit{}, Extra: []ItemLimit{}}, fmt.Errorf("limits of sale %d: %w", saleID, err)
	}
	return limits, nil
}

// replayItem reads the item's timeline and replays it as it stands.
func replayItem(ctx context.Context, q db.Querier, itemID int64) (itemReplay, error) {
	rows, err := loadTimeline(ctx, q, itemID)
	if err != nil {
		return itemReplay{}, err
	}
	in := make([]costing.Row, 0, len(rows))
	for _, r := range rows {
		switch r.Kind {
		case kindPurchase:
			in = append(in, costing.Row{Incoming: true, Quantity: r.Quantity, UnitCost: r.UnitCost})
		case kindSale:
			in = append(in, costing.Row{Quantity: r.Quantity})
		default:
			return itemReplay{}, fmt.Errorf("replay item %d: unknown kind %q of document %d", itemID, r.Kind, r.DocumentID)
		}
	}
	res, err := costing.Replay(in)
	if err != nil {
		return itemReplay{}, replayError(itemID, rows, err)
	}
	if len(res.Left) != len(rows) {
		return itemReplay{}, fmt.Errorf("replay item %d: %d counts for %d rows", itemID, len(res.Left), len(rows))
	}
	return itemReplay{rows: rows, left: res.Left}, nil
}

// lineUnits is the line's own quantity plus the fewest units left at or after
// its row. The sum is what was on hand before the row, and a replay holds
// that within costing.MaxQuantity, so it cannot overflow.
func lineUnits(ir itemReplay, saleID int64, l SaleLine) (int64, error) {
	i := slices.IndexFunc(ir.rows, func(r timelineRow) bool {
		return r.Kind == kindSale && r.DocumentID == saleID && int64(r.LineNo) == l.LineNo
	})
	if i < 0 {
		return 0, fmt.Errorf("line %d of item %d: %w", l.LineNo, l.ItemID, errNoTimelineRow)
	}
	return l.Quantity + slices.Min(ir.left[i:]), nil
}

// unitsAt is the most units a row at place could take: no more than what is
// on hand just before it, nor than the fewest units left after the rows from
// there on.
func unitsAt(ir itemReplay, place timelineRow) int64 {
	i, _ := slices.BinarySearchFunc(ir.rows, place, compareTimeline)
	var units int64
	if i > 0 {
		units = ir.left[i-1]
	}
	for _, left := range ir.left[i:] {
		units = min(units, left)
	}
	return units
}
