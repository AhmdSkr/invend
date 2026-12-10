package ledger

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
)

// errNoTimelineRow means a change names a sale line, a refund line or a
// purchase line the timeline does not hold, or adds a sale line or a stored
// refund line it already holds.
var errNoTimelineRow = errors.New("no such line in the timeline")

// The kinds of change to a line of a timeline.
const (
	setQuantity = iota + 1
	removeLine
	addLine
	addRefund
	setRefundQuantity
	removeRefund
	addReturn
	undoReturn
)

// pendingRefundID is the document ID of a refund row addRefund adds, for a
// refund not yet stored. It sorts after every stored refund of its moment, as
// the refund will once stored.
const pendingRefundID = math.MaxInt64

// saleChange is one change to a line of an item's timeline. Op is
// setQuantity, removeLine, addLine or addRefund, whose DocumentID and LineNo
// name a sale line, setRefundQuantity or removeRefund, whose DocumentID and
// LineNo name a refund line, or addReturn or undoReturn, whose DocumentID and
// LineNo name a purchase line. Quantity is the new quantity of a setQuantity
// or a setRefundQuantity, the quantity of an addLine, the quantity an
// addRefund brings back, the quantity an addReturn sends back and the
// quantity an undoReturn no longer sends back, and At is the date of an
// addLine's sale, of an addRefund's refund or of an undoReturn's purchase, in
// Unix milliseconds; the other ops leave them out. UnitCost is the unit cost
// of an undoReturn's purchase line; the other ops leave it out. RefundID and
// RefundLineNo name the stored refund line an addRefund puts back, and are 0
// for a refund not yet stored; the other ops leave them out. Kind is the kind
// of document a setQuantity, removeLine or addLine acts on: empty for a sale,
// kindWaste for a waste, or kindStocktake for a stocktake; any other kind is
// errNoTimelineRow. The other ops leave it out. For a stocktake line, Quantity
// is how far the count is from what was expected, Up says it found more,
// Typed says it has a unit cost and UnitCost is that cost; a sale or a waste
// leaves them out.
type saleChange struct {
	Kind         string
	Op           int
	DocumentID   int64
	LineNo       int
	At           int64
	Quantity     int64
	UnitCost     int64
	RefundID     int64
	RefundLineNo int
	Up           bool
	Typed        bool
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
	case kindRefund:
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
// order. A setRefundQuantity or a removeRefund changes the refund row it
// names, and an addReturn or an undoReturn the purchase row it names; every
// other change names a sale line. Rows no change names are kept as they are.
// An added line has a LineCost of 0. A setQuantity or an addLine of a
// stocktake line takes the change's Up, Typed and UnitCost too; a stocktake
// line with no change has no row, so setting one to a change adds it and
// setting one to none removes it, which the caller decides. An addRefund adds
// a refund row bringing back units of the line it names, of document RefundID and line
// RefundLineNo, or of document pendingRefundID and line 0 for a refund not yet
// stored; adding a stored refund line the rows hold is errNoTimelineRow. An addReturn lowers its purchase row's quantity by the units it
// sends back, as a return is not a row of the timeline, and removes the row
// once none is left; sending back more than the row holds is an error. An
// undoReturn raises its purchase row's quantity by the units put back, adding
// the row at At with UnitCost when none was left. A change to a line the rows
// do not hold, an addRefund or an addReturn among them, or an add of one they
// hold, is errNoTimelineRow. rows is only read: it is neither changed nor
// kept.
func patchTimeline(rows []timelineRow, changes ...saleChange) ([]timelineRow, error) {
	out := slices.Clone(rows)
	for _, c := range changes {
		kind := cmp.Or(c.Kind, kindSale)
		switch c.Op {
		case setRefundQuantity, removeRefund:
			kind = kindRefund
		case addReturn, undoReturn:
			kind = kindPurchase
		case addRefund:
			kind = kindSale
		}
		isOwnKind := kind == kindSale || kind == kindWaste || kind == kindStocktake
		isLineOp := c.Op == setQuantity || c.Op == removeLine || c.Op == addLine
		if isLineOp && !isOwnKind {
			return nil, fmt.Errorf("change line %d of %s %d: unsupported kind: %w", c.LineNo, kind, c.DocumentID, errNoTimelineRow)
		}
		i := slices.IndexFunc(out, func(r timelineRow) bool {
			return r.Kind == kind && r.DocumentID == c.DocumentID && r.LineNo == c.LineNo
		})
		found := i >= 0
		switch {
		case c.Op == addLine && found:
			return nil, fmt.Errorf("add line %d of %s %d: %w", c.LineNo, kind, c.DocumentID, errNoTimelineRow)
		case c.Op == addLine:
			out = append(out, timelineRow{
				Kind: kind, DocumentID: c.DocumentID, LineNo: c.LineNo, At: c.At, Quantity: c.Quantity,
				UnitCost: c.UnitCost, Up: c.Up, Typed: c.Typed,
			})
		case c.Op == undoReturn && !found:
			out = append(out, timelineRow{
				Kind: kindPurchase, DocumentID: c.DocumentID, LineNo: c.LineNo, At: c.At, Quantity: c.Quantity, UnitCost: c.UnitCost,
			})
		case !found:
			return nil, fmt.Errorf("change line %d of %s %d: %w", c.LineNo, kind, c.DocumentID, errNoTimelineRow)
		case c.Op == addRefund && c.RefundID != 0 && slices.ContainsFunc(out, func(r timelineRow) bool {
			return r.Kind == kindRefund && r.DocumentID == c.RefundID && r.LineNo == c.RefundLineNo
		}):
			return nil, fmt.Errorf("add line %d of refund %d: %w", c.RefundLineNo, c.RefundID, errNoTimelineRow)
		case c.Op == addRefund:
			row := timelineRow{
				Kind: kindRefund, DocumentID: c.RefundID, LineNo: c.RefundLineNo, At: c.At, Quantity: c.Quantity,
				TargetDocumentID: c.DocumentID, TargetLineNo: c.LineNo,
			}
			if c.RefundID == 0 {
				row.DocumentID, row.LineNo = pendingRefundID, 0
			}
			out = append(out, row)
		case c.Op == addReturn && c.Quantity > out[i].Quantity:
			return nil, fmt.Errorf("return %d units of line %d of purchase %d: it holds %d", c.Quantity, c.LineNo, c.DocumentID, out[i].Quantity)
		case c.Op == addReturn && c.Quantity == out[i].Quantity:
			out = slices.Delete(out, i, i+1)
		case c.Op == addReturn:
			out[i].Quantity -= c.Quantity
		case c.Op == undoReturn:
			out[i].Quantity += c.Quantity
		case c.Op == setQuantity && kind == kindStocktake:
			out[i].Quantity, out[i].UnitCost, out[i].Up, out[i].Typed = c.Quantity, c.UnitCost, c.Up, c.Typed
		case c.Op == setQuantity || c.Op == setRefundQuantity:
			out[i].Quantity = c.Quantity
		case c.Op == removeLine || c.Op == removeRefund:
			out = slices.Delete(out, i, i+1)
		default:
			return nil, fmt.Errorf("change line %d of %s %d: unknown change %d", c.LineNo, kind, c.DocumentID, c.Op)
		}
	}
	slices.SortStableFunc(out, compareTimeline)
	return out, nil
}
