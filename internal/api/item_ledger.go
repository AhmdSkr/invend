package api

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// stockBody is what an item has on hand. Value and latest_cost are decimal
// strings in the stored currency; latest_cost is null for an item never
// bought.
type stockBody struct {
	Quantity   int64   `json:"quantity"`
	Value      string  `json:"value"`
	LatestCost *string `json:"latest_cost"`
}

// ledgerRowBody is one row of an item's ledger. Balance is the item's
// quantity after the row. UnitPrice is the line's price as a decimal string in
// the stored currency, on sale and refund rows, and UnitCost the cost of the
// purchase line returned, on return rows only; no other row shows a cost.
type ledgerRowBody struct {
	Kind       string `json:"kind"`
	DocumentID int64  `json:"document_id"`
	LineNo     int64  `json:"line_no"`
	Version    int64  `json:"version"`
	At         string `json:"at"`
	Quantity   int64  `json:"quantity"`
	Balance    int64  `json:"balance"`
	UnitPrice  string `json:"unit_price,omitempty"`
	UnitCost   string `json:"unit_cost,omitempty"`
}

// ledgerKinds are the kinds a ledger row can have, in the ledger's order.
var ledgerKinds = []string{"purchase", "stocktake", "sale", "refund", "return", "waste"}

// getItemStock answers what an item has on hand. An archived item is read.
func (a *api) getItemStock(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	info, err := a.o.Purchases.ItemStock(r.Context(), id)
	if err != nil {
		return purchaseProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	body := stockBody{Quantity: info.Quantity}
	if body.Value, err = formatMoney(cur, info.Value); err != nil {
		return err
	}
	if info.LatestCost != nil {
		latest, err := formatMoney(cur, *info.LatestCost)
		if err != nil {
			return err
		}
		body.LatestCost = &latest
	}
	return writeJSON(w, body)
}

// listItemLedger pages through an item's ledger rows, newest first, from the
// corrected view or, with view=recorded, the recorded one. The request is
// checked before anything is read. The store has no error for an item it
// doesn't know, so an empty first page is the one case that asks whether the
// item exists.
func (a *api) listItemLedger(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	limit, cursor, hasCursor, err := readLimitAndCursor(r)
	if err != nil {
		return err
	}
	var after ledger.LedgerCursor
	if hasCursor {
		if after, ok = decodeLedgerCursor(cursor); !ok {
			return errBadCursor
		}
	}
	view, err := readView(r)
	if err != nil {
		return err
	}
	rows, err := a.o.Purchases.LedgerRowsAfter(r.Context(), id, view, after, limit+1)
	if err != nil {
		return purchaseProblem(err)
	}
	if len(rows) == 0 && !hasCursor {
		if _, err := a.o.Purchases.ItemStock(r.Context(), id); err != nil {
			return purchaseProblem(err)
		}
	}
	kept := newPageBy(r, limit, rows, func(row ledger.LedgerRow) string {
		return ledgerCursor(ledger.CursorOf(row))
	})
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	bodies := make([]ledgerRowBody, 0, len(kept.Items))
	for _, row := range kept.Items {
		body := ledgerRowBody{
			Kind:       row.Kind,
			DocumentID: row.DocumentID,
			LineNo:     row.LineNo,
			Version:    row.Version,
			At:         timestamp(row.At),
			Quantity:   row.Quantity,
			Balance:    row.Balance,
		}
		if row.UnitPrice != nil {
			if body.UnitPrice, err = formatMoney(cur, *row.UnitPrice); err != nil {
				return err
			}
		}
		if row.Kind == "return" && row.UnitCost != nil {
			if body.UnitCost, err = formatMoney(cur, *row.UnitCost); err != nil {
				return err
			}
		}
		bodies = append(bodies, body)
	}
	return writeJSON(w, page[ledgerRowBody]{Items: bodies, Next: kept.Next})
}

// readView reads view from r's query: corrected when it is left out, and a 400
// problem for anything but recorded or corrected given once.
func readView(r *http.Request) (ledger.View, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", errBadQuery
	}
	values, ok := q["view"]
	if !ok {
		return ledger.Corrected, nil
	}
	switch {
	case len(values) != 1:
		return "", errBadView
	case values[0] == "recorded":
		return ledger.Recorded, nil
	case values[0] == "corrected":
		return ledger.Corrected, nil
	}
	return "", errBadView
}

// ledgerCursor is the cursor that continues after the row at c: its time in
// milliseconds, kind, document, line and version.
func ledgerCursor(c ledger.LedgerCursor) string {
	return encodeParts(
		strconv.FormatInt(c.At.UnixMilli(), 10),
		c.Kind,
		strconv.FormatInt(c.DocumentID, 10),
		strconv.FormatInt(c.LineNo, 10),
		strconv.FormatInt(c.Version, 10),
	)
}

// decodeLedgerCursor returns the position in cursor, and false for anything
// ledgerCursor would not have made.
func decodeLedgerCursor(cursor string) (ledger.LedgerCursor, bool) {
	parts, ok := decodeParts(cursor, 5)
	if !ok || !slices.Contains(ledgerKinds, parts[1]) {
		return ledger.LedgerCursor{}, false
	}
	n, ok := wholeNumbers([]string{parts[0], parts[2], parts[3], parts[4]})
	if !ok || n[0] > maxCursorMillis {
		return ledger.LedgerCursor{}, false
	}
	return ledger.LedgerCursor{
		At:         time.UnixMilli(n[0]),
		Kind:       parts[1],
		DocumentID: n[1],
		LineNo:     n[2],
		Version:    n[3],
	}, true
}
