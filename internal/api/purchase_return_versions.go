package api

import (
	"errors"
	"net/http"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// purchaseReturnVersionBody is a return as one version held it, with the action that
// made that version and what it changed. A version written by the void or
// the restore of the return's purchase has no action of its own: RecostBy names
// that action, and is null for any other version. It holds no cost beyond the
// purchase line's unit cost, no address, session or token.
type purchaseReturnVersionBody struct {
	purchaseReturnBody
	Action   *versionActionBody        `json:"action"`
	RecostBy *recostByBody             `json:"recost_by"`
	Changes  purchaseReturnChangesBody `json:"changes"`
}

// purchaseReturnChangesBody is what a version of a return changed, as
// purchaseChangesBody is for a purchase.
type purchaseReturnChangesBody struct {
	Header []fieldChangeBody `json:"header"`
	Lines  []lineChangeBody  `json:"lines"`
}

// listPurchaseReturnVersions pages through a return's versions, newest first, as an
// item's are paged.
func (a *api) listPurchaseReturnVersions(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	p, err := readPage(r)
	if err != nil {
		return err
	}
	versions, err := a.o.PurchaseReturns.VersionsBefore(r.Context(), id, p.after, p.limit+1)
	if err != nil {
		return purchaseReturnProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	rows := make([]purchaseReturnVersionBody, 0, len(versions))
	for _, v := range versions {
		body, err := newPurchaseReturnVersionBody(v, cur)
		if err != nil {
			return err
		}
		rows = append(rows, body)
	}
	return writeJSON(w, newPage(r, p, rows, func(b purchaseReturnVersionBody) int64 { return b.Version }))
}

// getPurchaseReturnVersion answers one version of a return. An unknown return, a
// version not recorded, or one not written as this API writes numbers, is
// 404.
func (a *api) getPurchaseReturnVersion(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	n, ok := canonicalID(r.PathValue("n"))
	if !ok {
		return errNotFound
	}
	v, _, _, err := a.o.PurchaseReturns.Version(r.Context(), id, n)
	if errors.Is(err, ledger.ErrNoVersion) {
		return errNotFound
	}
	if err != nil {
		return purchaseReturnProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	body, err := newPurchaseReturnVersionBody(v, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, body)
}

func newPurchaseReturnVersionBody(v ledger.PurchaseReturnVersion, cur *currency.Currency) (purchaseReturnVersionBody, error) {
	purchaseReturn, err := newPurchaseReturnBody(v.PurchaseReturn, cur)
	if err != nil {
		return purchaseReturnVersionBody{}, err
	}
	body := purchaseReturnVersionBody{
		purchaseReturnBody: purchaseReturn,
		Action:             newVersionActionBody(v.Action),
		RecostBy:           newRecostByBody(v.By),
		Changes: purchaseReturnChangesBody{
			Header: newFieldChangeBodies(v.Header),
			Lines:  make([]lineChangeBody, 0, len(v.Lines)),
		},
	}
	for _, c := range v.Lines {
		body.Changes.Lines = append(body.Changes.Lines, newLineChangeBody(c))
	}
	return body, nil
}
