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

// newRefundRequest is the body that creates a refund. A line's missing
// number or quantity reaches the store as 0, which it refuses as bad values.
type newRefundRequest struct {
	SaleID int64             `json:"sale_id"`
	Note   string            `json:"note"`
	Lines  []newRefundLineIn `json:"lines"`
}

// editRefundRequest is the body that replaces a refund: its note and its
// whole set of lines. The sale is the refund's own and is not sent.
type editRefundRequest struct {
	Note  string            `json:"note"`
	Lines []newRefundLineIn `json:"lines"`
}

// newRefundLineIn is one line of a refund as sent: the number of the sale's
// line it brings units back of, and how many.
type newRefundLineIn struct {
	SaleLineNo int64 `json:"sale_line_no"`
	Quantity   int64 `json:"quantity"`
}

// refundBody is a refund as the API shows it. Optional text that is absent
// is null, never "". What its goods cost is never shown.
type refundBody struct {
	ID     int64            `json:"id"`
	SaleID int64            `json:"sale_id"`
	Note   *string          `json:"note"`
	Lines  []refundLineBody `json:"lines"`
	Total  string           `json:"total"`
	// VoidedAt is null while the refund is live.
	VoidedAt *string `json:"voided_at"`
	// MadeBy is null when the audit holds no first action for the refund.
	MadeBy *int64 `json:"made_by"`
	// VoidedBy is null while the refund is live and where the audit holds no void action for it.
	VoidedBy  *int64 `json:"voided_by"`
	Version   int64  `json:"version"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// refundLineBody is one line of a refund; money is a decimal string in the
// stored currency.
type refundLineBody struct {
	LineNo     int64  `json:"line_no"`
	SaleLineNo int64  `json:"sale_line_no"`
	ItemID     int64  `json:"item_id"`
	Quantity   int64  `json:"quantity"`
	UnitPrice  string `json:"unit_price"`
	LineTotal  string `json:"line_total"`
}

// refundRowBody is a refund as a list shows it, with how many lines and
// units it holds in place of its lines.
type refundRowBody struct {
	ID        int64   `json:"id"`
	SaleID    int64   `json:"sale_id"`
	Note      *string `json:"note"`
	LineCount int     `json:"line_count"`
	Units     int64   `json:"units"`
	Total     string  `json:"total"`
	MadeBy    *int64  `json:"made_by"`
	CreatedAt string  `json:"created_at"`
	VoidedAt  *string `json:"voided_at"`
	Version   int64   `json:"version"`
}

var (
	errRefundStale = &problem.Problem{
		Status: http.StatusPreconditionFailed,
		Detail: "The refund changed since that ETag was read; read it again for its current ETag.",
	}
	errRefundVoided = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The refund is voided and can't be changed.",
	}
	errSaleFilter = &problem.Problem{Status: http.StatusBadRequest, Detail: "sale_id must be a sale ID, given once."}
)

// createRefund stores a new refund and answers 201 with it. A replay of an
// Idempotency-Key answers as the original did, and says so.
func (a *api) createRefund(w http.ResponseWriter, r *http.Request) error {
	var in newRefundRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	refund, replayed, err := a.o.Refunds.Create(r.Context(), a.actorOf(r), key, ledger.NewRefund{
		SaleID: in.SaleID,
		Note:   in.Note,
		Lines:  newRefundLines(in.Lines),
	})
	if errors.Is(err, ledger.ErrNoSale) {
		return unknownDocument("sale_id", "there is no such sale")
	}
	if err != nil {
		return a.refundChangeProblem(r.Context(), err)
	}
	body, err := a.refundBody(r, refund)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/refunds/"+strconv.FormatInt(refund.ID, 10))
	w.Header().Set("ETag", etag(refund.Version))
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	return writeJSONStatus(w, http.StatusCreated, body)
}

// putRefund replaces a refund's note and lines with the body and answers 200
// with the refund and its ETag. The checks run in the order a client is
// answered: If-Match first, then the body, then the store's own refusals in
// its order. An edit that changes nothing answers the refund as it is.
func (a *api) putRefund(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	var in editRefundRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	refund, err := a.o.Refunds.Edit(r.Context(), a.actorOf(r), id, version, ledger.EditRefund{
		Note:  in.Note,
		Lines: newRefundLines(in.Lines),
	})
	if err != nil {
		return a.refundChangeProblem(r.Context(), err)
	}
	return a.writeRefund(w, r, refund)
}

// voidRefund voids a refund and answers 200 with it and its ETag. The checks
// run in the order a client is answered: If-Match first, then the store's
// own refusals in its order.
func (a *api) voidRefund(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	refund, err := a.o.Refunds.Void(r.Context(), a.actorOf(r), id, version)
	if err != nil {
		return a.refundChangeProblem(r.Context(), err)
	}
	return a.writeRefund(w, r, refund)
}

// writeRefund answers refund as a 200 with its ETag.
func (a *api) writeRefund(w http.ResponseWriter, r *http.Request, refund ledger.Refund) error {
	body, err := a.refundBody(r, refund)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(refund.Version))
	return writeJSON(w, body)
}

// getRefund answers one refund with its ETag.
func (a *api) getRefund(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	refund, err := a.o.Refunds.Get(r.Context(), id)
	if err != nil {
		return refundProblem(err)
	}
	return a.writeRefund(w, r, refund)
}

// listRefunds pages through the refunds, newest first, filtered by sale_id
// and voided=include.
func (a *api) listRefunds(w http.ResponseWriter, r *http.Request) error {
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
	f, err := readRefundFilter(r)
	if err != nil {
		return err
	}
	rows, err := a.o.Refunds.List(r.Context(), f, after, limit+1)
	if err != nil {
		return refundProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	// The page is cut first, on the rows, as their cursor needs the exact time
	// the body drops.
	kept := newPageBy(r, limit, rows, refundCursor)
	bodies, err := newRefundRowBodies(kept.Items, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, page[refundRowBody]{Items: bodies, Next: kept.Next})
}

// listSaleRefunds pages through the refunds of one sale, voided ones included,
// newest first, as the list of every refund does. An unknown sale is 404.
func (a *api) listSaleRefunds(w http.ResponseWriter, r *http.Request) error {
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
	if _, err := a.o.Sales.Get(r.Context(), id); err != nil {
		return saleProblem(err)
	}
	f := ledger.RefundFilter{SaleID: id, IncludeVoided: true}
	rows, err := a.o.Refunds.List(r.Context(), f, after, limit+1)
	if err != nil {
		return refundProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	kept := newPageBy(r, limit, rows, refundCursor)
	bodies, err := newRefundRowBodies(kept.Items, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, page[refundRowBody]{Items: bodies, Next: kept.Next})
}

// readRefundFilter reads a list of refunds' sale_id and voided from r's
// query, each at most once. A value that can't be read is a 400 problem.
func readRefundFilter(r *http.Request) (ledger.RefundFilter, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return ledger.RefundFilter{}, errBadQuery
	}
	var f ledger.RefundFilter
	if values, ok := q["sale_id"]; ok {
		if f.SaleID, ok = oneID(values); !ok {
			return ledger.RefundFilter{}, errSaleFilter
		}
	}
	if values, ok := q["voided"]; ok {
		if len(values) != 1 || values[0] != "include" {
			return ledger.RefundFilter{}, errVoidedFilter
		}
		f.IncludeVoided = true
	}
	return f, nil
}

// newRefundLines is the lines in asks for, as the store takes them.
func newRefundLines(in []newRefundLineIn) []ledger.NewRefundLine {
	lines := make([]ledger.NewRefundLine, 0, len(in))
	for _, l := range in {
		lines = append(lines, ledger.NewRefundLine{SaleLineNo: l.SaleLineNo, Quantity: l.Quantity})
	}
	return lines
}

// refundCursor is the cursor that continues after row: its creation time in
// milliseconds and its ID.
func refundCursor(row ledger.RefundRow) string {
	return encodeParts(strconv.FormatInt(row.CreatedAt.UnixMilli(), 10), strconv.FormatInt(row.ID, 10))
}

// newRefundRowBodies shows rows, their money formatted in cur.
func newRefundRowBodies(rows []ledger.RefundRow, cur *currency.Currency) ([]refundRowBody, error) {
	bodies := make([]refundRowBody, 0, len(rows))
	for _, row := range rows {
		total, err := formatMoney(cur, row.Total)
		if err != nil {
			return nil, err
		}
		bodies = append(bodies, refundRowBody{
			ID:        row.ID,
			SaleID:    row.SaleID,
			Note:      optionalText(row.Note),
			LineCount: row.Lines,
			Units:     row.Units,
			Total:     total,
			MadeBy:    optionalID(row.MadeByID),
			CreatedAt: timestamp(row.CreatedAt),
			VoidedAt:  optionalTimestamp(row.VoidedAt),
			Version:   row.Version,
		})
	}
	return bodies, nil
}

// refundBody shows refund with its money in the stored currency.
func (a *api) refundBody(r *http.Request, refund ledger.Refund) (refundBody, error) {
	cur, err := a.currency(r.Context())
	if err != nil {
		return refundBody{}, err
	}
	return newRefundBody(refund, cur)
}

// shownRefundLines are the lines of f a body shows. A live refund shows its
// live lines. A voided refund shows the lines its void removed, which are the
// ones it held just before: its void removed them at its own version.
func shownRefundLines(f ledger.Refund) []ledger.RefundLine {
	isVoided := !f.VoidedAt.IsZero()
	shown := make([]ledger.RefundLine, 0, len(f.Lines))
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

// newRefundBody shows f, its money formatted in cur, which is nil before a
// currency is set. A voided refund shows the lines its void removed and
// their total.
func newRefundBody(f ledger.Refund, cur *currency.Currency) (refundBody, error) {
	body := refundBody{
		ID:        f.ID,
		SaleID:    f.SaleID,
		Note:      optionalText(f.Note),
		Lines:     make([]refundLineBody, 0, len(f.Lines)),
		VoidedAt:  optionalTimestamp(f.VoidedAt),
		MadeBy:    optionalID(f.MadeByID),
		VoidedBy:  optionalID(f.VoidedByID),
		Version:   f.Version,
		CreatedAt: timestamp(f.CreatedAt),
		UpdatedAt: timestamp(f.UpdatedAt),
	}
	var total int64
	for _, l := range shownRefundLines(f) {
		// A line's total has the limits of a line's cost.
		lineTotal, err := costing.LineCost(l.Quantity, l.UnitPrice)
		if err != nil {
			return refundBody{}, fmt.Errorf("total line %d of refund %d: %w", l.LineNo, f.ID, err)
		}
		line := refundLineBody{LineNo: l.LineNo, SaleLineNo: l.SaleLineNo, ItemID: l.ItemID, Quantity: l.Quantity}
		if line.UnitPrice, err = formatMoney(cur, l.UnitPrice); err != nil {
			return refundBody{}, err
		}
		if line.LineTotal, err = formatMoney(cur, lineTotal); err != nil {
			return refundBody{}, err
		}
		body.Lines = append(body.Lines, line)
		total += lineTotal
	}
	var err error
	if body.Total, err = formatMoney(cur, total); err != nil {
		return refundBody{}, err
	}
	return body, nil
}

// unknownDocument answers a create that names a document that doesn't exist
// as a 422 at the field that names it.
func unknownDocument(field, reason string) *problem.Problem {
	return &problem.Problem{
		Status: http.StatusUnprocessableEntity,
		Detail: "Some fields hold values that can't be stored; errors says which and why.",
		Fields: []problem.Field{{Pointer: "/" + field, Detail: reason}},
	}
}

// refundProblem answers the ledger's refusals, each with a fixed sentence
// rather than the wrapped error's text. Anything else passes on as a server
// error.
func refundProblem(err error) error {
	if ve, ok := errors.AsType[*ledger.ValidationError](err); ok {
		return validationProblem(ve)
	}
	switch {
	case errors.Is(err, ledger.ErrNoRefund), errors.Is(err, ledger.ErrNoSale):
		return errNotFound
	case errors.Is(err, ledger.ErrStale):
		return errRefundStale
	case errors.Is(err, ledger.ErrRefundVoided):
		return errRefundVoided
	case errors.Is(err, ledger.ErrSaleVoided):
		return errSaleVoided
	case errors.Is(err, idempotency.ErrBadKey):
		return errBadKey
	case errors.Is(err, idempotency.ErrKeyReused):
		return errKeyReused
	}
	return err
}

// refundChangeProblem answers a refused create, edit or void of a refund.
// Archived items, limits and stock that would fall below zero are a 409
// naming every refusal: an archived line at its sale_line_no and any other at
// /lines with its item, as a refund's lines don't name items. Anything else
// is answered as refundProblem does.
func (a *api) refundChangeProblem(ctx context.Context, err error) error {
	refusals := changeRefusals(err)
	if len(refusals) == 0 {
		return refundProblem(err)
	}
	fields, err := a.changeFields(ctx, refusals, map[int64]int{})
	if err != nil {
		return err
	}
	for i, f := range fields {
		if pointer, ok := strings.CutSuffix(f.Pointer, "/item_id"); ok {
			fields[i].Pointer = pointer + "/sale_line_no"
		}
	}
	return &problem.Problem{
		Status: http.StatusConflict,
		Detail: "Some lines can't be changed; errors says which and why.",
		Fields: fields,
	}
}
