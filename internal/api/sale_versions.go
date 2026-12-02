package api

import (
	"errors"
	"net/http"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// saleVersionBody is a sale as one version held it, with the action that
// made that version and what it changed. A version a re-costing made has no
// action of its own: RecostBy names the action whose cascade made it, and is
// null for any other version. What its goods cost is never shown. It holds
// no address, session or token.
type saleVersionBody struct {
	saleBody
	Action   *versionActionBody `json:"action"`
	RecostBy *recostByBody      `json:"recost_by"`
	Changes  saleChangesBody    `json:"changes"`
}

// saleChangesBody is what a version of a sale changed, as
// purchaseChangesBody is for a purchase.
type saleChangesBody struct {
	Header []fieldChangeBody    `json:"header"`
	Lines  []saleLineChangeBody `json:"lines"`
}

// saleLineChangeBody is one line of a sale a version added, removed or
// changed. CostChanged says the line's cost changed; the cost itself is
// never shown.
type saleLineChangeBody struct {
	lineChangeBody
	CostChanged bool `json:"cost_changed"`
}

// listSaleVersions pages through a sale's versions, newest first, as an
// item's are paged.
func (a *api) listSaleVersions(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	p, err := readPage(r)
	if err != nil {
		return err
	}
	versions, err := a.o.Sales.VersionsBefore(r.Context(), id, p.after, p.limit+1)
	if err != nil {
		return saleProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	rows := make([]saleVersionBody, 0, len(versions))
	for _, v := range versions {
		body, err := newSaleVersionBody(v, cur)
		if err != nil {
			return err
		}
		rows = append(rows, body)
	}
	return writeJSON(w, newPage(r, p, rows, func(b saleVersionBody) int64 { return b.Version }))
}

// getSaleVersion answers one version of a sale. An unknown sale, a version
// not recorded, or one not written as this API writes numbers, is 404.
func (a *api) getSaleVersion(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	n, ok := canonicalID(r.PathValue("n"))
	if !ok {
		return errNotFound
	}
	v, _, _, err := a.o.Sales.Version(r.Context(), id, n)
	if errors.Is(err, ledger.ErrNoVersion) {
		return errNotFound
	}
	if err != nil {
		return saleProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	body, err := newSaleVersionBody(v, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, body)
}

func newSaleVersionBody(v ledger.SaleVersion, cur *currency.Currency) (saleVersionBody, error) {
	sale, err := newSaleBody(v.Sale, cur)
	if err != nil {
		return saleVersionBody{}, err
	}
	body := saleVersionBody{
		saleBody: sale,
		Action:   newVersionActionBody(v.Action),
		RecostBy: newRecostByBody(v.RecostBy),
		Changes: saleChangesBody{
			Header: newFieldChangeBodies(v.Header),
			Lines:  make([]saleLineChangeBody, 0, len(v.Lines)),
		},
	}
	for _, c := range v.Lines {
		body.Changes.Lines = append(body.Changes.Lines, saleLineChangeBody{
			lineChangeBody: newLineChangeBody(c),
			CostChanged:    c.CostChanged,
		})
	}
	return body, nil
}
