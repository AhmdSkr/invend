package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"

	"github.com/AhmdSkr/invend/internal/db"
)

// WasteLimits is the most units each line of a waste could take, and each item
// that could be added to it. Nothing here is stored.
type WasteLimits struct {
	// Lines are the waste's live lines, in line order.
	Lines []LineLimit
	// Extra are the items asked for, each once, in the order asked.
	Extra []ItemLimit
}

// Limits works out, for each live line of the waste wasteID, the most units it
// could hold, and the same for each of extraItemIDs, items that would be
// added to the waste, as Sales.Limits does for a sale. Each item's timeline is
// read once, in one transaction.
//
// A line's limit is its own quantity plus the fewest units left at or after
// its row in the item's timeline as it stands. An extra item's limit is the
// fewest units left at or after where its row would sit, at the waste's date
// and after the waste's own lines, and no more than what is on hand just
// before that place. An item named twice, or one that no timeline holds, is
// worked out as any other.
//
// An unknown waste is ErrNoWaste, then a voided one ErrWasteVoided. A timeline
// the stored lines cannot replay is returned wrapped; valid data never gives
// one.
func (w *Wastes) Limits(ctx context.Context, wasteID int64, extraItemIDs []int64) (WasteLimits, error) {
	limits := WasteLimits{Lines: []LineLimit{}, Extra: []ItemLimit{}}
	err := db.InTx(ctx, w.db, func(tx *sql.Tx) error {
		waste, err := loadWaste(ctx, tx, wasteID)
		if err != nil {
			return err
		}
		if !waste.VoidedAt.IsZero() {
			return ErrWasteVoided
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

		// A new line goes after the waste's last, removed ones included, as
		// they keep their numbers.
		var lastLineNo int64
		for _, l := range waste.Lines {
			lastLineNo = max(lastLineNo, l.LineNo)
			if !l.RemovedAt.IsZero() {
				continue
			}
			ir, err := replayOf(l.ItemID)
			if err != nil {
				return err
			}
			units, err := wasteLineUnits(ir, wasteID, l)
			if err != nil {
				return err
			}
			limits.Lines = append(limits.Lines, LineLimit{LineNo: l.LineNo, ItemID: l.ItemID, Units: units})
		}

		if lastLineNo >= math.MaxInt {
			return fmt.Errorf("waste %d: line number %d is too large", wasteID, lastLineNo)
		}
		place := timelineRow{Kind: kindWaste, DocumentID: wasteID, LineNo: int(lastLineNo) + 1, At: waste.CreatedAt.UnixMilli()}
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
		return WasteLimits{Lines: []LineLimit{}, Extra: []ItemLimit{}}, fmt.Errorf("limits of waste %d: %w", wasteID, err)
	}
	return limits, nil
}

// wasteLineUnits is the line's own quantity plus the fewest units left at or
// after its row, as lineUnits works it out for a sale's line. The sum is what
// was on hand before the row, which a replay holds within costing.MaxQuantity,
// so it cannot overflow.
func wasteLineUnits(ir itemReplay, wasteID int64, l WasteLine) (int64, error) {
	i := slices.IndexFunc(ir.rows, func(r timelineRow) bool {
		return r.Kind == kindWaste && r.DocumentID == wasteID && int64(r.LineNo) == l.LineNo
	})
	if i < 0 {
		return 0, fmt.Errorf("line %d of item %d: %w", l.LineNo, l.ItemID, errNoTimelineRow)
	}
	return l.Quantity + slices.Min(ir.left[i:]), nil
}
