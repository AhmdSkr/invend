package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// newStocktakePath is the new stocktake form. Its script finds items with the
// endpoint the sale form's does, which answers here too.
const newStocktakePath = stocktakeListPath + "/new"

// fieldLineExpected and fieldLineCounted are the cart's lists a stocktake adds
// to the item list and the cost list: what the books held when the line was
// added, and what was counted.
const (
	fieldLineExpected = "line_expected[]"
	fieldLineCounted  = "line_counted[]"
)

// Each refusal on the new stocktake form is worded here, never by the error's
// own text. A refused field or line says why beside it, in the ledger's own
// sentence.
const (
	stocktakeRefused    = "The stocktake was not saved. Check the marked lines and fields."
	stocktakeTooLarge   = "The form was too large to read, so nothing was saved."
	stocktakeCartUnread = "The cart could not be read, so nothing was saved."
	stocktakeNoCurrency = "No currency is set yet, so no stocktake can be saved."
	stocktakeKeyReused  = "This form was already used for a different stocktake, so nothing was saved. Save it again to record this one."
	stocktakeBadKey     = "The form's key was missing or unreadable, so nothing was saved. Save it again."

	stocktakeCountUnread    = "A count is a whole number."
	stocktakeCountRequired  = "A count is required."
	stocktakeExpectedUnread = "This line's expected count could not be read."
)

// stocktakeLine is a line of the stocktake form: the cart line, with what was
// expected and counted as typed or sent. isCountRefused and isCostRefused say
// the ledger refused the numbers or the cost, so the boxes are marked.
// isExpectedUnread and isCountedUnread say the web layer already gave the
// reason for that field, so the ledger's is not shown a second time.
type stocktakeLine struct {
	cartLine
	Expected string
	Counted  string

	isCountRefused bool
	isCostRefused  bool

	isExpectedUnread, isCountedUnread bool
}

// stocktakeFormPage is the new stocktake form. Note and Lines fill it: empty
// on a new form, or what a refused one sent. Reasons say why the note was
// refused, by its name, and why the cart as a whole was. Key is the
// idempotency key the form sends. NeedsCurrency and Toasts are as on itemsPage.
type stocktakeFormPage struct {
	viewer
	prices
	Note          string
	Lines         []stocktakeLine
	Reasons       map[string]string
	Key           string
	NeedsCurrency bool
	Toasts        []toast
}

func (stocktakeFormPage) templateName() string { return "stocktake-form" }
func (stocktakeFormPage) Title() string        { return "New stocktake" }
func (stocktakeFormPage) Section() string      { return "stocktakes" }

// NamesTime says a toast or a line's reason names a time, for local-time.js
// to show in the viewer's own zone.
func (p stocktakeFormPage) NamesTime() bool {
	inToast := slices.ContainsFunc(p.Toasts, func(t toast) bool { return namesTime(t.Parts) })
	return inToast || slices.ContainsFunc(p.Lines, func(l stocktakeLine) bool { return namesTime(l.Reason) })
}

// Reason is why field was refused, or "" when it was not.
func (p stocktakeFormPage) Reason(field string) string { return p.Reasons[field] }

// Crumbs is the trail above the form.
func (stocktakeFormPage) Crumbs() []docCrumb {
	return []docCrumb{{Label: "Stocktakes", Href: stocktakeListPath}, {Label: "New stocktake"}}
}

// Form is the card the page draws: the cart, the note and the buttons. It
// shows no cost but the box a cost is typed in.
func (p stocktakeFormPage) Form() cartForm {
	c := currencyOf(p.prices)
	return cartForm{
		IsStocktake: true,
		Action:      newStocktakePath,
		HiddenName:  fieldKey,
		HiddenValue: p.Key,
		LookupPath:  newStocktakePath + "/lookup",
		Currency:    c,
		Header:      docFormHeader{Title: "New stocktake"},
		Cart:        newStocktakeCartView(p.Lines, c, p.Reason("lines")),
		Details: cartDetails{
			IsStocktake:     true,
			Note:            p.Note,
			NotePlaceholder: "Why the stock was counted",
			NoteReason:      p.Reason(fieldNote),
			NoteFocus:       autofocusOn(p.Reasons, []string{fieldNote}, fieldNote),
			IsDisabled:      !c.HasCurrency,
		},
		Submit:     "Save",
		CancelHref: stocktakeListPath,
	}
}

// newStocktakeForm shows the empty new stocktake form with a fresh key, with
// why the last one was refused in a toast when one waits to be shown.
func (s *site) newStocktakeForm(w http.ResponseWriter, r *http.Request) {
	p := stocktakeFormPage{viewer: viewerOf(r.Context()), Key: newFormKey()}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(newStocktakePath)); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillStocktakeForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, http.StatusOK, p)
}

// createStocktake stores the stocktake the form sent and goes to its page,
// also when the key was used before for this same stocktake. A refusal shows
// the form again with what was sent.
func (s *site) createStocktake(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, newStocktakePath, stocktakeTooLarge)
		return
	}
	note := r.PostFormValue(fieldNote)
	key := r.PostFormValue(fieldKey)
	lines, sent, ok := stocktakeCartFrom(r)
	if !ok {
		s.refuse(w, r, &url.URL{Path: newStocktakePath}, stocktakeCartUnread, "", nil)
		return
	}
	var err error
	if idempotency.CheckKey(key) != nil {
		err = idempotency.ErrBadKey
	} else {
		var made ledger.Stocktake
		in := ledger.NewStocktake{Note: note, Lines: sent}
		if made, _, err = s.stocktakes.Create(r.Context(), s.actorOf(r), key, in); err == nil {
			http.Redirect(w, r, stocktakePath(made.ID), http.StatusSeeOther)
			return
		}
	}
	s.refuseStocktake(w, r, stocktakeFormPage{Note: note, Lines: lines, Key: key}, err)
}

// stocktakeCartFrom reads the cart a stocktake form sent: the lists line_item[],
// line_expected[], line_counted[] and line_cost[], one entry each per line. ok
// is false when it can't be read at all: the lists differ in length or hold
// more lines than a page shows. A line holding an item, an expected number or a
// count that is not a whole number says so in its Reason and sends -1 for the
// number, or 0 for the item, which the ledger always refuses, so it still
// checks the rest of the cart and saves nothing.
func stocktakeCartFrom(r *http.Request) (lines []stocktakeLine, sent []ledger.NewStocktakeLine, ok bool) {
	items, expecteds := r.PostForm[fieldLineItem], r.PostForm[fieldLineExpected]
	counteds, costs := r.PostForm[fieldLineCounted], r.PostForm[fieldLineCost]
	if len(items) != len(expecteds) || len(items) != len(counteds) || len(items) != len(costs) || len(items) > maxCartRows {
		return nil, nil, false
	}
	lines = make([]stocktakeLine, len(items))
	sent = make([]ledger.NewStocktakeLine, len(items))
	for i := range items {
		l := stocktakeLine{Expected: expecteds[i], Counted: counteds[i]}
		l.ItemText, l.Cost = items[i], costs[i]
		id, idErr := strconv.ParseInt(strings.TrimSpace(items[i]), 10, 64)
		expected, expectedErr := strconv.ParseInt(strings.TrimSpace(expecteds[i]), 10, 64)
		counted, countedErr := strconv.ParseInt(strings.TrimSpace(counteds[i]), 10, 64)
		if idErr != nil {
			l.isItemUnread = true
			l.addReason(purchaseItemUnread)
			id = 0
		}
		if expectedErr != nil {
			l.isExpectedUnread = true
			l.addReason(stocktakeExpectedUnread)
			expected = -1
		}
		if countedErr != nil {
			l.isCountedUnread = true
			l.isCountRefused = true
			l.addReason(countUnreadReason(counteds[i]))
			counted = -1
		}
		l.itemID = id
		lines[i] = l
		sent[i] = ledger.NewStocktakeLine{ItemID: id, Expected: expected, Counted: counted, UnitCost: costs[i]}
	}
	return lines, sent, true
}

// countUnreadReason says why a count could not be read: it is empty, or it is
// not a whole number.
func countUnreadReason(counted string) string {
	if strings.TrimSpace(counted) == "" {
		return stocktakeCountRequired
	}
	return stocktakeCountUnread
}

// addStocktakeReasons records why the ledger refused each field: the note's in
// reasons by its name, the cart's as a whole under "lines", and each line's on
// the line in lines, which the ledger names by its place in the cart. A field
// of a line that the web layer already gave a reason for is skipped. A refused
// count, expected number or cost also marks its box.
func addStocktakeReasons(reasons map[string]string, lines []stocktakeLine, invalid *ledger.ValidationError) {
	own := &ledger.ValidationError{Subject: invalid.Subject, Fields: []ledger.FieldError{}}
	for _, fe := range invalid.Fields {
		rest, isLines := strings.CutPrefix(fe.Field, "lines")
		if isLines && rest != "" {
			continue
		}
		own.Fields = append(own.Fields, fe)
	}
	addCartReasons(reasons, []cartLine{}, own)
	for _, fe := range invalid.Fields {
		rest, isLines := strings.CutPrefix(fe.Field, "lines/")
		if !isLines {
			continue
		}
		place, field, _ := strings.Cut(rest, "/")
		n, err := strconv.Atoi(place)
		if err != nil || n < 0 || n >= len(lines) {
			continue
		}
		l := &lines[n]
		switch {
		case field == "item_id" && l.isItemUnread, field == "counted" && l.isCountedUnread, field == "expected" && l.isExpectedUnread:
			continue
		case field == "counted" || field == "expected":
			l.isCountRefused = true
		case field == "unit_cost":
			l.isCostRefused = true
		}
		l.addReason(fe.Reason)
	}
}

// staleCountToast says in plain words which items had their stock change since
// the lines were added, and what the form now does about it. It names each
// item, as the lines were filled, with the stock it holds now and the number
// the count was made against.
func staleCountToast(lines []stocktakeLine, stale *ledger.StaleCountError) toast {
	var text strings.Builder
	for _, s := range stale.Lines {
		name := "item " + strconv.FormatInt(s.ItemID, 10)
		if s.LineNo >= 1 && s.LineNo <= len(lines) && lines[s.LineNo-1].Name != "" {
			name = lines[s.LineNo-1].Name
		}
		if text.Len() > 0 {
			text.WriteString(" ")
		}
		text.WriteString("The stock of " + name + " is " + strconv.FormatInt(s.Stock, 10) +
			" now, not " + strconv.FormatInt(s.Expected, 10) + " as it was when you started counting.")
	}
	text.WriteString(" Check the count and save again.")
	return toast{Text: text.String(), IsError: true}
}

// refuseStocktake shows the form p again with what was sent, each refused
// field's and line's reason beside it and one short toast saying the stocktake
// was not saved. A line counted against stock that has changed comes back with
// the count and cost as typed and the stock it has now as its expected number,
// and a toast names its item. A key that is the fault is replaced with a fresh
// one, as the same would be refused again; any other refusal keeps it. An error
// that is not a refusal is a failure.
func (s *site) refuseStocktake(w http.ResponseWriter, r *http.Request, p stocktakeFormPage, err error) {
	var status int
	p.Reasons = map[string]string{}
	refused := ledger.LineErrors(err)
	stale, isStale := errors.AsType[*ledger.StaleCountError](err)
	switch invalid, isInvalid := errors.AsType[*ledger.ValidationError](err); {
	case errors.Is(err, ledger.ErrNoCurrency):
		status = http.StatusUnprocessableEntity
		p.Toasts = []toast{{Text: stocktakeNoCurrency, IsError: true}}
	case isInvalid:
		status = http.StatusUnprocessableEntity
		addStocktakeReasons(p.Reasons, p.Lines, invalid)
		addStocktakeLineRefusals(p.Lines, refused)
		p.Toasts = []toast{{Text: stocktakeRefused, IsError: true}}
	case len(refused) > 0 || isStale:
		status = http.StatusConflict
		addStocktakeLineRefusals(p.Lines, refused)
		if len(refused) > 0 {
			p.Toasts = []toast{{Text: stocktakeRefused, IsError: true}}
		}
	case errors.Is(err, idempotency.ErrKeyReused):
		status = http.StatusUnprocessableEntity
		p.Key = newFormKey()
		p.Toasts = []toast{{Text: stocktakeKeyReused, IsError: true}}
	case errors.Is(err, idempotency.ErrBadKey):
		status = http.StatusBadRequest
		p.Key = newFormKey()
		p.Toasts = []toast{{Text: stocktakeBadKey, IsError: true}}
	default:
		s.fail(w, r, err)
		return
	}
	p.viewer = viewerOf(r.Context())
	if err := s.fillStocktakeForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	if isStale && !errors.Is(err, ledger.ErrNoCurrency) {
		p.Toasts = append(p.Toasts, staleCountToast(p.Lines, stale))
		for _, l := range stale.Lines {
			if l.LineNo >= 1 && l.LineNo <= len(p.Lines) {
				p.Lines[l.LineNo-1].Expected = strconv.FormatInt(l.Stock, 10)
			}
		}
	}
	s.show(w, r, status, p)
}

// addStocktakeLineRefusals says why the ledger refused lines whose item is
// archived or whose stock would pass a limit.
func addStocktakeLineRefusals(lines []stocktakeLine, refused []ledger.LineError) {
	for _, line := range refused {
		var reason string
		switch line.(type) {
		case *ledger.ArchivedError:
			reason = purchaseLineArchived
		case *ledger.LimitError:
			reason = purchaseLineOverLimit
		default:
			continue
		}
		if i := line.LineIndex(); i >= 0 && i < len(lines) {
			lines[i].addReason(reason)
		}
	}
}

// fillStocktakeForm reads what a stocktake form offers besides its fields: the
// currency, and for each line of the cart its item. The stock the item has now
// is not drawn: a line shows what it was expected to hold.
func (s *site) fillStocktakeForm(ctx context.Context, p *stocktakeFormPage) error {
	var err error
	if p.prices, p.NeedsCurrency, err = s.readPrices(ctx); err != nil {
		return err
	}
	carts := make([]cartLine, len(p.Lines))
	for i, l := range p.Lines {
		carts[i] = l.cartLine
	}
	if err := s.fillCartLines(ctx, carts); err != nil {
		return err
	}
	for i := range p.Lines {
		p.Lines[i].cartLine = carts[i]
	}
	return nil
}
