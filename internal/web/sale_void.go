package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of a sale's void is worded here, never by the error's own
// text, and said in a toast on the receipt.
const (
	saleNotVoided     = "The sale was not voided."
	saleVoidStale     = "This sale was changed by someone else, so it was not voided; here it is as it is now."
	saleVoidedAlready = "This sale is already voided."
)

// saleVoidPath is where sale id is voided.
func saleVoidPath(id int64) string {
	return salePath(id) + "/void"
}

// voidSale voids the sale at the version its receipt was read at, and goes
// back to the receipt. A void that re-costs later sales or voids refunds is
// first shown as a confirmation step, which sends the version again with
// confirm=1 to void it.
func (s *site) voidSale(w http.ResponseWriter, r *http.Request) {
	id, ok := s.saleID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, salePath(id), purchaseTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	if !isConfirmed(r) {
		preview, err := s.sales.PreviewVoid(r.Context(), id, version)
		if err != nil {
			s.refuseSaleVoid(w, r, id, err)
			return
		}
		if recosts(preview) || len(preview.Refunds) > 0 {
			c := purchaseConfirmPage{
				SaleID: id,
				IsVoid: true,
				Action: saleVoidPath(id),
				Sent:   []sentField{{Name: "version", Value: strconv.FormatInt(version, 10)}},
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.sales.Void(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refuseSaleVoid(w, r, id, err)
		return
	}
	http.Redirect(w, r, salePath(id), http.StatusSeeOther)
}

// refuseSaleVoid answers a void the ledger refused: the error page for a
// sale that does not exist, otherwise the receipt, which says why once in a
// toast, naming each item that refused it. An error that is not a refusal is
// a failure.
func (s *site) refuseSaleVoid(w http.ResponseWriter, r *http.Request, id int64, err error) {
	to := &url.URL{Path: salePath(id)}
	switch {
	case errors.Is(err, ledger.ErrNoSale):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		s.refuse(w, r, to, saleVoidStale, "", nil)
		return
	case errors.Is(err, ledger.ErrSaleVoided):
		s.refuse(w, r, to, saleVoidedAlready, "", nil)
		return
	}
	current, getErr := s.sales.Get(r.Context(), id)
	if getErr != nil {
		s.fail(w, r, getErr)
		return
	}
	named := saleItemsOf(current)
	why := []messagePart{}
	for _, line := range ledger.LineErrors(err) {
		if e, ok := line.(*ledger.ArchivedError); ok {
			why = append(why, messagePart{Text: " " + named.label(e.ItemID, e.SKU) + " is archived; unarchive it to void this sale."})
		}
	}
	for _, sr := range stockRefusals(err) {
		why = append(why, named.stockReason(sr)...)
	}
	why = append(why, named.noAverageReasons(noAverageRefusals(err))...)
	if len(why) == 0 {
		s.fail(w, r, err)
		return
	}
	s.refuseNamingTimes(w, r, to, append([]messagePart{{Text: saleNotVoided}}, why...))
}

// saleItemsOf are the items of every line of sale, removed ones included.
func saleItemsOf(sale ledger.Sale) purchaseItems {
	items := purchaseItems{}
	for _, l := range sale.Lines {
		items[l.ItemID] = namedItem{SKU: l.ItemSKU, Name: l.ItemName, Unit: l.ItemUnit}
	}
	return items
}
