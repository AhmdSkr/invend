package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of a sale's restore is worded here, never by the error's own
// text, and said in a toast on the receipt.
const (
	saleNotRestored     = "The sale was not restored."
	saleRestoreStale    = "This sale was changed by someone else, so it was not restored; here it is as it is now."
	saleRestoredAlready = "This sale is already restored."
)

// saleRestorePath is where sale id is restored.
func saleRestorePath(id int64) string {
	return salePath(id) + "/restore"
}

// restoreSale restores the voided sale at the version its receipt was read
// at, and goes back to the receipt. A restore that re-costs later sales or
// restores refunds is first shown as a confirmation step, which sends the
// version again with confirm=1 to restore it.
func (s *site) restoreSale(w http.ResponseWriter, r *http.Request) {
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
		preview, err := s.sales.PreviewRestore(r.Context(), id, version)
		if err != nil {
			s.refuseSaleRestore(w, r, id, err)
			return
		}
		if recosts(preview) || len(preview.Refunds) > 0 {
			c := purchaseConfirmPage{
				SaleID:    id,
				IsVoid:    true,
				IsRestore: true,
				Action:    saleRestorePath(id),
				Sent:      []sentField{{Name: "version", Value: strconv.FormatInt(version, 10)}},
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.sales.Restore(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refuseSaleRestore(w, r, id, err)
		return
	}
	http.Redirect(w, r, salePath(id), http.StatusSeeOther)
}

// refuseSaleRestore answers a restore the ledger refused: the error page for
// a sale that does not exist, otherwise the receipt, which says why once in
// a toast, naming each item that refused it. An error that is not a refusal
// is a failure.
func (s *site) refuseSaleRestore(w http.ResponseWriter, r *http.Request, id int64, err error) {
	to := &url.URL{Path: salePath(id)}
	switch {
	case errors.Is(err, ledger.ErrNoSale):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		s.refuse(w, r, to, saleRestoreStale, "", nil)
		return
	case errors.Is(err, ledger.ErrSaleNotVoided):
		s.refuse(w, r, to, saleRestoredAlready, "", nil)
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
			why = append(why, messagePart{Text: " " + named.label(e.ItemID, e.SKU) + " is archived; unarchive it to restore this sale."})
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
	s.refuseNamingTimes(w, r, to, append([]messagePart{{Text: saleNotRestored}}, why...))
}
