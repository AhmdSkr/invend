package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/problem"
)

// newStocktakeRequest is the body that creates a stocktake.
type newStocktakeRequest struct {
	Note  string               `json:"note"`
	Lines []newStocktakeLineIn `json:"lines"`
}

// newStocktakeLineIn is one line of a new stocktake. Expected and Counted are
// pointers so that a number left out can be told from a 0; UnitCost is nil
// for none, as when it is null or left out.
type newStocktakeLineIn struct {
	ItemID   int64   `json:"item_id"`
	Expected *int64  `json:"expected"`
	Counted  *int64  `json:"counted"`
	UnitCost *string `json:"unit_cost"`
}

// stocktakeBody is a stocktake as the API shows it. It shows no cost but the
// unit cost typed on a line.
type stocktakeBody struct {
	ID    int64               `json:"id"`
	Note  string              `json:"note"`
	Lines []stocktakeLineBody `json:"lines"`
	// VoidedAt is null while the stocktake is live.
	VoidedAt *string `json:"voided_at"`
	// MadeBy is null when the audit holds no first action for the stocktake.
	MadeBy *int64 `json:"made_by"`
	// VoidedBy is null while the stocktake is live and where the audit holds no void action for it.
	VoidedBy  *int64 `json:"voided_by"`
	Version   int64  `json:"version"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// stocktakeLineBody is one line of a stocktake; Change is Counted less
// Expected and UnitCost is the typed cost as a decimal string in the stored
// currency, or null if none was typed.
type stocktakeLineBody struct {
	LineNo   int64   `json:"line_no"`
	ItemID   int64   `json:"item_id"`
	Expected int64   `json:"expected"`
	Counted  int64   `json:"counted"`
	Change   int64   `json:"change"`
	UnitCost *string `json:"unit_cost"`
}

// stocktakeRowBody is a stocktake as a list shows it, without its lines.
type stocktakeRowBody struct {
	ID        int64   `json:"id"`
	CreatedAt string  `json:"created_at"`
	Note      string  `json:"note"`
	LineCount int     `json:"line_count"`
	VoidedAt  *string `json:"voided_at"`
	MadeBy    *int64  `json:"made_by"`
}

var (
	errStocktakeStale = &problem.Problem{
		Status: http.StatusPreconditionFailed,
		Detail: "The stocktake changed since that ETag was read; read it again for its current ETag.",
	}
	errStocktakeVoided = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The stocktake is voided and can't be changed.",
	}
	errStocktakeNotVoided = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The stocktake is not voided, so it can't be restored.",
	}
)

const (
	stocktakeCreateDetail = "Some lines can't be counted; errors says which and why."
	stocktakeChangeDetail = "Some lines can't be changed; errors says which and why."
)

// createStocktake stores a new stocktake and answers 201 with it. A replay of
// an Idempotency-Key answers as the original did, and says so.
func (a *api) createStocktake(w http.ResponseWriter, r *http.Request) error {
	var in newStocktakeRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	if p := in.missingNumbers(); p != nil {
		return p
	}
	stocktake, replayed, err := a.o.Stocktakes.Create(r.Context(), a.actorOf(r), key, in.newStocktake())
	if err != nil {
		return stocktakeProblem(err)
	}
	w.Header().Set("Location", "/api/v1/stocktakes/"+strconv.FormatInt(stocktake.ID, 10))
	w.Header().Set("ETag", etag(stocktake.Version))
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	return writeJSONStatus(w, http.StatusCreated, newStocktakeBody(stocktake))
}

// putStocktake replaces a stocktake with the body, which is read as a new
// stocktake's is, and answers 200 with it and its ETag. The checks run in the
// order a client is answered: If-Match first, then the body, then the store's
// own refusals in its order. An edit that changes nothing answers the
// stocktake as it is.
func (a *api) putStocktake(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	var in newStocktakeRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	if p := in.missingNumbers(); p != nil {
		// The store can't take a number that is missing, so the checks that
		// come before the values are made here, on the stocktake as it is.
		current, err := a.o.Stocktakes.Get(r.Context(), id)
		if err != nil {
			return stocktakeProblem(err)
		}
		if current.Version != version {
			return errStocktakeStale
		}
		if !current.VoidedAt.IsZero() {
			return errStocktakeVoided
		}
		return p
	}
	stocktake, err := a.o.Stocktakes.Edit(r.Context(), a.actorOf(r), id, ledger.StocktakeEdit{
		Version: version,
		Note:    in.Note,
		Lines:   in.newStocktake().Lines,
	})
	if err != nil {
		return a.stocktakeChangeProblem(r.Context(), err, id, in.Lines)
	}
	return writeStocktake(w, stocktake)
}

// voidStocktake voids a stocktake and answers 200 with it and its ETag. The
// checks run in the order a client is answered: If-Match first, then the
// store's own refusals in its order.
func (a *api) voidStocktake(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	stocktake, err := a.o.Stocktakes.Void(r.Context(), a.actorOf(r), id, version)
	if err != nil {
		return a.stocktakeChangeProblem(r.Context(), err, id, []newStocktakeLineIn{})
	}
	return writeStocktake(w, stocktake)
}

// restoreStocktake restores a voided stocktake and answers 200 with it and
// its ETag. The checks run in the order a client is answered: If-Match first,
// then the store's own refusals in its order.
func (a *api) restoreStocktake(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	stocktake, err := a.o.Stocktakes.Restore(r.Context(), a.actorOf(r), id, version)
	if err != nil {
		return a.stocktakeChangeProblem(r.Context(), err, id, []newStocktakeLineIn{})
	}
	return writeStocktake(w, stocktake)
}

// writeStocktake answers stocktake as a 200 with its ETag.
func writeStocktake(w http.ResponseWriter, stocktake ledger.Stocktake) error {
	w.Header().Set("ETag", etag(stocktake.Version))
	return writeJSON(w, newStocktakeBody(stocktake))
}

// getStocktake answers one stocktake with its ETag.
func (a *api) getStocktake(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	stocktake, err := a.o.Stocktakes.Get(r.Context(), id)
	if err != nil {
		return stocktakeProblem(err)
	}
	return writeStocktake(w, stocktake)
}

// listStocktakes pages through the stocktakes, newest first, filtered by q,
// item, from, to, made_by and voided=include.
func (a *api) listStocktakes(w http.ResponseWriter, r *http.Request) error {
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
	rows, err := a.o.Stocktakes.ListAfter(r.Context(), f, after, limit+1)
	if err != nil {
		return stocktakeProblem(err)
	}
	// The page is cut first, on the rows, as their cursor needs the exact time
	// the body drops.
	kept := newPageBy(r, limit, rows, stocktakeCursor)
	bodies := make([]stocktakeRowBody, 0, len(kept.Items))
	for _, row := range kept.Items {
		bodies = append(bodies, stocktakeRowBody{
			ID:        row.ID,
			CreatedAt: timestamp(row.CreatedAt),
			Note:      row.Note,
			LineCount: row.Lines,
			VoidedAt:  optionalTimestamp(row.VoidedAt),
			MadeBy:    optionalID(row.MadeByID),
		})
	}
	return writeJSON(w, page[stocktakeRowBody]{Items: bodies, Next: kept.Next})
}

// missingNumbers answers 422 naming each line that leaves out its expected or
// its counted number, which are required, or nil when none does.
func (in newStocktakeRequest) missingNumbers() *problem.Problem {
	fields := []problem.Field{}
	for i, l := range in.Lines {
		base := "/lines/" + strconv.Itoa(i) + "/"
		if l.Expected == nil {
			fields = append(fields, problem.Field{Pointer: base + "expected", Detail: "is required"})
		}
		if l.Counted == nil {
			fields = append(fields, problem.Field{Pointer: base + "counted", Detail: "is required"})
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return &problem.Problem{
		Status: http.StatusUnprocessableEntity,
		Detail: "Some fields hold values that can't be stored; errors says which and why.",
		Fields: fields,
	}
}

// newStocktake is the stocktake in asks for, as the store takes it. Its
// numbers have been checked to be present.
func (in newStocktakeRequest) newStocktake() ledger.NewStocktake {
	lines := make([]ledger.NewStocktakeLine, 0, len(in.Lines))
	for _, l := range in.Lines {
		line := ledger.NewStocktakeLine{ItemID: l.ItemID}
		if l.Expected != nil {
			line.Expected = *l.Expected
		}
		if l.Counted != nil {
			line.Counted = *l.Counted
		}
		if l.UnitCost != nil {
			line.UnitCost = *l.UnitCost
		}
		lines = append(lines, line)
	}
	return ledger.NewStocktake{Note: in.Note, Lines: lines}
}

// stocktakeCursor is the cursor that continues after row: its creation time
// in milliseconds and its ID.
func stocktakeCursor(row ledger.StocktakeRow) string {
	return encodeParts(strconv.FormatInt(row.CreatedAt.UnixMilli(), 10), strconv.FormatInt(row.ID, 10))
}

// newStocktakeBody shows stocktake. Its typed costs are already written in the
// stored currency.
func newStocktakeBody(s ledger.Stocktake) stocktakeBody {
	body := stocktakeBody{
		ID:        s.ID,
		Note:      s.Note,
		Lines:     make([]stocktakeLineBody, 0, len(s.Lines)),
		VoidedAt:  optionalTimestamp(s.VoidedAt),
		MadeBy:    optionalID(s.MadeByID),
		VoidedBy:  optionalID(s.VoidedByID),
		Version:   s.Version,
		CreatedAt: timestamp(s.CreatedAt),
		UpdatedAt: timestamp(s.UpdatedAt),
	}
	isVoided := !s.VoidedAt.IsZero()
	for _, l := range s.Lines {
		// A live stocktake leaves out its removed lines, which an edit
		// removed. A voided one shows the lines its void removed, which are
		// the ones it held just before; a void removes them at its own
		// version.
		isShown := l.RemovedAt.IsZero()
		if isVoided {
			isShown = !l.RemovedAt.IsZero() && l.Version == s.Version
		}
		if !isShown {
			continue
		}
		body.Lines = append(body.Lines, stocktakeLineBody{
			LineNo:   l.LineNo,
			ItemID:   l.ItemID,
			Expected: l.Expected,
			Counted:  l.Counted,
			Change:   l.Change,
			UnitCost: optionalText(l.UnitCost),
		})
	}
	return body
}

// stocktakeProblem answers the ledger's refusals, each with a fixed sentence
// or the item it names rather than the wrapped error's text. Anything else
// passes on as a server error.
func stocktakeProblem(err error) error {
	if ve, ok := errors.AsType[*ledger.ValidationError](err); ok {
		// A line that could be checked and is refused is named after the bad
		// fields, as a 409 names it.
		p := validationProblem(ve)
		p.Fields = append(p.Fields, stocktakeLineFields(ledger.LineErrors(err))...)
		p.Fields = append(p.Fields, staleCountFields(err)...)
		return p
	}
	fields := append(stocktakeLineFields(ledger.LineErrors(err)), staleCountFields(err)...)
	if len(fields) > 0 {
		return &problem.Problem{Status: http.StatusConflict, Detail: stocktakeCreateDetail, Fields: fields}
	}
	switch {
	case errors.Is(err, ledger.ErrNoStocktake):
		return errNotFound
	case errors.Is(err, ledger.ErrStale):
		return errStocktakeStale
	case errors.Is(err, ledger.ErrStocktakeVoided):
		return errStocktakeVoided
	case errors.Is(err, ledger.ErrStocktakeNotVoided):
		return errStocktakeNotVoided
	case errors.Is(err, ledger.ErrSearchTooLong):
		return errSearch
	case errors.Is(err, idempotency.ErrBadKey):
		return errBadKey
	case errors.Is(err, idempotency.ErrKeyReused):
		return errKeyReused
	}
	return err
}

// stocktakeLineFields names each line of refusals, an archived item at its
// item_id and a limit at its counted number, and says why.
func stocktakeLineFields(refusals []ledger.LineError) []problem.Field {
	fields := make([]problem.Field, 0, len(refusals))
	for _, refusal := range refusals {
		var field, reason string
		switch e := refusal.(type) {
		case *ledger.ArchivedError:
			field = "item_id"
			reason = fmt.Sprintf("Item %d (%s) is archived; unarchive it first.", e.ItemID, e.SKU)
		case *ledger.LimitError:
			field = "counted"
			reason = fmt.Sprintf("Item %d (%s) would go over its stock %s limit.", e.ItemID, e.SKU, e.Limit)
		default:
			continue
		}
		fields = append(fields, problem.Field{
			Pointer: "/lines/" + strconv.Itoa(refusal.LineIndex()) + "/" + field,
			Detail:  reason,
		})
	}
	return fields
}

// staleCountFields names each line of a stale count in err's tree at its
// expected number, by the line's place in the request, which the store
// numbers from 1, and says what was expected and what the item holds now.
func staleCountFields(err error) []problem.Field {
	fields := []problem.Field{}
	for _, e := range staleCounts(err) {
		for _, l := range e.Lines {
			fields = append(fields, problem.Field{
				Pointer: "/lines/" + strconv.Itoa(l.LineNo-1) + "/expected",
				Detail: fmt.Sprintf("Item %d: you expected %d but the stock now is %d; count against the stock now.",
					l.ItemID, l.Expected, l.Stock),
			})
		}
	}
	return fields
}

// staleCounts returns every *ledger.StaleCountError in err's tree, in order.
func staleCounts(err error) []*ledger.StaleCountError {
	found := []*ledger.StaleCountError{}
	var walk func(err error)
	walk = func(err error) {
		switch e := err.(type) {
		case *ledger.StaleCountError:
			found = append(found, e)
		case interface{ Unwrap() []error }:
			for _, child := range e.Unwrap() {
				walk(child)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	return found
}

// noAverages returns every *ledger.NoAverageError in err's tree, in order.
func noAverages(err error) []*ledger.NoAverageError {
	found := []*ledger.NoAverageError{}
	var walk func(err error)
	walk = func(err error) {
		switch e := err.(type) {
		case *ledger.NoAverageError:
			found = append(found, e)
		case interface{ Unwrap() []error }:
			for _, child := range e.Unwrap() {
				walk(child)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	return found
}

// stocktakeChangeProblem answers a refused edit, void or restore of the
// stocktake id. Bad values are as stocktakeProblem answers them. Archived
// items, limits, stock that would fall below zero, stale counts and units
// found with nothing to value them at are a 409 naming every refused line,
// with lines the line items of the request, none for a void or restore; a
// refusal of a line the request does not hold is named at /lines. Anything
// else is answered as stocktakeProblem does.
func (a *api) stocktakeChangeProblem(ctx context.Context, err error, id int64, lines []newStocktakeLineIn) error {
	if _, ok := errors.AsType[*ledger.ValidationError](err); ok {
		return stocktakeProblem(err)
	}
	refusals := changeRefusals(err)
	stale := staleCountFields(err)
	missing := noAverages(err)
	if len(refusals) == 0 && len(stale) == 0 && len(missing) == 0 {
		return stocktakeProblem(err)
	}
	indexOf := make(map[int64]int, len(lines))
	for i, l := range lines {
		if _, ok := indexOf[l.ItemID]; !ok {
			indexOf[l.ItemID] = i
		}
	}
	// Units found with no stock are named below, at the line's unit cost.
	refusals = slices.DeleteFunc(refusals, func(r error) bool {
		_, ok := r.(*ledger.NoAverageError)
		return ok
	})
	fields, err := a.changeFields(ctx, refusals, indexOf)
	if err != nil {
		return err
	}
	// A shortfall or a limit is at a line's quantity for a document that has
	// one; a stocktake's line has its counted number.
	for i, f := range fields {
		if pointer, ok := strings.CutSuffix(f.Pointer, "/quantity"); ok {
			fields[i].Pointer = pointer + "/counted"
		}
	}
	fields = append(fields, stale...)
	for _, e := range missing {
		field, err := a.noAverageField(ctx, e, id, indexOf)
		if err != nil {
			return err
		}
		fields = append(fields, field)
	}
	return &problem.Problem{Status: http.StatusConflict, Detail: stocktakeChangeDetail, Fields: fields}
}

// noAverageReason says why e is refused: the item and the date and time of the
// stocktake line, in UTC.
func noAverageReason(sku string, e *ledger.NoAverageError) string {
	return fmt.Sprintf(
		"Item %d (%s) has no stock to value the units found at stocktake %d line %d on %s; give that stocktake a unit cost, or leave stock before it.",
		e.ItemID, sku, e.DocumentID, e.LineNo, e.At.UTC().Format(time.RFC3339))
}

// noAverageField names units found with no stock before them to value them
// at: the item and the date and time of the stocktake line, in UTC. It points
// at the unit cost of the request's line of the item when the line is of the
// stocktake id, where typing a cost settles it, and at /lines otherwise.
func (a *api) noAverageField(
	ctx context.Context,
	e *ledger.NoAverageError,
	id int64,
	indexOf map[int64]int,
) (problem.Field, error) {
	item, err := a.o.Items.Get(ctx, e.ItemID)
	if err != nil {
		return problem.Field{}, fmt.Errorf("read item %d of a missing average: %w", e.ItemID, err)
	}
	reason := noAverageReason(item.SKU, e)
	index := requestIndex(indexOf, e.ItemID)
	if e.DocumentID != id || index < 0 {
		return problem.Field{Pointer: "/lines", Detail: reason}, nil
	}
	return problem.Field{Pointer: "/lines/" + strconv.Itoa(index) + "/unit_cost", Detail: reason}, nil
}
