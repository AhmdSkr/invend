package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/problem"
)

// newSaleRequest is the body that creates a sale. A line's missing number
// reaches the store as 0 and a missing price as "", which it refuses as bad
// values.
type newSaleRequest struct {
	Client    string        `json:"client"`
	Reference string        `json:"reference"`
	Note      string        `json:"note"`
	Lines     []newSaleLine `json:"lines"`
}

// newSaleLine is one line of a new sale; unit_price is a decimal string in
// the stored currency.
type newSaleLine struct {
	ItemID    int64  `json:"item_id"`
	Quantity  int64  `json:"quantity"`
	UnitPrice string `json:"unit_price"`
}

// saleBody is a sale as the API shows it. Optional text that is absent is
// null, never "". What its goods cost is never shown.
type saleBody struct {
	ID        int64          `json:"id"`
	Client    *string        `json:"client"`
	Reference *string        `json:"reference"`
	Note      *string        `json:"note"`
	Lines     []saleLineBody `json:"lines"`
	Total     string         `json:"total"`
	VoidedAt  *string        `json:"voided_at"`
	// MadeBy is null when the audit holds no first action for the sale.
	MadeBy *int64 `json:"made_by"`
	// VoidedBy is null while the sale is live and where the audit holds no void action for it.
	VoidedBy  *int64 `json:"voided_by"`
	Version   int64  `json:"version"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// saleLineBody is one line of a sale; money is a decimal string in the
// stored currency.
type saleLineBody struct {
	LineNo   int64 `json:"line_no"`
	ItemID   int64 `json:"item_id"`
	Quantity int64 `json:"quantity"`
	// Refunded is how many of Quantity live refunds bring back.
	Refunded  int64  `json:"refunded"`
	UnitPrice string `json:"unit_price"`
	LineTotal string `json:"line_total"`
}

// saleWithRefundsBody is a sale as a read of it shows it: the sale and the
// refunds made of it, which are only read and are never part of what an edit
// sends.
type saleWithRefundsBody struct {
	saleBody
	Refunds []saleRefundBody `json:"refunds"`
}

// saleRefundBody is a refund of a sale in brief: its version and the units
// it brings back of each sale line. A voided refund shows the lines it held.
type saleRefundBody struct {
	ID       int64                `json:"id"`
	Version  int64                `json:"version"`
	VoidedAt *string              `json:"voided_at"`
	Lines    []saleRefundLineBody `json:"lines"`
}

// saleRefundLineBody is units brought back of the sale line SaleLineNo.
type saleRefundLineBody struct {
	SaleLineNo int64 `json:"sale_line_no"`
	Quantity   int64 `json:"quantity"`
}

// saleRowBody is a sale as a list shows it, without its lines.
type saleRowBody struct {
	ID        int64   `json:"id"`
	Client    *string `json:"client"`
	Reference *string `json:"reference"`
	LineCount int     `json:"line_count"`
	Total     string  `json:"total"`
	Refunded  string  `json:"refunded"`
	VoidedAt  *string `json:"voided_at"`
	MadeBy    *int64  `json:"made_by"`
	CreatedAt string  `json:"created_at"`
}

var (
	errSaleStale = &problem.Problem{
		Status: http.StatusPreconditionFailed,
		Detail: "The sale changed since that ETag was read; read it again for its current ETag.",
	}
	errSaleVoided = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The sale is voided and can't be changed.",
	}
	errSaleNotVoided = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The sale is not voided, so it can't be restored.",
	}
)

// createSale stores a new sale and answers 201 with it. A replay of an
// Idempotency-Key answers as the original did, and says so.
func (a *api) createSale(w http.ResponseWriter, r *http.Request) error {
	var in newSaleRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	sale, replayed, err := a.o.Sales.Create(r.Context(), a.actorOf(r), key, in.newSale())
	if err != nil {
		return saleProblem(err)
	}
	body, err := a.saleBody(r, sale)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/sales/"+strconv.FormatInt(sale.ID, 10))
	w.Header().Set("ETag", etag(sale.Version))
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	return writeJSONStatus(w, http.StatusCreated, body)
}

// putSale replaces a sale with the body, which is read as a new sale's is,
// and answers 200 with the sale and its ETag. The checks run in the order a
// client is answered: If-Match first, then the body, then the store's own
// refusals in its order. An edit that changes nothing answers the sale as it
// is.
func (a *api) putSale(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	var in newSaleRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	sale, err := a.o.Sales.Edit(r.Context(), a.actorOf(r), id, ledger.SaleEdit{
		Version: version,
		Sale:    in.newSale(),
	})
	if err != nil {
		return a.saleChangeProblem(r.Context(), err, in.Lines)
	}
	return a.writeSale(w, r, sale)
}

// voidSale voids a sale and answers 200 with it and its ETag. The checks run
// in the order a client is answered: If-Match first, then the store's own
// refusals in its order.
func (a *api) voidSale(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	sale, err := a.o.Sales.Void(r.Context(), a.actorOf(r), id, version)
	if err != nil {
		return a.saleChangeProblem(r.Context(), err, []newSaleLine{})
	}
	return a.writeSale(w, r, sale)
}

// restoreSale restores a voided sale and answers 200 with it and its ETag.
// The checks run in the order a client is answered: If-Match first, then the
// store's own refusals in its order.
func (a *api) restoreSale(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	sale, err := a.o.Sales.Restore(r.Context(), a.actorOf(r), id, version)
	if err != nil {
		return a.saleChangeProblem(r.Context(), err, []newSaleLine{})
	}
	return a.writeSale(w, r, sale)
}

// writeSale answers sale as a 200 with its ETag.
func (a *api) writeSale(w http.ResponseWriter, r *http.Request, sale ledger.Sale) error {
	body, err := a.saleBody(r, sale)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(sale.Version))
	return writeJSON(w, body)
}

// getSale answers one sale with its ETag and its refunds. The refunds are
// listed in one read and each one's lines are read with one read of its own.
func (a *api) getSale(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	sale, err := a.o.Sales.Get(r.Context(), id)
	if err != nil {
		return saleProblem(err)
	}
	body, err := a.saleBody(r, sale)
	if err != nil {
		return err
	}
	refunds, err := a.saleRefunds(r.Context(), id)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(sale.Version))
	return writeJSON(w, saleWithRefundsBody{saleBody: body, Refunds: refunds})
}

// saleRefunds shows the refunds of the sale saleID, voided ones included,
// oldest first.
func (a *api) saleRefunds(ctx context.Context, saleID int64) ([]saleRefundBody, error) {
	rows, err := a.o.Refunds.ListForSale(ctx, saleID)
	if err != nil {
		return nil, refundProblem(err)
	}
	bodies := make([]saleRefundBody, 0, len(rows))
	for _, row := range rows {
		refund, err := a.o.Refunds.Get(ctx, row.ID)
		if err != nil {
			return nil, refundProblem(err)
		}
		body := saleRefundBody{
			ID:       refund.ID,
			Version:  refund.Version,
			VoidedAt: optionalTimestamp(refund.VoidedAt),
			Lines:    []saleRefundLineBody{},
		}
		for _, l := range shownRefundLines(refund) {
			body.Lines = append(body.Lines, saleRefundLineBody{SaleLineNo: l.SaleLineNo, Quantity: l.Quantity})
		}
		bodies = append(bodies, body)
	}
	return bodies, nil
}

// listSales pages through the sales, newest first, filtered by q, item,
// from, to, made_by and voided=include.
func (a *api) listSales(w http.ResponseWriter, r *http.Request) error {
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
	rows, err := a.o.Sales.ListAfter(r.Context(), f, after, limit+1)
	if err != nil {
		return saleProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	// The page is cut first, on the rows, as their cursor needs the exact time
	// the body drops.
	kept := newPageBy(r, limit, rows, saleCursor)
	bodies := make([]saleRowBody, 0, len(kept.Items))
	for _, row := range kept.Items {
		total, err := formatMoney(cur, row.Total)
		if err != nil {
			return err
		}
		refunded, err := formatMoney(cur, row.Refunded)
		if err != nil {
			return err
		}
		bodies = append(bodies, saleRowBody{
			ID:        row.ID,
			Client:    optionalText(row.Client),
			Reference: optionalText(row.Reference),
			LineCount: row.Lines,
			Total:     total,
			Refunded:  refunded,
			VoidedAt:  optionalTimestamp(row.VoidedAt),
			MadeBy:    optionalID(row.MadeByID),
			CreatedAt: timestamp(row.CreatedAt),
		})
	}
	return writeJSON(w, page[saleRowBody]{Items: bodies, Next: kept.Next})
}

// newSale is the sale in asks for, as the store takes it.
func (in newSaleRequest) newSale() ledger.NewSale {
	lines := make([]ledger.NewSaleLine, 0, len(in.Lines))
	for _, l := range in.Lines {
		lines = append(lines, ledger.NewSaleLine{ItemID: l.ItemID, Quantity: l.Quantity, UnitPrice: l.UnitPrice})
	}
	return ledger.NewSale{
		Client:    in.Client,
		Reference: in.Reference,
		Note:      in.Note,
		Lines:     lines,
	}
}

// saleCursor is the cursor that continues after row: its creation time in
// milliseconds and its ID.
func saleCursor(row ledger.SaleRow) string {
	return encodeParts(strconv.FormatInt(row.CreatedAt.UnixMilli(), 10), strconv.FormatInt(row.ID, 10))
}

// saleBody shows sale with its money in the stored currency.
func (a *api) saleBody(r *http.Request, sale ledger.Sale) (saleBody, error) {
	cur, err := a.currency(r.Context())
	if err != nil {
		return saleBody{}, err
	}
	return newSaleBody(sale, cur)
}

// newSaleBody shows sale, its money formatted in cur, which is nil before a
// currency is set.
func newSaleBody(s ledger.Sale, cur *currency.Currency) (saleBody, error) {
	body := saleBody{
		ID:        s.ID,
		Client:    optionalText(s.Client),
		Reference: optionalText(s.Reference),
		Note:      optionalText(s.Note),
		Lines:     make([]saleLineBody, 0, len(s.Lines)),
		VoidedAt:  optionalTimestamp(s.VoidedAt),
		MadeBy:    optionalID(s.MadeByID),
		VoidedBy:  optionalID(s.VoidedByID),
		Version:   s.Version,
		CreatedAt: timestamp(s.CreatedAt),
		UpdatedAt: timestamp(s.UpdatedAt),
	}
	isVoided := !s.VoidedAt.IsZero()
	var total int64
	for _, l := range s.Lines {
		// A live sale leaves out its removed lines, which an edit removed. A
		// voided sale shows the lines its void removed, which are the ones it
		// held just before, and its total. A void removes them at its own
		// version.
		isShown := l.RemovedAt.IsZero()
		if isVoided {
			isShown = !l.RemovedAt.IsZero() && l.Version == s.Version
		}
		if !isShown {
			continue
		}
		// A line's total has the limits of a line's cost.
		lineTotal, err := costing.LineCost(l.Quantity, l.UnitPrice)
		if err != nil {
			return saleBody{}, fmt.Errorf("total line %d of sale %d: %w", l.LineNo, s.ID, err)
		}
		line := saleLineBody{LineNo: l.LineNo, ItemID: l.ItemID, Quantity: l.Quantity, Refunded: l.Refunded}
		if line.UnitPrice, err = formatMoney(cur, l.UnitPrice); err != nil {
			return saleBody{}, err
		}
		if line.LineTotal, err = formatMoney(cur, lineTotal); err != nil {
			return saleBody{}, err
		}
		body.Lines = append(body.Lines, line)
		total += lineTotal
	}
	var err error
	if body.Total, err = formatMoney(cur, total); err != nil {
		return saleBody{}, err
	}
	return body, nil
}

// saleProblem answers the ledger's refusals, each with a fixed sentence or
// the item it names rather than the wrapped error's text. Anything else
// passes on as a server error.
func saleProblem(err error) error {
	if ve, ok := errors.AsType[*ledger.ValidationError](err); ok {
		// A line that could be checked and is refused is named after the bad
		// fields, as a 409 names it.
		p := validationProblem(ve)
		p.Fields = append(p.Fields, lineFields(ledger.LineErrors(err))...)
		return p
	}
	if refusals := ledger.LineErrors(err); len(refusals) > 0 {
		return lineProblem("Some lines can't be sold; errors says which and why.", refusals)
	}
	switch {
	case errors.Is(err, ledger.ErrNoSale):
		return errNotFound
	case errors.Is(err, ledger.ErrStale):
		return errSaleStale
	case errors.Is(err, ledger.ErrSaleVoided):
		return errSaleVoided
	case errors.Is(err, ledger.ErrSaleNotVoided):
		return errSaleNotVoided
	case errors.Is(err, ledger.ErrSearchTooLong):
		return errSearch
	case errors.Is(err, idempotency.ErrBadKey):
		return errBadKey
	case errors.Is(err, idempotency.ErrKeyReused):
		return errKeyReused
	case errors.Is(err, ledger.ErrArchived):
		return &problem.Problem{Status: http.StatusConflict, Detail: "An item on the sale is archived."}
	case errors.Is(err, ledger.ErrNotEnoughStock):
		return &problem.Problem{Status: http.StatusConflict, Detail: "An item on the sale has less in stock than the sale takes."}
	}
	return err
}

// saleChangeProblem answers a refused edit, void or restore of a sale. Archived
// items, limits and stock that would fall below zero are a 409 naming every
// refused line, with lines the line items of the request, none for a void or
// restore; anything
// else is answered as saleProblem does.
func (a *api) saleChangeProblem(ctx context.Context, err error, lines []newSaleLine) error {
	refusals := changeRefusals(err)
	if len(refusals) == 0 {
		return saleProblem(err)
	}
	indexOf := map[int64]int{}
	for i, l := range lines {
		if _, ok := indexOf[l.ItemID]; !ok {
			indexOf[l.ItemID] = i
		}
	}
	fields, err := a.changeFields(ctx, refusals, indexOf)
	if err != nil {
		return err
	}
	return &problem.Problem{
		Status: http.StatusConflict,
		Detail: "Some lines can't be changed; errors says which and why.",
		Fields: fields,
	}
}
