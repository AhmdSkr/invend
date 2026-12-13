package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/problem"
)

// newPurchaseReturnRequest is the body that creates a return. A line's missing
// number or quantity reaches the store as 0, which it refuses as bad values.
type newPurchaseReturnRequest struct {
	PurchaseID int64                     `json:"purchase_id"`
	Note       string                    `json:"note"`
	Lines      []newPurchaseReturnLineIn `json:"lines"`
}

// editPurchaseReturnRequest is the body that replaces a return: its note and its
// whole set of lines. The purchase is the return's own and is not sent.
type editPurchaseReturnRequest struct {
	Note  string                    `json:"note"`
	Lines []newPurchaseReturnLineIn `json:"lines"`
}

// newPurchaseReturnLineIn is one line of a return as sent: the number of the purchase's
// line it sends units back of, and how many.
type newPurchaseReturnLineIn struct {
	PurchaseLineNo int64 `json:"purchase_line_no"`
	Quantity       int64 `json:"quantity"`
}

// purchaseReturnBody is a return as the API shows it. Optional text that is absent
// is null, never "". Its unit cost is the purchase line's; no other cost is shown.
type purchaseReturnBody struct {
	ID         int64                    `json:"id"`
	PurchaseID int64                    `json:"purchase_id"`
	Note       *string                  `json:"note"`
	Lines      []purchaseReturnLineBody `json:"lines"`
	Total      string                   `json:"total"`
	// VoidedAt is null while the return is live.
	VoidedAt *string `json:"voided_at"`
	// MadeBy is null when the audit holds no first action for the return.
	MadeBy *int64 `json:"made_by"`
	// VoidedBy is null while the return is live and where the audit holds no void action for it.
	VoidedBy  *int64 `json:"voided_by"`
	Version   int64  `json:"version"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// purchaseReturnLineBody is one line of a return; money is a decimal string in the
// stored currency.
type purchaseReturnLineBody struct {
	LineNo         int64  `json:"line_no"`
	PurchaseLineNo int64  `json:"purchase_line_no"`
	ItemID         int64  `json:"item_id"`
	Quantity       int64  `json:"quantity"`
	UnitCost       string `json:"unit_cost"`
	LineTotal      string `json:"line_total"`
}

// purchaseReturnRowBody is a return as a list shows it, with how many lines and
// units it holds in place of its lines.
type purchaseReturnRowBody struct {
	ID         int64   `json:"id"`
	PurchaseID int64   `json:"purchase_id"`
	Note       *string `json:"note"`
	LineCount  int     `json:"line_count"`
	Units      int64   `json:"units"`
	Total      string  `json:"total"`
	MadeBy     *int64  `json:"made_by"`
	CreatedAt  string  `json:"created_at"`
	VoidedAt   *string `json:"voided_at"`
	Version    int64   `json:"version"`
}

var (
	errPurchaseReturnStale = &problem.Problem{
		Status: http.StatusPreconditionFailed,
		Detail: "The return changed since that ETag was read; read it again for its current ETag.",
	}
	errPurchaseReturnVoided = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The return is voided and can't be changed.",
	}
	errPurchaseFilter = &problem.Problem{Status: http.StatusBadRequest, Detail: "purchase_id must be a purchase ID, given once."}
)

// createPurchaseReturn stores a new return and answers 201 with it. A replay of an
// Idempotency-Key answers as the original did, and says so.
func (a *api) createPurchaseReturn(w http.ResponseWriter, r *http.Request) error {
	var in newPurchaseReturnRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	purchaseReturn, replayed, err := a.o.PurchaseReturns.Create(r.Context(), a.actorOf(r), key, ledger.NewPurchaseReturn{
		PurchaseID: in.PurchaseID,
		Note:       in.Note,
		Lines:      newPurchaseReturnLines(in.Lines),
	})
	if errors.Is(err, ledger.ErrNoPurchase) {
		return unknownDocument("purchase_id", "there is no such purchase")
	}
	if err != nil {
		return a.purchaseReturnChangeProblem(r.Context(), err)
	}
	body, err := a.purchaseReturnBody(r, purchaseReturn)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/purchase-returns/"+strconv.FormatInt(purchaseReturn.ID, 10))
	w.Header().Set("ETag", etag(purchaseReturn.Version))
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	return writeJSONStatus(w, http.StatusCreated, body)
}

// putPurchaseReturn replaces a return's note and lines with the body and answers 200
// with the return and its ETag. The checks run in the order a client is
// answered: If-Match first, then the body, then the store's own refusals in
// its order. An edit that changes nothing answers the return as it is.
func (a *api) putPurchaseReturn(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	var in editPurchaseReturnRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	purchaseReturn, err := a.o.PurchaseReturns.Edit(r.Context(), a.actorOf(r), id, version, ledger.EditPurchaseReturn{
		Note:  in.Note,
		Lines: newPurchaseReturnLines(in.Lines),
	})
	if err != nil {
		return a.purchaseReturnChangeProblem(r.Context(), err)
	}
	return a.writePurchaseReturn(w, r, purchaseReturn)
}

// voidPurchaseReturn voids a return and answers 200 with it and its ETag. The checks
// run in the order a client is answered: If-Match first, then the store's
// own refusals in its order.
func (a *api) voidPurchaseReturn(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	purchaseReturn, err := a.o.PurchaseReturns.Void(r.Context(), a.actorOf(r), id, version)
	if err != nil {
		return a.purchaseReturnChangeProblem(r.Context(), err)
	}
	return a.writePurchaseReturn(w, r, purchaseReturn)
}

// writePurchaseReturn answers return as a 200 with its ETag.
func (a *api) writePurchaseReturn(w http.ResponseWriter, r *http.Request, purchaseReturn ledger.PurchaseReturn) error {
	body, err := a.purchaseReturnBody(r, purchaseReturn)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(purchaseReturn.Version))
	return writeJSON(w, body)
}

// getPurchaseReturn answers one return with its ETag.
func (a *api) getPurchaseReturn(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	purchaseReturn, err := a.o.PurchaseReturns.Get(r.Context(), id)
	if err != nil {
		return purchaseReturnProblem(err)
	}
	return a.writePurchaseReturn(w, r, purchaseReturn)
}

// listPurchaseReturns pages through the returns, newest first, filtered by purchase_id
// and voided=include.
func (a *api) listPurchaseReturns(w http.ResponseWriter, r *http.Request) error {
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
	f, err := readPurchaseReturnFilter(r)
	if err != nil {
		return err
	}
	rows, err := a.o.PurchaseReturns.List(r.Context(), f, after, limit+1)
	if err != nil {
		return purchaseReturnProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	// The page is cut first, on the rows, as their cursor needs the exact time
	// the body drops.
	kept := newPageBy(r, limit, rows, purchaseReturnCursor)
	bodies, err := newPurchaseReturnRowBodies(kept.Items, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, page[purchaseReturnRowBody]{Items: bodies, Next: kept.Next})
}

// listPurchaseReturnsOfPurchase pages through the returns of one purchase, voided
// ones included, newest first, as the list of every return does. An unknown
// purchase is 404.
func (a *api) listPurchaseReturnsOfPurchase(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	limit, cursor, hasCursor, err := readLimitAndCursor(r)
	if err != nil {
		return err
	}
	var after ledger.Cursor
	if hasCursor {
		if after, ok = decodeDocumentCursor(cursor); !ok {
			return errBadCursor
		}
	}
	if _, err := a.o.Purchases.Get(r.Context(), id); err != nil {
		return purchaseProblem(err)
	}
	f := ledger.PurchaseReturnFilter{PurchaseID: id, IncludeVoided: true}
	rows, err := a.o.PurchaseReturns.List(r.Context(), f, after, limit+1)
	if err != nil {
		return purchaseReturnProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	kept := newPageBy(r, limit, rows, purchaseReturnCursor)
	bodies, err := newPurchaseReturnRowBodies(kept.Items, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, page[purchaseReturnRowBody]{Items: bodies, Next: kept.Next})
}

// readPurchaseReturnFilter reads a list of returns' purchase_id and voided from r's
// query, each at most once. A value that can't be read is a 400 problem.
func readPurchaseReturnFilter(r *http.Request) (ledger.PurchaseReturnFilter, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return ledger.PurchaseReturnFilter{}, errBadQuery
	}
	var f ledger.PurchaseReturnFilter
	if values, ok := q["purchase_id"]; ok {
		if f.PurchaseID, ok = oneID(values); !ok {
			return ledger.PurchaseReturnFilter{}, errPurchaseFilter
		}
	}
	if values, ok := q["voided"]; ok {
		if len(values) != 1 || values[0] != "include" {
			return ledger.PurchaseReturnFilter{}, errVoidedFilter
		}
		f.IncludeVoided = true
	}
	return f, nil
}

// newPurchaseReturnLines is the lines in asks for, as the store takes them.
func newPurchaseReturnLines(in []newPurchaseReturnLineIn) []ledger.NewPurchaseReturnLine {
	lines := make([]ledger.NewPurchaseReturnLine, 0, len(in))
	for _, l := range in {
		lines = append(lines, ledger.NewPurchaseReturnLine{PurchaseLineNo: l.PurchaseLineNo, Quantity: l.Quantity})
	}
	return lines
}

// purchaseReturnCursor is the cursor that continues after row: its creation time in
// milliseconds and its ID.
func purchaseReturnCursor(row ledger.PurchaseReturnRow) string {
	return encodeParts(strconv.FormatInt(row.CreatedAt.UnixMilli(), 10), strconv.FormatInt(row.ID, 10))
}

// newPurchaseReturnRowBodies shows rows, their money formatted in cur.
func newPurchaseReturnRowBodies(rows []ledger.PurchaseReturnRow, cur *currency.Currency) ([]purchaseReturnRowBody, error) {
	bodies := make([]purchaseReturnRowBody, 0, len(rows))
	for _, row := range rows {
		total, err := formatMoney(cur, row.Total)
		if err != nil {
			return nil, err
		}
		bodies = append(bodies, purchaseReturnRowBody{
			ID:         row.ID,
			PurchaseID: row.PurchaseID,
			Note:       optionalText(row.Note),
			LineCount:  row.Lines,
			Units:      row.Units,
			Total:      total,
			MadeBy:     optionalID(row.MadeByID),
			CreatedAt:  timestamp(row.CreatedAt),
			VoidedAt:   optionalTimestamp(row.VoidedAt),
			Version:    row.Version,
		})
	}
	return bodies, nil
}

// purchaseReturnBody shows return with its money in the stored currency.
func (a *api) purchaseReturnBody(r *http.Request, purchaseReturn ledger.PurchaseReturn) (purchaseReturnBody, error) {
	cur, err := a.currency(r.Context())
	if err != nil {
		return purchaseReturnBody{}, err
	}
	return newPurchaseReturnBody(purchaseReturn, cur)
}

// shownPurchaseReturnLines are the lines of f a body shows. A live return shows its
// live lines. A voided return shows the lines its void removed, which are the
// ones it held just before: its void removed them at its own version.
func shownPurchaseReturnLines(f ledger.PurchaseReturn) []ledger.PurchaseReturnLine {
	isVoided := !f.VoidedAt.IsZero()
	shown := make([]ledger.PurchaseReturnLine, 0, len(f.Lines))
	for _, l := range f.Lines {
		isShown := l.RemovedAt.IsZero()
		if isVoided {
			isShown = !l.RemovedAt.IsZero() && l.Version == f.Version
		}
		if isShown {
			shown = append(shown, l)
		}
	}
	return shown
}

// newPurchaseReturnBody shows f, its money formatted in cur, which is nil before a
// currency is set. A voided return shows the lines its void removed and
// their total.
func newPurchaseReturnBody(f ledger.PurchaseReturn, cur *currency.Currency) (purchaseReturnBody, error) {
	body := purchaseReturnBody{
		ID:         f.ID,
		PurchaseID: f.PurchaseID,
		Note:       optionalText(f.Note),
		Lines:      make([]purchaseReturnLineBody, 0, len(f.Lines)),
		VoidedAt:   optionalTimestamp(f.VoidedAt),
		MadeBy:     optionalID(f.MadeByID),
		VoidedBy:   optionalID(f.VoidedByID),
		Version:    f.Version,
		CreatedAt:  timestamp(f.CreatedAt),
		UpdatedAt:  timestamp(f.UpdatedAt),
	}
	var total int64
	for _, l := range shownPurchaseReturnLines(f) {
		// A line's total has the limits of a line's cost.
		lineTotal, err := costing.LineCost(l.Quantity, l.UnitCost)
		if err != nil {
			return purchaseReturnBody{}, fmt.Errorf("total line %d of return %d: %w", l.LineNo, f.ID, err)
		}
		line := purchaseReturnLineBody{LineNo: l.LineNo, PurchaseLineNo: l.PurchaseLineNo, ItemID: l.ItemID, Quantity: l.Quantity}
		if line.UnitCost, err = formatMoney(cur, l.UnitCost); err != nil {
			return purchaseReturnBody{}, err
		}
		if line.LineTotal, err = formatMoney(cur, lineTotal); err != nil {
			return purchaseReturnBody{}, err
		}
		body.Lines = append(body.Lines, line)
		total += lineTotal
	}
	var err error
	if body.Total, err = formatMoney(cur, total); err != nil {
		return purchaseReturnBody{}, err
	}
	return body, nil
}

// purchaseReturnProblem answers the ledger's refusals, each with a fixed sentence
// rather than the wrapped error's text. Anything else passes on as a server
// error.
func purchaseReturnProblem(err error) error {
	if ve, ok := errors.AsType[*ledger.ValidationError](err); ok {
		return validationProblem(ve)
	}
	switch {
	case errors.Is(err, ledger.ErrNoPurchaseReturn), errors.Is(err, ledger.ErrNoPurchase):
		return errNotFound
	case errors.Is(err, ledger.ErrStale):
		return errPurchaseReturnStale
	case errors.Is(err, ledger.ErrPurchaseReturnVoided):
		return errPurchaseReturnVoided
	case errors.Is(err, ledger.ErrVoided):
		return errPurchaseVoided
	case errors.Is(err, idempotency.ErrBadKey):
		return errBadKey
	case errors.Is(err, idempotency.ErrKeyReused):
		return errKeyReused
	}
	return err
}

// purchaseReturnChangeProblem answers a refused create, edit or void of a return.
// Archived items, limits and stock that would fall below zero are a 409
// naming every refusal: an archived line at its purchase_line_no and any other at
// /lines with its item, as a return's lines don't name items. Anything else
// is answered as purchaseReturnProblem does.
func (a *api) purchaseReturnChangeProblem(ctx context.Context, err error) error {
	refusals := changeRefusals(err)
	if len(refusals) == 0 {
		return purchaseReturnProblem(err)
	}
	fields, err := a.changeFields(ctx, refusals, map[int64]int{})
	if err != nil {
		return err
	}
	for i, f := range fields {
		if pointer, ok := strings.CutSuffix(f.Pointer, "/item_id"); ok {
			fields[i].Pointer = pointer + "/purchase_line_no"
		}
	}
	return &problem.Problem{
		Status: http.StatusConflict,
		Detail: "Some lines can't be changed; errors says which and why.",
		Fields: fields,
	}
}
