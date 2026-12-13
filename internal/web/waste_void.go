package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of a waste's void is worded here, never by the error's own
// text, and said in a toast on the waste's page.
const (
	wasteNotVoided     = "The waste was not voided."
	wasteVoidStale     = "This waste was changed by someone else, so it was not voided; here it is as it is now."
	wasteVoidedAlready = "This waste is already voided."
)

// wasteVoidPath is where waste id is voided.
func wasteVoidPath(id int64) string {
	return wastePath(id) + "/void"
}

// voidWaste voids the waste at the version its page was read at, and goes
// back to the page. A void that re-costs later documents is first shown as a
// confirmation step, which sends the version again with confirm=1 to void it.
func (s *site) voidWaste(w http.ResponseWriter, r *http.Request) {
	id, ok := s.wasteID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, wastePath(id), purchaseTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	if !isConfirmed(r) {
		preview, err := s.wastes.PreviewVoid(r.Context(), id, version)
		if err != nil {
			s.refuseWasteVoid(w, r, id, err)
			return
		}
		if recosts(preview) {
			c := purchaseConfirmPage{
				WasteID: id,
				IsVoid:  true,
				Action:  wasteVoidPath(id),
				Sent:    []sentField{{Name: "version", Value: strconv.FormatInt(version, 10)}},
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.wastes.Void(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refuseWasteVoid(w, r, id, err)
		return
	}
	http.Redirect(w, r, wastePath(id), http.StatusSeeOther)
}

// refuseWasteVoid answers a void the ledger refused: the error page for a
// waste that does not exist, otherwise the waste's page, which says why once
// in a toast, naming each item that refused it. An error that is not a refusal
// is a failure.
func (s *site) refuseWasteVoid(w http.ResponseWriter, r *http.Request, id int64, err error) {
	to := &url.URL{Path: wastePath(id)}
	current, getErr := s.wastes.Get(r.Context(), id)
	if errors.Is(getErr, ledger.ErrNoWaste) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if getErr != nil {
		s.fail(w, r, getErr)
		return
	}
	switch {
	case errors.Is(err, ledger.ErrWasteVoided), errors.Is(err, ledger.ErrStale) && !current.VoidedAt.IsZero():
		s.refuse(w, r, to, wasteVoidedAlready, "", nil)
		return
	case errors.Is(err, ledger.ErrStale):
		s.refuse(w, r, to, wasteVoidStale, "", nil)
		return
	}
	named := wasteItemsOf(current)
	why := wasteRefusalReasons(err, named, "void")
	if len(why) == 0 {
		s.fail(w, r, err)
		return
	}
	s.refuseNamingTimes(w, r, to, append([]messagePart{{Text: wasteNotVoided}}, why...))
}

// wasteRefusalReasons say why a void or restore (the verb) was refused, in the
// order found: each archived item to unarchive, each stock or limit refusal
// with its date, and each item left with no stock to value a stocktake's
// units. It is empty when err is not a refusal.
func wasteRefusalReasons(err error, named purchaseItems, verb string) []messagePart {
	why := []messagePart{}
	for _, line := range ledger.LineErrors(err) {
		if e, ok := line.(*ledger.ArchivedError); ok {
			why = append(why, messagePart{Text: " " + named.label(e.ItemID, e.SKU) + " is archived; unarchive it to " + verb + " this waste."})
		}
	}
	for _, sr := range stockRefusals(err) {
		why = append(why, named.stockReason(sr)...)
	}
	return append(why, named.noAverageReasons(noAverageRefusals(err))...)
}

// wasteItemsOf are the items of every line of waste, removed ones included.
func wasteItemsOf(waste ledger.Waste) purchaseItems {
	items := purchaseItems{}
	for _, l := range waste.Lines {
		items[l.ItemID] = namedItem{SKU: l.ItemSKU, Name: l.ItemName, Unit: l.ItemUnit}
	}
	return items
}

// noAverageRefusals returns every *ledger.NoAverageError in err's tree, in
// the order found.
func noAverageRefusals(err error) []*ledger.NoAverageError {
	found := []*ledger.NoAverageError{}
	var walk func(err error)
	walk = func(err error) {
		switch e := err.(type) {
		case *ledger.NoAverageError:
			found = append(found, e)
		case interface{ Unwrap() []error }:
			for _, child := range e.Unwrap() {
				walk(child)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	return found
}

// noAverageReasons say, for each refusal, which item has no stock at the
// stocktake's date to value the units the stocktake found, each led by a space
// so that it follows a message.
func (items purchaseItems) noAverageReasons(refusals []*ledger.NoAverageError) []messagePart {
	parts := []messagePart{}
	for _, e := range refusals {
		parts = append(parts,
			messagePart{Text: " " + items.label(e.ItemID, "") + " has no stock at "},
			messagePart{At: e.At},
			messagePart{Text: " to value the units a stocktake found; give that stocktake a cost, or leave stock before it."},
		)
	}
	return parts
}
