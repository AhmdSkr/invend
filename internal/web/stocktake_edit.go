package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of an edit to a stocktake is worded here, never by the error's
// own text. A refused line says why beside it; a refusal of a line the form
// does not hold, one the edit removes, is named in the toast.
const (
	stocktakeNotSaved   = "The stocktake was not saved."
	stocktakeStale      = "This stocktake was changed by someone else, so it was not saved; here it is as it is now."
	stocktakeVoidedEdit = "This stocktake is voided, so it can't be edited."
)

// stocktakeEditPath is the edit form of stocktake id.
func stocktakeEditPath(id int64) string {
	return stocktakePath(id) + "/edit"
}

// stocktakeEditPage is the edit form of the stocktake StocktakeID, which
// carries the Version it was read at. Its note and lines are the stocktake as
// it is now, or what a refused form sent.
type stocktakeEditPage struct {
	stocktakeFormPage
	StocktakeID int64
	Version     int64
}

func (p stocktakeEditPage) Title() string { return "Edit stocktake " + stocktakeNumber(p.StocktakeID) }

// Crumbs is the trail above the form.
func (p stocktakeEditPage) Crumbs() []docCrumb {
	return []docCrumb{
		{Label: "Stocktakes", Href: stocktakesPath},
		{Label: "Stocktake " + stocktakeNumber(p.StocktakeID), Href: stocktakePath(p.StocktakeID)},
		{Label: "Edit"},
	}
}

// Form is the card the page draws: the new stocktake form's, sent to the
// stocktake's edit with its version.
func (p stocktakeEditPage) Form() cartForm {
	f := p.stocktakeFormPage.Form()
	f.Action = stocktakeEditPath(p.StocktakeID)
	f.LookupPath = stocktakeLookupPathOf(p.StocktakeID)
	lockArchivedRows(f.Cart.Rows)
	f.HiddenName, f.HiddenValue = "version", strconv.FormatInt(p.Version, 10)
	f.Header = docFormHeader{Title: "Edit Stocktake", Number: stocktakeNumber(p.StocktakeID)}
	f.Submit = "Save changes"
	f.CancelHref = stocktakePath(p.StocktakeID)
	return f
}

// liveStocktakeLines are the lines of stocktake not removed, in line order.
func liveStocktakeLines(stocktake ledger.Stocktake) []ledger.StocktakeLine {
	return slices.DeleteFunc(slices.Clone(stocktake.Lines), func(l ledger.StocktakeLine) bool { return !l.RemovedAt.IsZero() })
}

// editStocktakeForm shows the stocktake's cart and note to change, with the
// version they were read at. Each line shows the expected number it holds, the
// count, and the cost typed for it: the one place a stocktake shows one. A
// voided stocktake can't be edited, so its page is shown instead, saying so.
func (s *site) editStocktakeForm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.stocktakeID(w, r)
	if !ok {
		return
	}
	stocktake, err := s.stocktakes.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoStocktake) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !stocktake.VoidedAt.IsZero() {
		s.refuse(w, r, &url.URL{Path: stocktakePath(id)}, stocktakeVoidedEdit, "", nil)
		return
	}
	live := liveStocktakeLines(stocktake)
	p := stocktakeEditPage{
		stocktakeFormPage: stocktakeFormPage{
			viewer: viewerOf(r.Context()), Note: stocktake.Note, Lines: make([]stocktakeLine, len(live)),
		},
		StocktakeID: id,
		Version:     stocktake.Version,
	}
	for i, l := range live {
		line := stocktakeLine{
			Expected: strconv.FormatInt(l.Expected, 10),
			Counted:  strconv.FormatInt(l.Counted, 10),
		}
		line.ItemText, line.Cost, line.itemID = strconv.FormatInt(l.ItemID, 10), l.UnitCost, l.ItemID
		p.Lines[i] = line
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(stocktakeEditPath(id))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillStocktakeForm(r.Context(), &p.stocktakeFormPage); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, http.StatusOK, p)
}

// updateStocktake changes the stocktake to what the edit form sent, at the
// version it was read at, and goes to its page. An edit that re-costs later
// documents is first shown as a confirmation step, which sends the same form
// again with confirm=1 to save it, or with cancel=1 to change it.
func (s *site) updateStocktake(w http.ResponseWriter, r *http.Request) {
	id, ok := s.stocktakeID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, stocktakeEditPath(id), stocktakeTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	note := r.PostFormValue(fieldNote)
	lines, sent, ok := stocktakeCartFrom(r)
	if !ok {
		s.refuse(w, r, &url.URL{Path: stocktakeEditPath(id)}, stocktakeCartUnread, "", nil)
		return
	}
	p := stocktakeEditPage{
		stocktakeFormPage: stocktakeFormPage{viewer: viewerOf(r.Context()), Note: note, Lines: lines},
		StocktakeID:       id,
		Version:           version,
	}
	if r.PostFormValue(fieldCancel) != "" {
		if err := s.fillStocktakeForm(r.Context(), &p.stocktakeFormPage); err != nil {
			s.fail(w, r, err)
			return
		}
		s.show(w, r, http.StatusOK, p)
		return
	}
	in := ledger.StocktakeEdit{Version: version, Note: note, Lines: sent}
	if !isConfirmed(r) {
		preview, err := s.stocktakes.PreviewEdit(r.Context(), id, in)
		if err != nil {
			s.refuseStocktakeEdit(w, r, p, err)
			return
		}
		if recosts(preview) {
			c := purchaseConfirmPage{
				StocktakeID: id,
				Action:      stocktakeEditPath(id),
				Sent: sentEdit(
					r, "version", fieldNote, fieldLineItem, fieldLineExpected, fieldLineCounted, fieldLineCost,
				),
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.stocktakes.Edit(r.Context(), s.actorOf(r), id, in); err != nil {
		s.refuseStocktakeEdit(w, r, p, err)
		return
	}
	http.Redirect(w, r, stocktakePath(id), http.StatusSeeOther)
}

// refuseStocktakeEdit answers an edit the ledger refused: the error page for a
// stocktake that does not exist; the edit form as the stocktake is now, or its
// page when it is voided, each saying why in a toast; otherwise the form again
// with what was sent, each refused field and line marked with every reason. A
// line counted against stock that has changed comes back with the stock before
// the stocktake's place as its expected number, and a toast names its item. A
// refusal of a line the form does not hold names its item in the toast. An
// error that is not a refusal is a failure.
func (s *site) refuseStocktakeEdit(w http.ResponseWriter, r *http.Request, p stocktakeEditPage, err error) {
	id := p.StocktakeID
	switch {
	case errors.Is(err, ledger.ErrNoStocktake):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		// Nothing sent is kept: the form comes back with the stocktake as it is now.
		s.refuse(w, r, &url.URL{Path: stocktakeEditPath(id)}, stocktakeStale, "", nil)
		return
	case errors.Is(err, ledger.ErrStocktakeVoided):
		s.refuse(w, r, &url.URL{Path: stocktakePath(id)}, stocktakeVoidedEdit, "", nil)
		return
	case errors.Is(err, ledger.ErrNoCurrency):
		s.refuse(w, r, &url.URL{Path: stocktakeEditPath(id)}, stocktakeNoCurrency, "", nil)
		return
	}
	invalid, isInvalid := errors.AsType[*ledger.ValidationError](err)
	stale, isStale := errors.AsType[*ledger.StaleCountError](err)
	refused := ledger.LineErrors(err)
	stock := stockRefusals(err)
	noAverage := noAverageRefusals(err)
	if !isInvalid && !isStale && len(refused) == 0 && len(stock) == 0 && len(noAverage) == 0 {
		s.fail(w, r, err)
		return
	}
	if err := s.fillStocktakeForm(r.Context(), &p.stocktakeFormPage); err != nil {
		s.fail(w, r, err)
		return
	}
	current, getErr := s.stocktakes.Get(r.Context(), id)
	if getErr != nil {
		s.fail(w, r, getErr)
		return
	}
	named := stocktakeItemsOf(current)
	for _, l := range p.Lines {
		if _, held := named[l.itemID]; !held && l.IsKnown {
			named[l.itemID] = namedItem{SKU: l.SKU, Name: l.Name, Unit: l.Unit}
		}
	}
	p.Reasons = map[string]string{}
	if isInvalid {
		addStocktakeReasons(p.Reasons, p.Lines, invalid)
	}
	addStocktakeLineRefusals(p.Lines, refused)
	outside := []messagePart{}
	for _, line := range refused {
		if e, ok := line.(*ledger.ArchivedError); ok && e.Line < 0 {
			outside = append(outside, messagePart{
				Text: " " + named.label(e.ItemID, e.SKU) + " is archived, so its line can't be removed.",
			})
		}
	}
	isMarked := isInvalid || slices.ContainsFunc(refused, func(l ledger.LineError) bool { return l.LineIndex() >= 0 })
	for _, sr := range stock {
		if i := slices.IndexFunc(p.Lines, func(l stocktakeLine) bool { return l.itemID == sr.itemID }); i >= 0 {
			p.Lines[i].addTimedReason(sr.reason(p.Lines[i].Unit))
			isMarked = true
			continue
		}
		outside = append(outside, named.stockReason(sr)...)
	}
	outside = append(outside, named.noAverageReasons(noAverage)...)
	status := http.StatusConflict
	if isInvalid {
		status = http.StatusUnprocessableEntity
	}
	p.Toasts = []toast{}
	switch {
	case isMarked:
		p.Toasts = append(p.Toasts, toast{Text: stocktakeRefused, Parts: outside, IsError: true})
	case len(outside) > 0 || !isStale:
		p.Toasts = append(p.Toasts, toast{Text: stocktakeNotSaved, Parts: outside, IsError: true})
	}
	if isStale {
		p.Toasts = append(p.Toasts, staleCountToast(p.Lines, stale))
		for _, l := range stale.Lines {
			if l.LineNo >= 1 && l.LineNo <= len(p.Lines) {
				p.Lines[l.LineNo-1].Expected = strconv.FormatInt(l.Stock, 10)
			}
		}
	}
	s.show(w, r, status, p)
}
