package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of a waste's restore is worded here, never by the error's own
// text, and said in a toast on the waste's page.
const (
	wasteNotRestored     = "The waste was not restored."
	wasteRestoreStale    = "This waste was changed by someone else, so it was not restored; here it is as it is now."
	wasteRestoredAlready = "This waste is already restored."
)

// wasteRestorePath is where waste id is restored.
func wasteRestorePath(id int64) string {
	return wastePath(id) + "/restore"
}

// restoreWaste restores the voided waste at the version its page was read at,
// and goes back to the page. A restore that re-costs later documents is first
// shown as a confirmation step, which sends the version again with confirm=1
// to restore it.
func (s *site) restoreWaste(w http.ResponseWriter, r *http.Request) {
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
		preview, err := s.wastes.PreviewRestore(r.Context(), id, version)
		if err != nil {
			s.refuseWasteRestore(w, r, id, err)
			return
		}
		if recosts(preview) {
			c := purchaseConfirmPage{
				WasteID:   id,
				IsVoid:    true,
				IsRestore: true,
				Action:    wasteRestorePath(id),
				Sent:      []sentField{{Name: "version", Value: strconv.FormatInt(version, 10)}},
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.wastes.Restore(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refuseWasteRestore(w, r, id, err)
		return
	}
	http.Redirect(w, r, wastePath(id), http.StatusSeeOther)
}

// refuseWasteRestore answers a restore the ledger refused: the error page for
// a waste that does not exist, otherwise the waste's page, which says why once
// in a toast, naming each item that refused it. A restore sent for a waste
// that is live now, restored in the meantime, says so. An error that is not a
// refusal is a failure.
func (s *site) refuseWasteRestore(w http.ResponseWriter, r *http.Request, id int64, err error) {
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
	case errors.Is(err, ledger.ErrWasteNotVoided), errors.Is(err, ledger.ErrStale) && current.VoidedAt.IsZero():
		s.refuse(w, r, to, wasteRestoredAlready, "", nil)
		return
	case errors.Is(err, ledger.ErrStale):
		s.refuse(w, r, to, wasteRestoreStale, "", nil)
		return
	}
	why := wasteRefusalReasons(err, wasteItemsOf(current), "restore")
	if len(why) == 0 {
		s.fail(w, r, err)
		return
	}
	s.refuseNamingTimes(w, r, to, append([]messagePart{{Text: wasteNotRestored}}, why...))
}
