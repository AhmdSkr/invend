package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of a stocktake's void is worded here, never by the error's own
// text, and said in a toast on the stocktake's page.
const (
	stocktakeNotVoided     = "The stocktake was not voided."
	stocktakeVoidStale     = "This stocktake was changed by someone else, so it was not voided; here it is as it is now."
	stocktakeVoidedAlready = "This stocktake is already voided."
)

// stocktakeVoidPath is where stocktake id is voided.
func stocktakeVoidPath(id int64) string {
	return stocktakePath(id) + "/void"
}

// voidStocktake voids the stocktake at the version its page was read at, and
// goes back to the page. A void that re-costs later documents is first shown
// as a confirmation step, which sends the version again with confirm=1 to void
// it.
func (s *site) voidStocktake(w http.ResponseWriter, r *http.Request) {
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
		preview, err := s.stocktakes.PreviewVoid(r.Context(), id, version)
		if err != nil {
			s.refuseStocktakeVoid(w, r, id, err)
			return
		}
		if recosts(preview) {
			c := purchaseConfirmPage{
				StocktakeID: id,
				IsVoid:      true,
				Action:      stocktakeVoidPath(id),
				Sent:        []sentField{{Name: "version", Value: strconv.FormatInt(version, 10)}},
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.stocktakes.Void(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refuseStocktakeVoid(w, r, id, err)
		return
	}
	http.Redirect(w, r, stocktakePath(id), http.StatusSeeOther)
}

// refuseStocktakeVoid answers a void the ledger refused: the error page for a
// stocktake that does not exist, otherwise the stocktake's page, which says why
// once in a toast, naming each item that refused it. An error that is not a
// refusal is a failure.
func (s *site) refuseStocktakeVoid(w http.ResponseWriter, r *http.Request, id int64, err error) {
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
	case errors.Is(err, ledger.ErrStocktakeVoided), errors.Is(err, ledger.ErrStale) && !current.VoidedAt.IsZero():
		s.refuse(w, r, to, stocktakeVoidedAlready, "", nil)
		return
	case errors.Is(err, ledger.ErrStale):
		s.refuse(w, r, to, stocktakeVoidStale, "", nil)
		return
	}
	why := stocktakeRefusalReasons(err, stocktakeItemsOf(current), "void")
	if len(why) == 0 {
		s.fail(w, r, err)
		return
	}
	s.refuseNamingTimes(w, r, to, append([]messagePart{{Text: stocktakeNotVoided}}, why...))
}

// stocktakeRefusalReasons say why a void or restore (the verb) was refused, in
// the order found: each archived item to unarchive, each stock or limit
// refusal with its date, and each item left with no stock to value the units a
// later stocktake found. It is empty when err is not a refusal.
func stocktakeRefusalReasons(err error, named purchaseItems, verb string) []messagePart {
	why := []messagePart{}
	for _, line := range ledger.LineErrors(err) {
		if e, ok := line.(*ledger.ArchivedError); ok {
			why = append(why, messagePart{
				Text: " " + named.label(e.ItemID, e.SKU) + " is archived; unarchive it to " + verb + " this stocktake.",
			})
		}
	}
	for _, sr := range stockRefusals(err) {
		why = append(why, named.stockReason(sr)...)
	}
	return append(why, named.noAverageReasons(noAverageRefusals(err))...)
}

// stocktakeItemsOf are the items of every line of stocktake, removed ones
// included.
func stocktakeItemsOf(stocktake ledger.Stocktake) purchaseItems {
	items := purchaseItems{}
	for _, l := range stocktake.Lines {
		items[l.ItemID] = namedItem{SKU: l.SKU, Name: l.Name, Unit: l.Unit}
	}
	return items
}
