package api

import (
	"errors"
	"net/http"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// stocktakeVersionBody is a stocktake as one version held it, with the action
// that made that version and what it changed. A version a re-costing made has
// no action of its own: RecostBy names the action whose cascade made it, and
// is null for any other version. It holds no address, session or token.
type stocktakeVersionBody struct {
	stocktakeBody
	Action   *versionActionBody   `json:"action"`
	RecostBy *recostByBody        `json:"recost_by"`
	Changes  stocktakeChangesBody `json:"changes"`
}

// stocktakeChangesBody is what a version of a stocktake changed, as
// wasteChangesBody is for a waste.
type stocktakeChangesBody struct {
	Header []fieldChangeBody         `json:"header"`
	Lines  []stocktakeLineChangeBody `json:"lines"`
}

// stocktakeLineChangeBody is one line of a stocktake a version added, removed
// or changed, with the counted number and the typed unit cost before and
// after. OldCounted and OldUnitCost are null for an added line, NewCounted
// and NewUnitCost for a removed one, and a unit cost is null where none was
// typed. It shows no cost but the typed one.
type stocktakeLineChangeBody struct {
	lineChangeBody
	Expected    int64   `json:"expected"`
	OldCounted  *int64  `json:"old_counted"`
	NewCounted  *int64  `json:"new_counted"`
	OldUnitCost *string `json:"old_unit_cost"`
	NewUnitCost *string `json:"new_unit_cost"`
}

// listStocktakeVersions pages through a stocktake's versions, newest first,
// as an item's are paged.
func (a *api) listStocktakeVersions(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	p, err := readPage(r)
	if err != nil {
		return err
	}
	versions, err := a.o.Stocktakes.VersionsBefore(r.Context(), id, p.after, p.limit+1)
	if err != nil {
		return stocktakeProblem(err)
	}
	rows := make([]stocktakeVersionBody, 0, len(versions))
	for _, v := range versions {
		rows = append(rows, newStocktakeVersionBody(v))
	}
	return writeJSON(w, newPage(r, p, rows, func(b stocktakeVersionBody) int64 { return b.Version }))
}

// getStocktakeVersion answers one version of a stocktake. An unknown
// stocktake, a version not recorded, or one not written as this API writes
// numbers, is 404.
func (a *api) getStocktakeVersion(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	n, ok := canonicalID(r.PathValue("n"))
	if !ok {
		return errNotFound
	}
	v, _, _, err := a.o.Stocktakes.Version(r.Context(), id, n)
	if errors.Is(err, ledger.ErrNoVersion) {
		return errNotFound
	}
	if err != nil {
		return stocktakeProblem(err)
	}
	return writeJSON(w, newStocktakeVersionBody(v))
}

func newStocktakeVersionBody(v ledger.StocktakeVersion) stocktakeVersionBody {
	body := stocktakeVersionBody{
		stocktakeBody: newStocktakeBody(v.Stocktake),
		Action:        newVersionActionBody(v.Action),
		RecostBy:      newRecostByBody(v.RecostBy),
		Changes: stocktakeChangesBody{
			Header: newFieldChangeBodies(v.Header),
			Lines:  make([]stocktakeLineChangeBody, 0, len(v.Lines)),
		},
	}
	for _, c := range v.Lines {
		line := stocktakeLineChangeBody{
			lineChangeBody: newLineChangeBody(c.LineChange),
			Expected:       c.Expected,
		}
		if c.Kind != ledger.LineAdded {
			oldCounted := c.OldCounted
			line.OldCounted = &oldCounted
			line.OldUnitCost = optionalText(c.OldUnitCost)
		}
		if c.Kind != ledger.LineRemoved {
			newCounted := c.NewCounted
			line.NewCounted = &newCounted
			line.NewUnitCost = optionalText(c.NewUnitCost)
		}
		body.Changes.Lines = append(body.Changes.Lines, line)
	}
	return body
}
