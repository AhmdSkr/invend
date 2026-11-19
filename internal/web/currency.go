package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
)

// currencyPath is root's currency page.
const currencyPath = "/currency"

// Each refusal of a currency change is worded here, never by the error's own
// text, which carries the wrapping of the layers below.
const (
	currencyStale         = "The currency changed since this page was loaded. Check it and try again."
	currencyPricesStored  = "The currency code can't change once a price is stored."
	currencyInvalidSymbol = "A symbol is 1 to 8 characters, with no control characters."
	currencyNotSet        = "Set the currency code before its symbol."
	currencyUnknownCode   = "Choose a currency code from the list."
)

// currencyPage shows the currency and the forms that change it.
func (s *site) currencyPage(w http.ResponseWriter, r *http.Request) {
	p := currencyPage{viewer: viewerOf(r.Context())}
	setting, err := s.currency.Get(r.Context())
	switch {
	case errors.Is(err, catalog.ErrNoCurrency):
	case err != nil:
		s.fail(w, r, err)
		return
	default:
		p.Setting = &setting
		p.Code, p.Symbol = setting.Currency.Code, setting.Symbol
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(currencyPath)); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
		if code, ok := re.picks["code"]; ok {
			p.Code = code
		}
		if re.refill != "" {
			p.Symbol = re.refill
		}
	}
	s.show(w, r, http.StatusOK, p)
}

// setCurrencyCode sets the currency code, the first time or again while no
// price is stored.
func (s *site) setCurrencyCode(w http.ResponseWriter, r *http.Request) {
	version, ok := s.currencyForm(w, r)
	if !ok {
		return
	}
	code := r.PostFormValue("code")
	_, err := s.currency.SetCode(
		r.Context(),
		s.actorOf(r),
		code,
		version,
	)
	if err != nil {
		var picks map[string]string
		if cur, err := currency.Lookup(code); err == nil {
			picks = map[string]string{"code": cur.Code}
		}
		s.refuseCurrencyChange(w, r, err, "", picks)
		return
	}
	http.Redirect(w, r, currencyPath, http.StatusSeeOther)
}

// setCurrencySymbol sets the currency symbol, which may change at any time.
func (s *site) setCurrencySymbol(w http.ResponseWriter, r *http.Request) {
	version, ok := s.currencyForm(w, r)
	if !ok {
		return
	}
	symbol := r.PostFormValue("symbol")
	_, err := s.currency.SetSymbol(
		r.Context(),
		s.actorOf(r),
		symbol,
		version,
	)
	if err != nil {
		s.refuseCurrencyChange(w, r, err, symbol, nil)
		return
	}
	http.Redirect(w, r, currencyPath, http.StatusSeeOther)
}

// currencyForm reads a currency form and the version it carries, answering
// 400 for a version no page could have sent.
func (s *site) currencyForm(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if !s.parseForm(w, r) {
		return 0, false
	}
	version, err := strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	if err != nil || version < 0 {
		s.renderError(w, r, http.StatusBadRequest, "The request could not be read.")
		return 0, false
	}
	return version, true
}

// refuseCurrencyChange sends root back to the currency page, which then says
// why once in a toast, refilling the symbol field with refill and the code
// select with picks, except after a stale save, which shows what is stored.
// An error that is not a refusal is a failure.
func (s *site) refuseCurrencyChange(w http.ResponseWriter, r *http.Request, err error, refill string, picks map[string]string) {
	var message string
	switch {
	case errors.Is(err, catalog.ErrStale):
		// Refilling what was sent would let a second click overwrite the
		// change made meanwhile, now at its version; show that change.
		message, refill, picks = currencyStale, "", nil
	case errors.Is(err, catalog.ErrPricesStored):
		message = currencyPricesStored
	case errors.Is(err, catalog.ErrInvalidSymbol):
		message = currencyInvalidSymbol
	case errors.Is(err, catalog.ErrNoCurrency):
		message = currencyNotSet
	case errors.Is(err, currency.ErrUnknownCode):
		message = currencyUnknownCode
	default:
		s.fail(w, r, err)
		return
	}
	s.refuse(w, r, &url.URL{Path: currencyPath}, message, refill, picks)
}

// landing is where a sign-in leads: root goes to the currency page while no
// currency is set, everyone else home. A failed read leads home too; the
// sign-in itself has already succeeded.
func (s *site) landing(ctx context.Context, user auth.User) string {
	if !user.IsRoot {
		return "/"
	}
	_, err := s.currency.Get(ctx)
	switch {
	case errors.Is(err, catalog.ErrNoCurrency):
		return currencyPath
	case err != nil:
		s.log.ErrorContext(ctx, "read currency after sign-in", "error", err)
	}
	return "/"
}
