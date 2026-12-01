package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/problem"
)

// newPurchaseRequest is the body that creates a purchase. A line's missing
// number reaches the store as 0 and a missing cost as "", which it refuses
// as bad values.
type newPurchaseRequest struct {
	Supplier  string            `json:"supplier"`
	Reference string            `json:"reference"`
	Note      string            `json:"note"`
	Lines     []newPurchaseLine `json:"lines"`
}

// newPurchaseLine is one line of a new purchase; unit_cost is a decimal
// string in the stored currency.
type newPurchaseLine struct {
	ItemID   int64  `json:"item_id"`
	Quantity int64  `json:"quantity"`
	UnitCost string `json:"unit_cost"`
}

// purchaseBody is a purchase as the API shows it. Optional text that is
// absent is null, never "".
type purchaseBody struct {
	ID        int64              `json:"id"`
	Supplier  *string            `json:"supplier"`
	Reference *string            `json:"reference"`
	Note      *string            `json:"note"`
	Lines     []purchaseLineBody `json:"lines"`
	Total     string             `json:"total"`
	VoidedAt  *string            `json:"voided_at"`
	// MadeBy is null when the audit holds no first action for the purchase.
	MadeBy    *int64 `json:"made_by"`
	Version   int64  `json:"version"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// purchaseLineBody is one line of a purchase; money is a decimal string in
// the stored currency.
type purchaseLineBody struct {
	LineNo   int64  `json:"line_no"`
	ItemID   int64  `json:"item_id"`
	Quantity int64  `json:"quantity"`
	UnitCost string `json:"unit_cost"`
	LineCost string `json:"line_cost"`
}

// purchaseRowBody is a purchase as a list shows it, without its lines.
type purchaseRowBody struct {
	ID        int64   `json:"id"`
	Supplier  *string `json:"supplier"`
	Reference *string `json:"reference"`
	LineCount int     `json:"line_count"`
	Total     string  `json:"total"`
	VoidedAt  *string `json:"voided_at"`
	MadeBy    *int64  `json:"made_by"`
	CreatedAt string  `json:"created_at"`
}

var (
	errBadKey = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "Idempotency-Key must be 1 to 64 visible ASCII characters, given once.",
	}
	errKeyReused = &problem.Problem{
		Status: http.StatusUnprocessableEntity,
		Detail: "That Idempotency-Key was used for a different request.",
	}
	errBadView = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "view takes only the value recorded or corrected, given once.",
	}
	errVoidedFilter = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "voided takes only the value include, given once.",
	}
	errItemFilter   = &problem.Problem{Status: http.StatusBadRequest, Detail: "item must be an item ID, given once."}
	errMadeByFilter = &problem.Problem{Status: http.StatusBadRequest, Detail: "made_by must be a user ID, given once."}
	errFromFilter   = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "from must be a date as YYYY-MM-DD, given once.",
	}
	errToFilter = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "to must be a date as YYYY-MM-DD, given once.",
	}
)

// createPurchase stores a new purchase and answers 201 with it. A replay of
// an Idempotency-Key answers as the original did, and says so.
func (a *api) createPurchase(w http.ResponseWriter, r *http.Request) error {
	var in newPurchaseRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	lines := make([]ledger.NewLine, 0, len(in.Lines))
	for _, l := range in.Lines {
		lines = append(lines, ledger.NewLine{ItemID: l.ItemID, Quantity: l.Quantity, UnitCost: l.UnitCost})
	}
	purchase, replayed, err := a.o.Purchases.Create(r.Context(), a.actorOf(r), key, ledger.NewPurchase{
		Supplier:  in.Supplier,
		Reference: in.Reference,
		Note:      in.Note,
		Lines:     lines,
	})
	if err != nil {
		return purchaseProblem(err)
	}
	body, err := a.purchaseBody(r, purchase)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/purchases/"+strconv.FormatInt(purchase.ID, 10))
	w.Header().Set("ETag", etag(purchase.Version))
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	return writeJSONStatus(w, http.StatusCreated, body)
}

// getPurchase answers one purchase with its ETag.
func (a *api) getPurchase(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	purchase, err := a.o.Purchases.Get(r.Context(), id)
	if err != nil {
		return purchaseProblem(err)
	}
	body, err := a.purchaseBody(r, purchase)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(purchase.Version))
	return writeJSON(w, body)
}

// listPurchases pages through the purchases, newest first, filtered by q,
// item, from, to, made_by and voided=include.
func (a *api) listPurchases(w http.ResponseWriter, r *http.Request) error {
	limit, cursor, hasCursor, err := readLimitAndCursor(r)
	if err != nil {
		return err
	}
	var after ledger.Cursor
	if hasCursor {
		var ok bool
		if after, ok = decodeDocumentCursor(cursor); !ok {
			return errBadCursor
		}
	}
	f, err := readDocumentFilter(r)
	if err != nil {
		return err
	}
	rows, err := a.o.Purchases.ListAfter(r.Context(), f, after, limit+1)
	if err != nil {
		return purchaseProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	// The page is cut first, on the rows, as their cursor needs the exact time
	// the body drops.
	kept := newPageBy(r, limit, rows, purchaseCursor)
	bodies := make([]purchaseRowBody, 0, len(kept.Items))
	for _, row := range kept.Items {
		total, err := formatMoney(cur, row.Total)
		if err != nil {
			return err
		}
		bodies = append(bodies, purchaseRowBody{
			ID:        row.ID,
			Supplier:  optionalText(row.Supplier),
			Reference: optionalText(row.Reference),
			LineCount: row.Lines,
			Total:     total,
			VoidedAt:  optionalTimestamp(row.VoidedAt),
			MadeBy:    optionalID(row.MadeByID),
			CreatedAt: timestamp(row.CreatedAt),
		})
	}
	return writeJSON(w, page[purchaseRowBody]{Items: bodies, Next: kept.Next})
}

// idempotencyKey reads the Idempotency-Key header: "" when there is none,
// and a 400 problem for one that is present but empty, given twice, or not
// 1 to 64 visible ASCII characters.
func idempotencyKey(r *http.Request) (string, error) {
	values := r.Header.Values("Idempotency-Key")
	if len(values) == 0 {
		return "", nil
	}
	if len(values) != 1 || idempotency.CheckKey(values[0]) != nil {
		return "", errBadKey
	}
	return values[0], nil
}

// readDocumentFilter reads a list of purchases' or sales' q, item, from, to,
// made_by and voided from r's query, each at most once. A value that can't be
// read is a 400 problem.
func readDocumentFilter(r *http.Request) (ledger.Filter, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return ledger.Filter{}, errBadQuery
	}
	var f ledger.Filter
	if values, ok := q["q"]; ok {
		if len(values) != 1 {
			return ledger.Filter{}, errSearch
		}
		f.Q = values[0]
	}
	if values, ok := q["item"]; ok {
		if f.ItemID, ok = oneID(values); !ok {
			return ledger.Filter{}, errItemFilter
		}
	}
	if values, ok := q["made_by"]; ok {
		if f.MadeBy, ok = oneID(values); !ok {
			return ledger.Filter{}, errMadeByFilter
		}
	}
	if values, ok := q["from"]; ok {
		if f.From, ok = oneDate(values); !ok {
			return ledger.Filter{}, errFromFilter
		}
	}
	if values, ok := q["to"]; ok {
		if f.To, ok = oneDate(values); !ok {
			return ledger.Filter{}, errToFilter
		}
	}
	if values, ok := q["voided"]; ok {
		if len(values) != 1 || values[0] != "include" {
			return ledger.Filter{}, errVoidedFilter
		}
		f.IncludeVoided = true
	}
	return f, nil
}

// oneID reads values as one ID written as this API writes them.
func oneID(values []string) (int64, bool) {
	if len(values) != 1 {
		return 0, false
	}
	return canonicalID(values[0])
}

// oneDate reads values as one date written YYYY-MM-DD, taken as the start of
// that day in UTC.
func oneDate(values []string) (time.Time, bool) {
	if len(values) != 1 {
		return time.Time{}, false
	}
	day, err := time.Parse(time.DateOnly, values[0])
	if err != nil || day.Format(time.DateOnly) != values[0] {
		return time.Time{}, false
	}
	return day, true
}

// optionalID is nil, sent as null, for the ID 0 that means none.
func optionalID(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}

// purchaseCursor is the cursor that continues after row: its creation time
// in milliseconds and its ID.
func purchaseCursor(row ledger.PurchaseRow) string {
	return encodeParts(strconv.FormatInt(row.CreatedAt.UnixMilli(), 10), strconv.FormatInt(row.ID, 10))
}

// decodeDocumentCursor returns the position in cursor, and false for
// anything purchaseCursor or saleCursor would not have made.
func decodeDocumentCursor(cursor string) (ledger.Cursor, bool) {
	parts, ok := decodeParts(cursor, 2)
	if !ok {
		return ledger.Cursor{}, false
	}
	n, ok := wholeNumbers(parts)
	if !ok || n[0] > maxCursorMillis {
		return ledger.Cursor{}, false
	}
	return ledger.Cursor{CreatedAt: time.UnixMilli(n[0]), ID: n[1]}, true
}

// purchaseBody shows purchase with its money in the stored currency.
func (a *api) purchaseBody(r *http.Request, purchase ledger.Purchase) (purchaseBody, error) {
	cur, err := a.currency(r.Context())
	if err != nil {
		return purchaseBody{}, err
	}
	return newPurchaseBody(purchase, cur)
}

// newPurchaseBody shows purchase, its money formatted in cur, which is nil
// before a currency is set.
func newPurchaseBody(p ledger.Purchase, cur *currency.Currency) (purchaseBody, error) {
	total, err := formatMoney(cur, p.Total)
	if err != nil {
		return purchaseBody{}, err
	}
	body := purchaseBody{
		ID:        p.ID,
		Supplier:  optionalText(p.Supplier),
		Reference: optionalText(p.Reference),
		Note:      optionalText(p.Note),
		Lines:     make([]purchaseLineBody, 0, len(p.Lines)),
		Total:     total,
		VoidedAt:  optionalTimestamp(p.VoidedAt),
		MadeBy:    optionalID(p.MadeByID),
		Version:   p.Version,
		CreatedAt: timestamp(p.CreatedAt),
		UpdatedAt: timestamp(p.UpdatedAt),
	}
	for _, l := range p.Lines {
		// A removed line is no longer part of the purchase. None can be
		// removed yet, but the total already leaves them out.
		if !l.RemovedAt.IsZero() {
			continue
		}
		cost, err := costing.LineCost(l.Quantity, l.UnitCost)
		if err != nil {
			return purchaseBody{}, fmt.Errorf("cost line %d of purchase %d: %w", l.LineNo, p.ID, err)
		}
		line := purchaseLineBody{LineNo: l.LineNo, ItemID: l.ItemID, Quantity: l.Quantity}
		if line.UnitCost, err = formatMoney(cur, l.UnitCost); err != nil {
			return purchaseBody{}, err
		}
		if line.LineCost, err = formatMoney(cur, cost); err != nil {
			return purchaseBody{}, err
		}
		body.Lines = append(body.Lines, line)
	}
	return body, nil
}

// formatMoney writes minor units as cur does, as items' prices are. Before a
// currency is set nothing has a cost, so only 0 can be written, as "0".
func formatMoney(cur *currency.Currency, minor int64) (string, error) {
	if cur != nil {
		return cur.Format(minor), nil
	}
	if minor != 0 {
		return "", fmt.Errorf("an amount of %d minor units exists but no currency is set", minor)
	}
	return "0", nil
}

// purchaseProblem answers the ledger's refusals, each with a fixed sentence
// or the item it names rather than the wrapped error's text. Anything else
// passes on as a server error.
func purchaseProblem(err error) error {
	if ve, ok := errors.AsType[*ledger.ValidationError](err); ok {
		return validationProblem(ve)
	}
	if refusals := ledger.LineErrors(err); len(refusals) > 0 {
		return lineProblem("Some lines can't be bought; errors says which and why.", refusals)
	}
	switch {
	case errors.Is(err, ledger.ErrNoPurchase), errors.Is(err, ledger.ErrNoItem):
		return errNotFound
	case errors.Is(err, ledger.ErrSearchTooLong):
		return errSearch
	case errors.Is(err, ledger.ErrBadView):
		return errBadView
	case errors.Is(err, idempotency.ErrBadKey):
		return errBadKey
	case errors.Is(err, idempotency.ErrKeyReused):
		return errKeyReused
	case errors.Is(err, ledger.ErrArchived):
		return &problem.Problem{Status: http.StatusConflict, Detail: "An item on the purchase is archived."}
	case errors.Is(err, ledger.ErrStockLimit):
		return &problem.Problem{Status: http.StatusConflict, Detail: "An item's stock would go over its limit."}
	}
	return err
}

// lineProblem answers a purchase or a sale refused line by line as a 409
// with detail, and in errors one entry for each reason, in line order: an
// archived item at the line's item_id, a stock limit or a lack of stock at
// its quantity.
func lineProblem(detail string, refusals []ledger.LineError) *problem.Problem {
	return &problem.Problem{Status: http.StatusConflict, Detail: detail, Fields: lineFields(refusals)}
}

// lineFields names each refused line of refusals and says why.
func lineFields(refusals []ledger.LineError) []problem.Field {
	fields := make([]problem.Field, 0, len(refusals))
	for _, refusal := range refusals {
		var field, reason string
		switch e := refusal.(type) {
		case *ledger.ArchivedError:
			field = "item_id"
			reason = fmt.Sprintf("Item %d (%s) is archived; unarchive it first.", e.ItemID, e.SKU)
		case *ledger.LimitError:
			field = "quantity"
			reason = fmt.Sprintf("Item %d (%s) would go over its stock %s limit.", e.ItemID, e.SKU, e.Limit)
		case *ledger.StockError:
			field = "quantity"
			reason = fmt.Sprintf("Only %d %s in stock", e.OnHand, e.Unit)
		}
		fields = append(fields, problem.Field{
			Pointer: "/lines/" + strconv.Itoa(refusal.LineIndex()) + "/" + field,
			Detail:  reason,
		})
	}
	return fields
}
