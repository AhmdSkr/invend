package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of a void is worded here, never by the error's own text, and
// said in a toast on the receipt.
const (
	purchaseNotVoided     = "The purchase was not voided."
	purchaseVoidStale     = "This purchase was changed by someone else, so it was not voided; here it is as it is now."
	purchaseVoidedAlready = "This purchase is already voided."
)

// purchaseVoidPath is where purchase id is voided.
func purchaseVoidPath(id int64) string {
	return purchasePath(id) + "/void"
}

// voidPurchase voids the purchase at the version its receipt was read at,
// and goes back to the receipt. A void that re-costs later sales or voids
// returns is first shown as a confirmation step, which sends the version
// again with confirm=1 to void it.
func (s *site) voidPurchase(w http.ResponseWriter, r *http.Request) {
	id, ok := s.purchaseID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, purchasePath(id), purchaseTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	if !isConfirmed(r) {
		preview, err := s.purchases.PreviewVoid(r.Context(), id, version)
		if err != nil {
			s.refusePurchaseVoid(w, r, id, err)
			return
		}
		if recosts(preview) || len(preview.Returns) > 0 {
			c := purchaseConfirmPage{
				PurchaseID: id,
				IsVoid:     true,
				Action:     purchaseVoidPath(id),
				Sent:       []sentField{{Name: "version", Value: strconv.FormatInt(version, 10)}},
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.purchases.Void(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refusePurchaseVoid(w, r, id, err)
		return
	}
	http.Redirect(w, r, purchasePath(id), http.StatusSeeOther)
}

// refusePurchaseVoid answers a void the ledger refused: the error page for a
// purchase that does not exist, otherwise the receipt, which says why once
// in a toast, naming each item that refused it. An error that is not a
// refusal is a failure.
func (s *site) refusePurchaseVoid(w http.ResponseWriter, r *http.Request, id int64, err error) {
	to := &url.URL{Path: purchasePath(id)}
	switch {
	case errors.Is(err, ledger.ErrNoPurchase):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		s.refuse(w, r, to, purchaseVoidStale, "", nil)
		return
	case errors.Is(err, ledger.ErrVoided):
		s.refuse(w, r, to, purchaseVoidedAlready, "", nil)
		return
	}
	current, getErr := s.purchases.Get(r.Context(), id)
	if getErr != nil {
		s.fail(w, r, getErr)
		return
	}
	named := itemsOf(current)
	why := []messagePart{}
	for _, line := range ledger.LineErrors(err) {
		if e, ok := line.(*ledger.ArchivedError); ok {
			why = append(why, messagePart{Text: " " + named.label(e.ItemID, e.SKU) + " is archived; unarchive it to void this purchase."})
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
	s.refuseNamingTimes(w, r, to, append([]messagePart{{Text: purchaseNotVoided}}, why...))
}
