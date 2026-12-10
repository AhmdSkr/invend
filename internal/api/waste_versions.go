package api

import (
	"errors"
	"net/http"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// wasteVersionBody is a waste as one version held it, with the action that
// made that version and what it changed. A version a re-costing made has no
// action of its own: RecostBy names the action whose cascade made it, and is
// null for any other version. It holds no address, session or token.
type wasteVersionBody struct {
	wasteBody
	Action   *versionActionBody `json:"action"`
	RecostBy *recostByBody      `json:"recost_by"`
	Changes  wasteChangesBody   `json:"changes"`
}

// wasteChangesBody is what a version of a waste changed, as saleChangesBody
// is for a sale.
type wasteChangesBody struct {
	Header []fieldChangeBody     `json:"header"`
	Lines  []wasteLineChangeBody `json:"lines"`
}

// wasteLineChangeBody is one line of a waste a version added, removed or
// changed, with the line's cost before and after as decimal strings in the
// stored currency. OldCost is null for an added line and NewCost for a removed
// one.
type wasteLineChangeBody struct {
	lineChangeBody
	OldCost *string `json:"old_cost"`
	NewCost *string `json:"new_cost"`
}

// listWasteVersions pages through a waste's versions, newest first, as an
// item's are paged.
func (a *api) listWasteVersions(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	p, err := readPage(r)
	if err != nil {
		return err
	}
	versions, err := a.o.Wastes.VersionsBefore(r.Context(), id, p.after, p.limit+1)
	if err != nil {
		return wasteProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	rows := make([]wasteVersionBody, 0, len(versions))
	for _, v := range versions {
		body, err := newWasteVersionBody(v, cur)
		if err != nil {
			return err
		}
		rows = append(rows, body)
	}
	return writeJSON(w, newPage(r, p, rows, func(b wasteVersionBody) int64 { return b.Version }))
}

// getWasteVersion answers one version of a waste. An unknown waste, a version
// not recorded, or one not written as this API writes numbers, is 404.
func (a *api) getWasteVersion(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	n, ok := canonicalID(r.PathValue("n"))
	if !ok {
		return errNotFound
	}
	v, _, _, err := a.o.Wastes.Version(r.Context(), id, n)
	if errors.Is(err, ledger.ErrNoVersion) {
		return errNotFound
	}
	if err != nil {
		return wasteProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	body, err := newWasteVersionBody(v, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, body)
}

func newWasteVersionBody(v ledger.WasteVersion, cur *currency.Currency) (wasteVersionBody, error) {
	waste, err := newWasteBody(v.Waste, cur)
	if err != nil {
		return wasteVersionBody{}, err
	}
	body := wasteVersionBody{
		wasteBody: waste,
		Action:    newVersionActionBody(v.Action),
		RecostBy:  newRecostByBody(v.RecostBy),
		Changes: wasteChangesBody{
			Header: newFieldChangeBodies(v.Header),
			Lines:  make([]wasteLineChangeBody, 0, len(v.Lines)),
		},
	}
	for _, c := range v.Lines {
		body.Changes.Lines = append(body.Changes.Lines, wasteLineChangeBody{
			lineChangeBody: newLineChangeBody(c.LineChange),
			OldCost:        optionalText(c.OldCost),
			NewCost:        optionalText(c.NewCost),
		})
	}
	return body, nil
}
