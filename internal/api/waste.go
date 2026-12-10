package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/problem"
)

// newWasteRequest is the body that creates a waste. A line's missing number
// reaches the store as 0, which it refuses as a bad value.
type newWasteRequest struct {
	Note  string         `json:"note"`
	Lines []newWasteLine `json:"lines"`
}

// newWasteLine is one line of a new waste. Its cost is the item's, worked out
// by the store, and is never sent.
type newWasteLine struct {
	ItemID   int64 `json:"item_id"`
	Quantity int64 `json:"quantity"`
}

// wasteBody is a waste as the API shows it, with what its goods cost.
type wasteBody struct {
	ID    int64           `json:"id"`
	Note  string          `json:"note"`
	Lines []wasteLineBody `json:"lines"`
	// TotalCost is a decimal string in the stored currency.
	TotalCost string  `json:"total_cost"`
	VoidedAt  *string `json:"voided_at"`
	// MadeBy is null when the audit holds no first action for the waste.
	MadeBy *int64 `json:"made_by"`
	// VoidedBy is null while the waste is live and where the audit holds no void action for it.
	VoidedBy  *int64 `json:"voided_by"`
	Version   int64  `json:"version"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// wasteLineBody is one line of a waste; LineCost is a decimal string in the
// stored currency.
type wasteLineBody struct {
	LineNo   int64  `json:"line_no"`
	ItemID   int64  `json:"item_id"`
	Quantity int64  `json:"quantity"`
	LineCost string `json:"line_cost"`
}

// wasteRowBody is a waste as a list shows it, without its lines.
type wasteRowBody struct {
	ID        int64   `json:"id"`
	CreatedAt string  `json:"created_at"`
	Note      string  `json:"note"`
	LineCount int     `json:"line_count"`
	TotalCost string  `json:"total_cost"`
	VoidedAt  *string `json:"voided_at"`
	MadeBy    *int64  `json:"made_by"`
}

var (
	errWasteStale = &problem.Problem{
		Status: http.StatusPreconditionFailed,
		Detail: "The waste changed since that ETag was read; read it again for its current ETag.",
	}
	errWasteVoided = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The waste is voided and can't be changed.",
	}
	errWasteNotVoided = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The waste is not voided, so it can't be restored.",
	}
)

// createWaste stores a new waste and answers 201 with it. A replay of an
// Idempotency-Key answers as the original did, and says so.
func (a *api) createWaste(w http.ResponseWriter, r *http.Request) error {
	var in newWasteRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	waste, replayed, err := a.o.Wastes.Create(r.Context(), a.actorOf(r), key, in.newWaste())
	if err != nil {
		return wasteProblem(err)
	}
	body, err := a.wasteBody(r, waste)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/waste/"+strconv.FormatInt(waste.ID, 10))
	w.Header().Set("ETag", etag(waste.Version))
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	return writeJSONStatus(w, http.StatusCreated, body)
}

// putWaste replaces a waste with the body, which is read as a new waste's is,
// and answers 200 with the waste and its ETag. The checks run in the order a
// client is answered: If-Match first, then the body, then the store's own
// refusals in its order. An edit that changes nothing answers the waste as it
// is.
func (a *api) putWaste(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	var in newWasteRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	waste, err := a.o.Wastes.Edit(r.Context(), a.actorOf(r), id, ledger.WasteEdit{
		Version: version,
		Note:    in.Note,
		Lines:   in.newWaste().Lines,
	})
	if err != nil {
		return a.wasteChangeProblem(r.Context(), err, in.Lines)
	}
	return a.writeWaste(w, r, waste)
}

// voidWaste voids a waste and answers 200 with it and its ETag. The checks run
// in the order a client is answered: If-Match first, then the store's own
// refusals in its order.
func (a *api) voidWaste(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	waste, err := a.o.Wastes.Void(r.Context(), a.actorOf(r), id, version)
	if err != nil {
		return a.wasteChangeProblem(r.Context(), err, []newWasteLine{})
	}
	return a.writeWaste(w, r, waste)
}

// restoreWaste restores a voided waste and answers 200 with it and its ETag.
// The checks run in the order a client is answered: If-Match first, then the
// store's own refusals in its order.
func (a *api) restoreWaste(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	waste, err := a.o.Wastes.Restore(r.Context(), a.actorOf(r), id, version)
	if err != nil {
		return a.wasteChangeProblem(r.Context(), err, []newWasteLine{})
	}
	return a.writeWaste(w, r, waste)
}

// writeWaste answers waste as a 200 with its ETag.
func (a *api) writeWaste(w http.ResponseWriter, r *http.Request, waste ledger.Waste) error {
	body, err := a.wasteBody(r, waste)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(waste.Version))
	return writeJSON(w, body)
}

// getWaste answers one waste with its ETag.
func (a *api) getWaste(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	waste, err := a.o.Wastes.Get(r.Context(), id)
	if err != nil {
		return wasteProblem(err)
	}
	return a.writeWaste(w, r, waste)
}

// listWaste pages through the wastes, newest first, filtered by q, item,
// from, to, made_by and voided=include.
func (a *api) listWaste(w http.ResponseWriter, r *http.Request) error {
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
	rows, err := a.o.Wastes.ListAfter(r.Context(), f, after, limit+1)
	if err != nil {
		return wasteProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	// The page is cut first, on the rows, as their cursor needs the exact time
	// the body drops.
	kept := newPageBy(r, limit, rows, wasteCursor)
	bodies := make([]wasteRowBody, 0, len(kept.Items))
	for _, row := range kept.Items {
		totalCost, err := formatMoney(cur, row.TotalCost)
		if err != nil {
			return err
		}
		bodies = append(bodies, wasteRowBody{
			ID:        row.ID,
			CreatedAt: timestamp(row.CreatedAt),
			Note:      row.Note,
			LineCount: row.Lines,
			TotalCost: totalCost,
			VoidedAt:  optionalTimestamp(row.VoidedAt),
			MadeBy:    optionalID(row.MadeByID),
		})
	}
	return writeJSON(w, page[wasteRowBody]{Items: bodies, Next: kept.Next})
}

// newWaste is the waste in asks for, as the store takes it.
func (in newWasteRequest) newWaste() ledger.NewWaste {
	lines := make([]ledger.NewWasteLine, 0, len(in.Lines))
	for _, l := range in.Lines {
		lines = append(lines, ledger.NewWasteLine{ItemID: l.ItemID, Quantity: l.Quantity})
	}
	return ledger.NewWaste{Note: in.Note, Lines: lines}
}

// wasteCursor is the cursor that continues after row: its creation time in
// milliseconds and its ID.
func wasteCursor(row ledger.WasteRow) string {
	return encodeParts(strconv.FormatInt(row.CreatedAt.UnixMilli(), 10), strconv.FormatInt(row.ID, 10))
}

// wasteBody shows waste with its money in the stored currency.
func (a *api) wasteBody(r *http.Request, waste ledger.Waste) (wasteBody, error) {
	cur, err := a.currency(r.Context())
	if err != nil {
		return wasteBody{}, err
	}
	return newWasteBody(waste, cur)
}

// newWasteBody shows waste, its money formatted in cur, which is nil before a
// currency is set.
func newWasteBody(w ledger.Waste, cur *currency.Currency) (wasteBody, error) {
	body := wasteBody{
		ID:        w.ID,
		Note:      w.Note,
		Lines:     make([]wasteLineBody, 0, len(w.Lines)),
		VoidedAt:  optionalTimestamp(w.VoidedAt),
		MadeBy:    optionalID(w.MadeByID),
		VoidedBy:  optionalID(w.VoidedByID),
		Version:   w.Version,
		CreatedAt: timestamp(w.CreatedAt),
		UpdatedAt: timestamp(w.UpdatedAt),
	}
	isVoided := !w.VoidedAt.IsZero()
	var total int64
	for _, l := range w.Lines {
		// A live waste leaves out its removed lines, which an edit removed. A
		// voided waste shows the lines its void removed, which are the ones it
		// held just before, and its total cost. A void removes them at its own
		// version.
		isShown := l.RemovedAt.IsZero()
		if isVoided {
			isShown = !l.RemovedAt.IsZero() && l.Version == w.Version
		}
		if !isShown {
			continue
		}
		lineCost, err := formatMoney(cur, l.LineCost)
		if err != nil {
			return wasteBody{}, err
		}
		body.Lines = append(body.Lines, wasteLineBody{
			LineNo:   l.LineNo,
			ItemID:   l.ItemID,
			Quantity: l.Quantity,
			LineCost: lineCost,
		})
		total += l.LineCost
	}
	var err error
	if body.TotalCost, err = formatMoney(cur, total); err != nil {
		return wasteBody{}, err
	}
	return body, nil
}

// wasteProblem answers the ledger's refusals, each with a fixed sentence or
// the item it names rather than the wrapped error's text. Anything else
// passes on as a server error.
func wasteProblem(err error) error {
	if ve, ok := errors.AsType[*ledger.ValidationError](err); ok {
		// A line that could be checked and is refused is named after the bad
		// fields, as a 409 names it.
		p := validationProblem(ve)
		p.Fields = append(p.Fields, lineFields(ledger.LineErrors(err))...)
		return p
	}
	if refusals := ledger.LineErrors(err); len(refusals) > 0 {
		return lineProblem("Some lines can't be wasted; errors says which and why.", refusals)
	}
	switch {
	case errors.Is(err, ledger.ErrNoWaste):
		return errNotFound
	case errors.Is(err, ledger.ErrStale):
		return errWasteStale
	case errors.Is(err, ledger.ErrWasteVoided):
		return errWasteVoided
	case errors.Is(err, ledger.ErrWasteNotVoided):
		return errWasteNotVoided
	case errors.Is(err, ledger.ErrSearchTooLong):
		return errSearch
	case errors.Is(err, idempotency.ErrBadKey):
		return errBadKey
	case errors.Is(err, idempotency.ErrKeyReused):
		return errKeyReused
	}
	return err
}

// wasteChangeProblem answers a refused edit, void or restore of a waste.
// Archived items, limits and stock that would fall below zero are a 409 naming
// every refused line, with lines the line items of the request, none for a
// void or restore; anything else is answered as wasteProblem does.
func (a *api) wasteChangeProblem(ctx context.Context, err error, lines []newWasteLine) error {
	refusals := changeRefusals(err)
	if len(refusals) == 0 {
		return wasteProblem(err)
	}
	indexOf := make(map[int64]int, len(lines))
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
