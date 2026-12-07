package api

import (
	"errors"
	"net/http"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// refundVersionBody is a refund as one version held it, with the action that
// made that version and what it changed. A version written by the void or
// the restore of the refund's sale has no action of its own: RecostBy names
// that action, and is null for any other version. It holds no cost, address,
// session or token.
type refundVersionBody struct {
	refundBody
	Action   *versionActionBody `json:"action"`
	RecostBy *recostByBody      `json:"recost_by"`
	Changes  refundChangesBody  `json:"changes"`
}

// refundChangesBody is what a version of a refund changed, as
// purchaseChangesBody is for a purchase.
type refundChangesBody struct {
	Header []fieldChangeBody `json:"header"`
	Lines  []lineChangeBody  `json:"lines"`
}

// listRefundVersions pages through a refund's versions, newest first, as an
// item's are paged.
func (a *api) listRefundVersions(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	p, err := readPage(r)
	if err != nil {
		return err
	}
	versions, err := a.o.Refunds.VersionsBefore(r.Context(), id, p.after, p.limit+1)
	if err != nil {
		return refundProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	rows := make([]refundVersionBody, 0, len(versions))
	for _, v := range versions {
		body, err := newRefundVersionBody(v, cur)
		if err != nil {
			return err
		}
		rows = append(rows, body)
	}
	return writeJSON(w, newPage(r, p, rows, func(b refundVersionBody) int64 { return b.Version }))
}

// getRefundVersion answers one version of a refund. An unknown refund, a
// version not recorded, or one not written as this API writes numbers, is
// 404.
func (a *api) getRefundVersion(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	n, ok := canonicalID(r.PathValue("n"))
	if !ok {
		return errNotFound
	}
	v, _, _, err := a.o.Refunds.Version(r.Context(), id, n)
	if errors.Is(err, ledger.ErrNoVersion) {
		return errNotFound
	}
	if err != nil {
		return refundProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	body, err := newRefundVersionBody(v, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, body)
}

func newRefundVersionBody(v ledger.RefundVersion, cur *currency.Currency) (refundVersionBody, error) {
	refund, err := newRefundBody(v.Refund, cur)
	if err != nil {
		return refundVersionBody{}, err
	}
	body := refundVersionBody{
		refundBody: refund,
		Action:     newVersionActionBody(v.Action),
		RecostBy:   newRecostByBody(v.By),
		Changes: refundChangesBody{
			Header: newFieldChangeBodies(v.Header),
			Lines:  make([]lineChangeBody, 0, len(v.Lines)),
		},
	}
	for _, c := range v.Lines {
		body.Changes.Lines = append(body.Changes.Lines, newLineChangeBody(c))
	}
	return body, nil
}
