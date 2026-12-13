package ledger

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"slices"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/corrected_figures.sql
	correctedFiguresSQL string
	//go:embed queries/recorded_versions.sql
	recordedVersionsSQL string
)

// figureRow is one row of an item's corrected ledger with its money. Quantity
// and Value are what it adds to the stock, negative where stock goes out, At
// is in Unix milliseconds, UnitAmount is a purchase line's unit cost or the
// unit price of a sale or refund row, and Kept is the units of a purchase line
// not returned or of a sale line not refunded.
type figureRow struct {
	Kind       string
	DocumentID int64
	At         int64
	Quantity   int64
	Value      int64
	UnitAmount int64
	Kept       int64
}

// stockMove is one movement of an item's quantity and value, at At in Unix
// milliseconds. Kind and DocumentID name the document of a ledger row, and are
// zero for a movement of value that is no row of the ledger.
type stockMove struct {
	At         int64
	Kind       string
	DocumentID int64
	Quantity   int64
	Value      int64
}

// correctedFigures reads the item's corrected ledger in ledger order. A refund
// takes its share of its sale line's cost, counted up over the line's refunds
// in that order.
func correctedFigures(ctx context.Context, q db.Querier, itemID int64) ([]figureRow, error) {
	rows, err := q.QueryContext(ctx, correctedFiguresSQL, itemID)
	if err != nil {
		return nil, fmt.Errorf("read corrected figures: %w", err)
	}
	defer rows.Close()
	out := []figureRow{}
	// refunded is the units refunded so far of each sale line, by its ID.
	refunded := map[int64]int64{}
	for rows.Next() {
		var r figureRow
		var saleLineID, sold, cost int64
		err := rows.Scan(&r.Kind, &r.DocumentID, &r.At, &r.Quantity, &r.Value, &r.UnitAmount, &r.Kept, &saleLineID, &sold, &cost)
		if err != nil {
			return nil, fmt.Errorf("read corrected figures: %w", err)
		}
		if r.Kind == kindRefund {
			r.Value, err = costing.RefundShare(sold, cost, refunded[saleLineID], r.Quantity)
			if err != nil {
				return nil, fmt.Errorf("share of refund %d: %w", r.DocumentID, err)
			}
			refunded[saleLineID] += r.Quantity
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read corrected figures: %w", err)
	}
	return out, nil
}

// correctedMoves are the movements of the corrected rows.
func correctedMoves(rows []figureRow) []stockMove {
	out := make([]stockMove, len(rows))
	for i, r := range rows {
		out[i] = stockMove{At: r.At, Kind: r.Kind, DocumentID: r.DocumentID, Quantity: r.Quantity, Value: r.Value}
	}
	return out
}

// recordedMoves reads the item's recorded movements, oldest first, from every
// version of its lines: one for each version that changes the quantity the
// line moved or the value it holds. Only a change of quantity is a row of the
// recorded ledger, and names its document.
func recordedMoves(ctx context.Context, q db.Querier, itemID int64) ([]stockMove, error) {
	rows, err := q.QueryContext(ctx, recordedVersionsSQL, itemID)
	if err != nil {
		return nil, fmt.Errorf("read line versions: %w", err)
	}
	defer rows.Close()
	out := []stockMove{}
	var lastKind string
	var lastID, moved, held int64
	for rows.Next() {
		var v lineVersion
		err := rows.Scan(&v.Kind, &v.ID, &v.Version, &v.DocumentID, &v.At, &v.IsRemoved,
			&v.Quantity, &v.TakenBack, &v.UnitCost, &v.LineCost)
		if err != nil {
			return nil, fmt.Errorf("read line versions: %w", err)
		}
		if v.Kind != lastKind || v.ID != lastID {
			lastKind, lastID, moved, held = v.Kind, v.ID, 0, 0
		}
		holds, err := v.holds()
		if err != nil {
			return nil, fmt.Errorf("value of version %d of %s line %d: %w", v.Version, v.Kind, v.ID, err)
		}
		m := stockMove{At: v.At, Value: holds - held}
		if change := v.moves() - moved; change != 0 {
			m.Kind, m.DocumentID, m.Quantity = v.Kind, v.DocumentID, change
		}
		if m.Quantity != 0 || m.Value != 0 {
			out = append(out, m)
		}
		moved, held = v.moves(), holds
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read line versions: %w", err)
	}
	slices.SortStableFunc(out, func(a, b stockMove) int { return cmp.Compare(a.At, b.At) })
	return out, nil
}

// lineVersion is one version of a line. Quantity is the line's, or for a
// stocktake line what it found less what was expected, and TakenBack is the
// units of a purchase line returned or of a sale line refunded.
type lineVersion struct {
	Kind       string
	ID         int64
	Version    int64
	DocumentID int64
	At         int64
	IsRemoved  bool
	Quantity   int64
	TakenBack  int64
	UnitCost   int64
	LineCost   int64
}

// moves is what the version adds to the item's quantity: what a purchase or
// refund line brought in, what a sale, return or waste line took out, what a
// stocktake line found either way, and nothing for a removed line.
func (v lineVersion) moves() int64 {
	switch {
	case v.IsRemoved:
		return 0
	case v.Kind == kindSale, v.Kind == "return", v.Kind == kindWaste:
		return -v.Quantity
	default:
		return v.Quantity
	}
}

// holds is what the version adds to the item's value: what the units of a
// purchase line not returned cost, a sale line's cost less its refunded units'
// cost taken out, a waste line's cost taken out, a stocktake line's cost taken
// in or out, and nothing for a removed line. Refund and return lines hold
// none, as the sale or purchase line they name counts what they take back.
func (v lineVersion) holds() (int64, error) {
	switch {
	case v.IsRemoved, v.Kind == kindRefund, v.Kind == "return":
		return 0, nil
	case v.Kind == kindPurchase:
		return (v.Quantity - v.TakenBack) * v.UnitCost, nil
	case v.Kind == kindSale && v.TakenBack > 0:
		back, err := costing.RefundShare(v.Quantity, v.LineCost, 0, v.TakenBack)
		if err != nil {
			return 0, err
		}
		return back - v.LineCost, nil
	case v.Kind == kindStocktake && v.Quantity > 0:
		return v.LineCost, nil
	default:
		return -v.LineCost, nil
	}
}
