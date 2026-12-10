package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of a stocktake's restore is worded here, never by the error's
// own text, and said in a toast on the stocktake's page.
const (
	stocktakeNotRestored     = "The stocktake was not restored."
	stocktakeRestoreStale    = "This stocktake was changed by someone else, so it was not restored; here it is as it is now."
	stocktakeRestoredAlready = "This stocktake is already restored."
)

// stocktakeRestorePath is where stocktake id is restored.
func stocktakeRestorePath(id int64) string {
	return stocktakePath(id) + "/restore"
}

// restoreStocktake restores the voided stocktake at the version its page was
// read at, and goes back to the page. A restore that re-costs later documents
// is first shown as a confirmation step, which sends the version again with
// confirm=1 to restore it.
func (s *site) restoreStocktake(w http.ResponseWriter, r *http.Request) {
	id, ok := s.stocktakeID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, stocktakePath(id), purchaseTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	if !isConfirmed(r) {
		preview, err := s.stocktakes.PreviewRestore(r.Context(), id, version)
		if err != nil {
			s.refuseStocktakeRestore(w, r, id, err)
			return
		}
		if recosts(preview) {
			c := purchaseConfirmPage{
				StocktakeID: id,
				IsVoid:      true,
				IsRestore:   true,
				Action:      stocktakeRestorePath(id),
				Sent:        []sentField{{Name: "version", Value: strconv.FormatInt(version, 10)}},
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.stocktakes.Restore(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refuseStocktakeRestore(w, r, id, err)
		return
	}
	http.Redirect(w, r, stocktakePath(id), http.StatusSeeOther)
}

// refuseStocktakeRestore answers a restore the ledger refused: the error page
// for a stocktake that does not exist, otherwise the stocktake's page, which
// says why once in a toast, naming each item that refused it. A restore sent
// for a stocktake that is live now, restored in the meantime, says so. An error
// that is not a refusal is a failure.
func (s *site) refuseStocktakeRestore(w http.ResponseWriter, r *http.Request, id int64, err error) {
	to := &url.URL{Path: stocktakePath(id)}
	current, getErr := s.stocktakes.Get(r.Context(), id)
	if errors.Is(getErr, ledger.ErrNoStocktake) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if getErr != nil {
		s.fail(w, r, getErr)
		return
	}
	switch {
	case errors.Is(err, ledger.ErrStocktakeNotVoided), errors.Is(err, ledger.ErrStale) && current.VoidedAt.IsZero():
		s.refuse(w, r, to, stocktakeRestoredAlready, "", nil)
		return
	case errors.Is(err, ledger.ErrStale):
		s.refuse(w, r, to, stocktakeRestoreStale, "", nil)
		return
	}
	why := stocktakeRefusalReasons(err, stocktakeItemsOf(current), "restore")
	if len(why) == 0 {
		s.fail(w, r, err)
		return
	}
	s.refuseNamingTimes(w, r, to, append([]messagePart{{Text: stocktakeNotRestored}}, why...))
}
