package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of an edit to a waste is worded here, never by the error's own
// text. A refused line says why beside it; a refusal of a line the form does
// not hold, one the edit removes, is named in the toast.
const (
	wasteNotSaved   = "The waste was not saved."
	wasteStale      = "This waste was changed by someone else, so it was not saved; here it is as it is now."
	wasteVoidedEdit = "This waste is voided, so it can't be edited."
)

// wasteEditPath is the edit form of waste id.
func wasteEditPath(id int64) string {
	return wastePath(id) + "/edit"
}

// wasteEditPage is the edit form of the waste WasteID, which carries the
// Version it was read at. Its note and lines are the waste as it is now, or
// what a refused form sent, each line saying the most units it could take.
type wasteEditPage struct {
	wasteFormPage
	WasteID int64
	Version int64
}

func (p wasteEditPage) Title() string { return "Edit waste " + wasteNumber(p.WasteID) }

// Crumbs is the trail above the form.
func (p wasteEditPage) Crumbs() []docCrumb {
	return []docCrumb{
		{Label: "Waste", Href: wasteListPath},
		{Label: "Waste " + wasteNumber(p.WasteID), Href: wastePath(p.WasteID)},
		{Label: "Edit"},
	}
}

// Form is the card the page draws: the new waste form's, sent to the waste's
// edit with its version and checked against each line's limit.
func (p wasteEditPage) Form() cartForm {
	f := p.wasteFormPage.Form()
	f.Action = wasteEditPath(p.WasteID)
	f.LookupPath = wasteLookupPathOf(p.WasteID)
	f.IsUpTo = true
	lockArchivedRows(f.Cart.Rows)
	f.HiddenName, f.HiddenValue = "version", strconv.FormatInt(p.Version, 10)
	f.Header = docFormHeader{Title: "Edit Waste", Number: wasteNumber(p.WasteID)}
	f.Submit = "Save changes"
	f.CancelHref = wastePath(p.WasteID)
	return f
}

// liveWasteLines are the lines of waste not removed, in line order.
func liveWasteLines(waste ledger.Waste) []ledger.WasteLine {
	return slices.DeleteFunc(slices.Clone(waste.Lines), func(l ledger.WasteLine) bool { return !l.RemovedAt.IsZero() })
}

// editWasteForm shows the waste's cart and note to change, with the version
// they were read at. A voided waste can't be edited, so its page is shown
// instead, saying so.
func (s *site) editWasteForm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.wasteID(w, r)
	if !ok {
		return
	}
	waste, err := s.wastes.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoWaste) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !waste.VoidedAt.IsZero() {
		s.refuse(w, r, &url.URL{Path: wastePath(id)}, wasteVoidedEdit, "", nil)
		return
	}
	live := liveWasteLines(waste)
	p := wasteEditPage{
		wasteFormPage: wasteFormPage{viewer: viewerOf(r.Context()), Note: waste.Note, Lines: make([]cartLine, len(live))},
		WasteID:       id,
		Version:       waste.Version,
	}
	for i, l := range live {
		p.Lines[i] = cartLine{
			ItemText: strconv.FormatInt(l.ItemID, 10),
			Quantity: strconv.FormatInt(l.Quantity, 10),
			itemID:   l.ItemID,
			quantity: l.Quantity,
		}
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(wasteEditPath(id))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillWasteEditForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, http.StatusOK, p)
}

// fillWasteEditForm reads what the edit form offers besides its fields, as the
// new form does, then sets each known line to the most units it could take:
// its own limit when it is a live line of the waste, otherwise that of a new
// line. A line of an archived item is left as it is. A waste that is gone or
// voided has no limits; the save is refused as it is anyway, so the lines keep
// the stock they were read with.
func (s *site) fillWasteEditForm(ctx context.Context, p *wasteEditPage) error {
	if err := s.fillWasteForm(ctx, &p.wasteFormPage); err != nil {
		return err
	}
	ids := make([]int64, 0, len(p.Lines))
	for _, l := range p.Lines {
		if l.IsKnown && !l.IsArchived {
			ids = append(ids, l.itemID)
		}
	}
	limits, err := s.wastes.Limits(ctx, p.WasteID, ids)
	if errors.Is(err, ledger.ErrNoWaste) || errors.Is(err, ledger.ErrWasteVoided) {
		return nil
	}
	if err != nil {
		return err
	}
	units := wasteLimitsByItem(limits)
	for i := range p.Lines {
		l := &p.Lines[i]
		l.IsUpTo = true
		if l.IsKnown && !l.IsArchived {
			l.OnHand = units[l.itemID]
		}
	}
	return nil
}

// updateWaste changes the waste to what the edit form sent, at the version it
// was read at, and goes to its page. An edit that re-costs later documents is
// first shown as a confirmation step, which sends the same form again with
// confirm=1 to save it, or with cancel=1 to change it.
func (s *site) updateWaste(w http.ResponseWriter, r *http.Request) {
	id, ok := s.wasteID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, wasteEditPath(id), wasteTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	note := r.PostFormValue(fieldNote)
	lines, ok := wasteCartFrom(r)
	if !ok {
		s.refuse(w, r, &url.URL{Path: wasteEditPath(id)}, wasteCartUnread, "", nil)
		return
	}
	p := wasteEditPage{
		wasteFormPage: wasteFormPage{viewer: viewerOf(r.Context()), Note: note, Lines: lines},
		WasteID:       id,
		Version:       version,
	}
	if r.PostFormValue(fieldCancel) != "" {
		if err := s.fillWasteEditForm(r.Context(), &p); err != nil {
			s.fail(w, r, err)
			return
		}
		s.show(w, r, http.StatusOK, p)
		return
	}
	in := ledger.WasteEdit{Version: version, Note: note, Lines: newWasteOf(note, lines).Lines}
	if !isConfirmed(r) {
		preview, err := s.wastes.PreviewEdit(r.Context(), id, in)
		if err != nil {
			s.refuseWasteEdit(w, r, p, err)
			return
		}
		if recosts(preview) {
			c := purchaseConfirmPage{
				WasteID: id,
				Action:  wasteEditPath(id),
				Sent:    sentEdit(r, "version", fieldNote, fieldLineItem, fieldLineQty),
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.wastes.Edit(r.Context(), s.actorOf(r), id, in); err != nil {
		s.refuseWasteEdit(w, r, p, err)
		return
	}
	http.Redirect(w, r, wastePath(id), http.StatusSeeOther)
}

// refuseWasteEdit answers an edit the ledger refused: the error page for a
// waste that does not exist; the edit form as the waste is now, or its page
// when it is voided, each saying why in a toast; otherwise the form again with
// what was sent, each refused line marked with every reason. A refusal of a
// line the form does not hold names its item in the toast. An error that is
// not a refusal is a failure.
func (s *site) refuseWasteEdit(w http.ResponseWriter, r *http.Request, p wasteEditPage, err error) {
	id := p.WasteID
	switch {
	case errors.Is(err, ledger.ErrNoWaste):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		// Nothing sent is kept: the form comes back with the waste as it is now.
		s.refuse(w, r, &url.URL{Path: wasteEditPath(id)}, wasteStale, "", nil)
		return
	case errors.Is(err, ledger.ErrWasteVoided):
		s.refuse(w, r, &url.URL{Path: wastePath(id)}, wasteVoidedEdit, "", nil)
		return
	case errors.Is(err, ledger.ErrNoCurrency):
		s.refuse(w, r, &url.URL{Path: wasteEditPath(id)}, wasteNoCurrency, "", nil)
		return
	}
	invalid, isInvalid := errors.AsType[*ledger.ValidationError](err)
	refused := ledger.LineErrors(err)
	stock := stockRefusals(err)
	noAverage := noAverageRefusals(err)
	if !isInvalid && len(refused) == 0 && len(stock) == 0 && len(noAverage) == 0 {
		s.fail(w, r, err)
		return
	}
	if err := s.fillWasteEditForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	current, getErr := s.wastes.Get(r.Context(), id)
	if getErr != nil {
		s.fail(w, r, getErr)
		return
	}
	named := wasteItemsOf(current)
	p.Reasons = map[string]string{}
	if isInvalid {
		addCartReasons(p.Reasons, p.Lines, invalid)
	}
	outside := []messagePart{}
	for _, line := range refused {
		if e, ok := line.(*ledger.ArchivedError); ok && e.Line < 0 {
			outside = append(outside, messagePart{Text: " " + named.label(e.ItemID, e.SKU) + " is archived, so its line can't be removed."})
		}
	}
	addStockReasons(p.Lines, refused)
	isMarked := isInvalid || slices.ContainsFunc(refused, func(l ledger.LineError) bool { return l.LineIndex() >= 0 })
	for _, sr := range stock {
		if i := slices.IndexFunc(p.Lines, func(l cartLine) bool { return l.itemID == sr.itemID }); i >= 0 {
			p.Lines[i].addTimedReason(sr.reason(p.Lines[i].Unit))
			isMarked = true
			continue
		}
		outside = append(outside, named.stockReason(sr)...)
	}
	outside = append(outside, named.noAverageReasons(noAverage)...)
	text := wasteNotSaved
	status := http.StatusConflict
	if isMarked {
		text = wasteRefused
	}
	if isInvalid {
		status = http.StatusUnprocessableEntity
	}
	p.Toasts = []toast{{Text: text, Parts: outside, IsError: true}}
	s.show(w, r, status, p)
}
