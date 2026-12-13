package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of a refund's void is worded here, never by the error's own
// text, and said in a toast on the refund's page.
const (
	refundNotVoided     = "The refund was not voided."
	refundVoidStale     = "This refund was changed by someone else, so it was not voided; here it is as it is now."
	refundVoidedAlready = "This refund is already voided."
)

// refundVoidPath is where refund id of the sale saleID is voided.
func refundVoidPath(saleID, id int64) string {
	return refundPath(saleID, id) + "/void"
}

// voidRefund voids the refund in the path at the version its page was read
// at, and goes back to the page. A void that re-costs later sales is first
// shown as a confirmation step, which sends the version again with
// confirm=1 to void it.
func (s *site) voidRefund(w http.ResponseWriter, r *http.Request) {
	refund, sale, ok := s.openRefund(w, r)
	if !ok {
		return
	}
	id := refund.ID
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, refundPath(sale.ID, id), purchaseTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	if !isConfirmed(r) {
		preview, err := s.refunds.PreviewVoid(r.Context(), id, version)
		if err != nil {
			s.refuseRefundVoid(w, r, sale, id, err)
			return
		}
		if recosts(preview) {
			c := purchaseConfirmPage{
				SaleID:   sale.ID,
				RefundID: id,
				IsVoid:   true,
				Action:   refundVoidPath(sale.ID, id),
				Sent:     []sentField{{Name: "version", Value: strconv.FormatInt(version, 10)}},
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.refunds.Void(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refuseRefundVoid(w, r, sale, id, err)
		return
	}
	http.Redirect(w, r, refundPath(sale.ID, id), http.StatusSeeOther)
}

// refuseRefundVoid answers a void the ledger refused: the error page for a
// refund that does not exist, otherwise the refund's page, which says why
// once in a toast, naming each item that refused it. An error that is not a
// refusal is a failure.
func (s *site) refuseRefundVoid(w http.ResponseWriter, r *http.Request, sale ledger.Sale, id int64, err error) {
	to := &url.URL{Path: refundPath(sale.ID, id)}
	switch {
	case errors.Is(err, ledger.ErrNoRefund):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		s.refuse(w, r, to, refundVoidStale, "", nil)
		return
	case errors.Is(err, ledger.ErrRefundVoided):
		s.refuse(w, r, to, refundVoidedAlready, "", nil)
		return
	}
	named := saleItemsOf(sale)
	why := []messagePart{}
	for _, line := range ledger.LineErrors(err) {
		if e, ok := line.(*ledger.ArchivedError); ok {
			why = append(why, messagePart{Text: " " + named.label(e.ItemID, e.SKU) + " is archived; unarchive it to void this refund."})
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
	s.refuseNamingTimes(w, r, to, append([]messagePart{{Text: refundNotVoided}}, why...))
}
