package api

import (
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
	MadeBy    *int64 `json:"made_by"`
	Version   int64  `json:"version"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// saleLineBody is one line of a sale; money is a decimal string in the
// stored currency.
type saleLineBody struct {
	LineNo    int64  `json:"line_no"`
	ItemID    int64  `json:"item_id"`
	Quantity  int64  `json:"quantity"`
	UnitPrice string `json:"unit_price"`
	LineTotal string `json:"line_total"`
}

// saleRowBody is a sale as a list shows it, without its lines.
type saleRowBody struct {
	ID        int64   `json:"id"`
	Client    *string `json:"client"`
	Reference *string `json:"reference"`
	LineCount int     `json:"line_count"`
	Total     string  `json:"total"`
	VoidedAt  *string `json:"voided_at"`
	MadeBy    *int64  `json:"made_by"`
	CreatedAt string  `json:"created_at"`
}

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
	lines := make([]ledger.NewSaleLine, 0, len(in.Lines))
	for _, l := range in.Lines {
		lines = append(lines, ledger.NewSaleLine{ItemID: l.ItemID, Quantity: l.Quantity, UnitPrice: l.UnitPrice})
	}
	sale, replayed, err := a.o.Sales.Create(r.Context(), a.actorOf(r), key, ledger.NewSale{
		Client:    in.Client,
		Reference: in.Reference,
		Note:      in.Note,
		Lines:     lines,
	})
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

// getSale answers one sale with its ETag.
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
	w.Header().Set("ETag", etag(sale.Version))
	return writeJSON(w, body)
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
		bodies = append(bodies, saleRowBody{
			ID:        row.ID,
			Client:    optionalText(row.Client),
			Reference: optionalText(row.Reference),
			LineCount: row.Lines,
			Total:     total,
			VoidedAt:  optionalTimestamp(row.VoidedAt),
			MadeBy:    optionalID(row.MadeByID),
			CreatedAt: timestamp(row.CreatedAt),
		})
	}
	return writeJSON(w, page[saleRowBody]{Items: bodies, Next: kept.Next})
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
	total, err := formatMoney(cur, s.Total)
	if err != nil {
		return saleBody{}, err
	}
	body := saleBody{
		ID:        s.ID,
		Client:    optionalText(s.Client),
		Reference: optionalText(s.Reference),
		Note:      optionalText(s.Note),
		Lines:     make([]saleLineBody, 0, len(s.Lines)),
		Total:     total,
		VoidedAt:  optionalTimestamp(s.VoidedAt),
		MadeBy:    optionalID(s.MadeByID),
		Version:   s.Version,
		CreatedAt: timestamp(s.CreatedAt),
		UpdatedAt: timestamp(s.UpdatedAt),
	}
	for _, l := range s.Lines {
		// A removed line is no longer part of the sale. None can be removed
		// yet, but the total already leaves them out.
		if !l.RemovedAt.IsZero() {
			continue
		}
		// A line's total has the limits of a line's cost.
		lineTotal, err := costing.LineCost(l.Quantity, l.UnitPrice)
		if err != nil {
			return saleBody{}, fmt.Errorf("total line %d of sale %d: %w", l.LineNo, s.ID, err)
		}
		line := saleLineBody{LineNo: l.LineNo, ItemID: l.ItemID, Quantity: l.Quantity}
		if line.UnitPrice, err = formatMoney(cur, l.UnitPrice); err != nil {
			return saleBody{}, err
		}
		if line.LineTotal, err = formatMoney(cur, lineTotal); err != nil {
			return saleBody{}, err
		}
		body.Lines = append(body.Lines, line)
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
