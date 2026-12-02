package ledger

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

// errNoTimelineRow means a change names a sale line the timeline does not
// hold, or adds one it already holds.
var errNoTimelineRow = errors.New("no such sale line in the timeline")

// The kinds of change to a sale line of a timeline.
const (
	setQuantity = iota + 1
	removeLine
	addLine
)

// saleChange is one change to a sale line of an item's timeline. Op is
// setQuantity, removeLine or addLine; DocumentID and LineNo name the line.
// Quantity is the new quantity of a setQuantity and the quantity of an
// addLine, and At is the date of an addLine's sale, in Unix milliseconds; the
// other ops leave them out.
type saleChange struct {
	Op         int
	DocumentID int64
	LineNo     int
	At         int64
	Quantity   int64
}

// kindRank is the place of a kind among the rows of one moment, as the
// timeline query ranks them.
func kindRank(kind string) int {
	switch kind {
	case kindPurchase:
		return 1
	case "stocktake":
		return 2
	case kindSale:
		return 3
	case "refund":
		return 4
	case "return":
		return 5
	default:
		return 6
	}
}

// compareTimeline orders timeline rows as the timeline query does: by date,
// then kind, then document ID, then line number.
func compareTimeline(a, b timelineRow) int {
	return cmp.Or(
		cmp.Compare(a.At, b.At),
		cmp.Compare(kindRank(a.Kind), kindRank(b.Kind)),
		cmp.Compare(a.DocumentID, b.DocumentID),
		cmp.Compare(a.LineNo, b.LineNo),
	)
}

// patchTimeline returns rows with the changes made, in order, in ledger
// order. An added line has a LineCost of 0. A change to a line the rows do
// not hold, or an add of one they hold, is errNoTimelineRow. rows is only
// read: it is neither changed nor kept.
func patchTimeline(rows []timelineRow, changes ...saleChange) ([]timelineRow, error) {
	out := slices.Clone(rows)
	for _, c := range changes {
		i := slices.IndexFunc(out, func(r timelineRow) bool {
			return r.Kind == kindSale && r.DocumentID == c.DocumentID && r.LineNo == c.LineNo
		})
		found := i >= 0
		switch {
		case c.Op == addLine && found:
			return nil, fmt.Errorf("add line %d of sale %d: %w", c.LineNo, c.DocumentID, errNoTimelineRow)
		case c.Op == addLine:
			out = append(out, timelineRow{Kind: kindSale, DocumentID: c.DocumentID, LineNo: c.LineNo, At: c.At, Quantity: c.Quantity})
		case !found:
			return nil, fmt.Errorf("change line %d of sale %d: %w", c.LineNo, c.DocumentID, errNoTimelineRow)
		case c.Op == setQuantity:
			out[i].Quantity = c.Quantity
		case c.Op == removeLine:
			out = slices.Delete(out, i, i+1)
		default:
			return nil, fmt.Errorf("change line %d of sale %d: unknown change %d", c.LineNo, c.DocumentID, c.Op)
		}
	}
	slices.SortStableFunc(out, compareTimeline)
	return out, nil
}
