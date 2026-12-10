package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"

	"github.com/AhmdSkr/invend/internal/db"
)

// ExpectedBefore works out, for each of itemIDs, items that would be added to
// the stocktake stocktakeID, what the books hold just before the stocktake's
// place in the item's timeline: at the stocktake's date and after the
// stocktake's own lines. That is the expected count a line added to the stocktake
// must carry. Each item is in the result once; one that no timeline holds
// holds 0. All of it is read in one transaction.
//
// An unknown stocktake is ErrNoStocktake, then a voided one
// ErrStocktakeVoided. A timeline the stored lines cannot replay is returned
// wrapped; valid data never gives one.
func (s *Stocktakes) ExpectedBefore(ctx context.Context, stocktakeID int64, itemIDs []int64) (map[int64]int64, error) {
	expected := map[int64]int64{}
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		stocktake, err := loadStocktake(ctx, tx, stocktakeID)
		if err != nil {
			return err
		}
		if !stocktake.VoidedAt.IsZero() {
			return ErrStocktakeVoided
		}
		place, err := newLinePlace(stocktake)
		if err != nil {
			return err
		}
		for _, itemID := range itemIDs {
			if _, ok := expected[itemID]; ok {
				continue
			}
			units, err := stockBefore(ctx, tx, itemID, place)
			if err != nil {
				return err
			}
			expected[itemID] = units
		}
		return nil
	})
	if err != nil {
		return map[int64]int64{}, fmt.Errorf("expected counts before stocktake %d: %w", stocktakeID, err)
	}
	return expected, nil
}

// newLinePlace is where a line added to the stocktake would sit in a
// timeline: at the stocktake's date, after its last line, removed ones
// included, as they keep their numbers.
func newLinePlace(s Stocktake) (timelineRow, error) {
	var lastLineNo int64
	for _, l := range s.Lines {
		lastLineNo = max(lastLineNo, l.LineNo)
	}
	if lastLineNo >= math.MaxInt {
		return timelineRow{}, fmt.Errorf("stocktake %d: line number %d is too large", s.ID, lastLineNo)
	}
	return timelineRow{
		Kind: kindStocktake, DocumentID: s.ID, LineNo: int(lastLineNo) + 1, At: s.CreatedAt.UnixMilli(),
	}, nil
}

// stockBefore is the units of the item on hand just before place in its
// timeline as it stands: what is left after the last row before place, or 0
// when no row is. The count is what a replay of the item's live lines gives.
func stockBefore(ctx context.Context, q db.Querier, itemID int64, place timelineRow) (int64, error) {
	ir, err := replayItem(ctx, q, itemID)
	if err != nil {
		return 0, err
	}
	i, _ := slices.BinarySearchFunc(ir.rows, place, compareTimeline)
	if i == 0 {
		return 0, nil
	}
	return ir.left[i-1], nil
}
