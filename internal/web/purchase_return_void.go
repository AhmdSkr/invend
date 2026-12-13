package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of a return's void is worded here, never by the error's own
// text, and said in a toast on the return's page.
const (
	returnNotVoided     = "The return was not voided."
	returnVoidStale     = "This return was changed by someone else, so it was not voided; here it is as it is now."
	returnVoidedAlready = "This return is already voided."
)

// purchaseReturnVoidPath is where return id of the purchase purchaseID is
// voided.
func purchaseReturnVoidPath(purchaseID, id int64) string {
	return purchaseReturnPath(purchaseID, id) + "/void"
}

// voidPurchaseReturn voids the return in the path at the version its page was
// read at, and goes back to the page. A void that re-costs later sales is
// first shown as a confirmation step, which sends the version again with
// confirm=1 to void it.
func (s *site) voidPurchaseReturn(w http.ResponseWriter, r *http.Request) {
	ret, purchase, ok := s.openPurchaseReturn(w, r)
	if !ok {
		return
	}
	id := ret.ID
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, purchaseReturnPath(purchase.ID, id), purchaseTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	if !isConfirmed(r) {
		preview, err := s.purchaseReturns.PreviewVoid(r.Context(), id, version)
		if err != nil {
			s.refusePurchaseReturnVoid(w, r, purchase, id, err)
			return
		}
		if recosts(preview) {
			c := purchaseConfirmPage{
				PurchaseID: purchase.ID,
				ReturnID:   id,
				IsVoid:     true,
				Action:     purchaseReturnVoidPath(purchase.ID, id),
				Sent:       []sentField{{Name: "version", Value: strconv.FormatInt(version, 10)}},
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.purchaseReturns.Void(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refusePurchaseReturnVoid(w, r, purchase, id, err)
		return
	}
	http.Redirect(w, r, purchaseReturnPath(purchase.ID, id), http.StatusSeeOther)
}

// refusePurchaseReturnVoid answers a void the ledger refused: the error page
// for a return that does not exist, otherwise the return's page, which says
// why once in a toast, naming each item that refused it. An error that is not
// a refusal is a failure.
func (s *site) refusePurchaseReturnVoid(w http.ResponseWriter, r *http.Request, purchase ledger.Purchase, id int64, err error) {
	to := &url.URL{Path: purchaseReturnPath(purchase.ID, id)}
	switch {
	case errors.Is(err, ledger.ErrNoPurchaseReturn):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		s.refuse(w, r, to, returnVoidStale, "", nil)
		return
	case errors.Is(err, ledger.ErrPurchaseReturnVoided):
		s.refuse(w, r, to, returnVoidedAlready, "", nil)
		return
	}
	named := itemsOf(purchase)
	why := []messagePart{}
	for _, line := range ledger.LineErrors(err) {
		if e, ok := line.(*ledger.ArchivedError); ok {
			why = append(why, messagePart{Text: " " + named.label(e.ItemID, e.SKU) + " is archived; unarchive it to void this return."})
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
	s.refuseNamingTimes(w, r, to, append([]messagePart{{Text: returnNotVoided}}, why...))
}
