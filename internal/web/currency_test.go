package web

import (
	"errors"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
)

// lockedCodeForm opens the code form once a price is stored.
const lockedCodeForm = `<fieldset class="fieldset" disabled>`

// siteWithoutCurrency makes root straight in a fresh database, as a setup
// whose currency failed to save leaves it, and starts the routes over it. It
// returns the site and root's key.
func siteWithoutCurrency(t *testing.T) (*testSite, string) {
	t.Helper()
	d := openDB(t)
	_, key, err := auth.NewUsers(d).CreateRoot(t.Context(), rootName)
	if err != nil {
		t.Fatal(err)
	}
	return siteOver(t, d), key
}

// storedCurrency returns the stored currency, failing the test without one.
func (s *testSite) storedCurrency(t *testing.T) catalog.CurrencySetting {
	t.Helper()
	got, err := s.currency.Get(t.Context())
	if err != nil {
		t.Fatalf("get currency: %v", err)
	}
	return got
}

// storePrice puts a priced item straight into the database.
func (s *testSite) storePrice(t *testing.T) {
	t.Helper()
	_, err := s.db.ExecContext(t.Context(),
		"INSERT INTO items (sku, name, selling_price, created_at, updated_at) VALUES ('KIT-1', 'Kit', 1250, 0, 0)")
	if err != nil {
		t.Fatal(err)
	}
}

// postCurrency posts a currency form, "code" or "symbol", with value at
// version, as the session token.
func (s *testSite) postCurrency(t *testing.T, form, value string, version int64, token string) *httptest.ResponseRecorder {
	t.Helper()
	return s.do(t, http.MethodPost, "/currency/"+form, url.Values{form: {value}, "version": {strconv.FormatInt(version, 10)}}, token)
}

// wantCurrencyRefused checks rec redirects to the currency page with the
// refusal cookie and follows it as the session token: the page says message
// in an error toast, once, and the redirect itself says nothing. It returns
// the page.
func (s *testSite) wantCurrencyRefused(t *testing.T, rec *httptest.ResponseRecorder, token, message string) string {
	t.Helper()
	c := refusalCookieIn(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/currency" || c == nil {
		t.Fatalf("got %d to %q with refusal cookie %v, want 303 to /currency with one: %s",
			rec.Code, rec.Header().Get("Location"), c, rec.Body.String())
	}
	page := s.doWith(t, http.MethodGet, "/currency", nil, session(token), c)
	body := page.Body.String()
	_, toasts, ok := strings.Cut(body, toastStack)
	if page.Code != http.StatusOK || !ok || !strings.Contains(toasts, `role="alert"`) || !strings.Contains(toasts, template.HTMLEscapeString(message)) {
		t.Errorf("want the currency page saying %q in a toast, got %d: %s", message, page.Code, body)
	}
	if strings.Contains(toasts, "currency:") {
		t.Errorf("the toast shows an error's wrapping: %s", toasts)
	}
	if again := s.doWith(t, http.MethodGet, "/currency", nil, session(token), c); strings.Contains(again.Body.String(), toastStack) {
		t.Error("a reload shows the refusal again")
	}
	return body
}

func TestSetupStoresTheChosenCurrency(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {s.setupCode(t)}, "username": {rootName}, "currency": {"JPY"}}, "")
	s.followToKey(t, rec, tokenIn(t, rec))

	want := catalog.CurrencySetting{Currency: currency.Currency{Code: "JPY", Exponent: 0}, Symbol: "¥", Version: 1}
	if got := s.storedCurrency(t); got != want {
		t.Errorf("stored %+v, want %+v", got, want)
	}
}

func TestSetupOffersEveryCurrencyCode(t *testing.T) {
	t.Parallel()
	body := newSite(t).do(t, http.MethodGet, "/setup", nil, "").Body.String()
	for _, want := range []string{`<select id="currency" name="currency" class="select w-full" required>`, `<option value="">`, `<option value="USD">USD</option>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the setup page is missing %q", want)
		}
	}
	if got, want := strings.Count(body, "<option value=\""), len(currency.Codes())+1; got != want {
		t.Errorf("%d options, want %d", got, want)
	}
}

func TestSetupRefusesAMissingOrUnknownCurrency(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		currency []string
	}{
		{name: "no currency", currency: nil},
		{name: "an empty currency", currency: []string{""}},
		{name: "an unknown code", currency: []string{"XYZ"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			form := url.Values{"code": {s.setupCode(t)}, "username": {rootName}}
			if tt.currency != nil {
				form["currency"] = tt.currency
			}

			rec := s.do(t, http.MethodPost, "/setup", form, "")

			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Choose the currency prices are in.") {
				t.Errorf("got %d, want 400 asking for the currency", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), `value="`+rootName+`"`) {
				t.Error("the username was not kept")
			}
			if sessionCookieIn(rec) != nil || countUsers(t, s) != 0 {
				t.Error("a refused setup signed in or made an account")
			}
			if _, err := s.currency.Get(t.Context()); !errors.Is(err, catalog.ErrNoCurrency) {
				t.Errorf("get currency = %v, want none stored", err)
			}
			s.setUp(t)
		})
	}
}

func TestCurrencyRoutesAreRootOnly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, clerkKey := s.addUser(t, root, "clerk")
	clerk := s.signIn(t, "clerk", clerkKey)
	before := s.storedCurrency(t)

	routes := []struct {
		method string
		target string
		form   url.Values
	}{
		{method: http.MethodGet, target: "/currency"},
		{method: http.MethodPost, target: "/currency/code", form: url.Values{"code": {"EUR"}, "version": {"1"}}},
		{method: http.MethodPost, target: "/currency/symbol", form: url.Values{"symbol": {"X"}, "version": {"1"}}},
		{method: http.MethodGet, target: "/currency/code"},
		{method: http.MethodPost, target: "/currency", form: url.Values{}},
	}
	for _, route := range routes {
		t.Run(route.method+" "+route.target, func(t *testing.T) {
			s.wantUnknownPage(t, s.do(t, route.method, route.target, route.form, clerk), clerk)
		})
	}
	if got := s.storedCurrency(t); got != before {
		t.Errorf("stored %+v, want %+v unchanged", got, before)
	}
	t.Run("root gets the wrong-method page", func(t *testing.T) {
		if rec := s.do(t, http.MethodGet, "/currency/code", nil, root); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("got %d, want 405", rec.Code)
		}
	})
}

// The sidebar has no Currency entry for anyone; root still reaches the page.
func TestTheSidebarHasNoCurrencyEntry(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, clerkKey := s.addUser(t, root, "clerk")
	clerk := s.signIn(t, "clerk", clerkKey)

	for _, target := range []string{"/", "/account"} {
		for who, token := range map[string]string{"root": root, "clerk": clerk} {
			// Root's own history may link the currency it set; the sidebar
			// never offers it.
			if strings.Contains(s.do(t, http.MethodGet, target, nil, token).Body.String(), `<li><a href="/currency"`) {
				t.Errorf("GET %s shows %s a Currency entry", target, who)
			}
		}
	}
	if rec := s.do(t, http.MethodGet, "/currency", nil, root); rec.Code != http.StatusOK {
		t.Errorf("root gets %d from the currency page, want 200", rec.Code)
	}
}

func TestTheCurrencyPageBeforeACurrencyIsSet(t *testing.T) {
	t.Parallel()
	s, key := siteWithoutCurrency(t)
	root := s.signIn(t, rootName, key)

	body := s.do(t, http.MethodGet, "/currency", nil, root).Body.String()
	for _, want := range []string{
		"No price can be entered until the currency is set.", `action="/currency/code"`,
		`<input type="hidden" name="version" value="0">`, `<option value="">Choose a code</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the currency page is missing %q", want)
		}
	}
	if strings.Contains(body, `action="/currency/symbol"`) || strings.Contains(body, "<bdi>") {
		t.Error("the page offers a symbol before a currency is set")
	}

	s.wantCurrencyRefused(t, s.postCurrency(t, "symbol", "$", 0, root), root, currencyNotSet)

	wantRedirect(t, s.postCurrency(t, "code", "GBP", 0, root), "/currency")
	if got := s.storedCurrency(t); got.Currency.Code != "GBP" || got.Symbol != "£" {
		t.Errorf("stored %+v, want GBP with £", got)
	}
}

func TestChangingTheCurrencyCodeBeforeAnyPrice(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)

	body := s.do(t, http.MethodGet, "/currency", nil, root).Body.String()
	for _, want := range []string{
		`<p class="font-mono font-semibold">USD</p>`, `<p class="font-semibold tabular-nums">2</p>`, "<bdi>$</bdi>",
		`<input type="hidden" name="version" value="1">`, `<option value="USD" selected>USD</option>`, `action="/currency/symbol"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the currency page is missing %q", want)
		}
	}
	if strings.Contains(body, lockedCodeForm) || strings.Contains(body, "locked") {
		t.Error("the code is locked with no price stored")
	}

	wantRedirect(t, s.postCurrency(t, "code", "KWD", 1, root), "/currency")
	want := catalog.CurrencySetting{Currency: currency.Currency{Code: "KWD", Exponent: 3}, Symbol: "KWD", Version: 2}
	if got := s.storedCurrency(t); got != want {
		t.Errorf("stored %+v, want %+v", got, want)
	}

	page := s.wantCurrencyRefused(t, s.postCurrency(t, "code", "XYZ", 2, root), root, currencyUnknownCode)
	if !strings.Contains(page, `<option value="KWD" selected>KWD</option>`) {
		t.Error("the code select does not show the stored code")
	}
}

func TestTheCurrencyCodeIsLockedOnceAPriceIsStored(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.storePrice(t)

	body := s.do(t, http.MethodGet, "/currency", nil, root).Body.String()
	if !strings.Contains(body, "The code is locked because prices or costs are stored in it.") || !strings.Contains(body, lockedCodeForm) {
		t.Error("the page does not show the code locked and its form disabled")
	}
	if n := strings.Count(body, " disabled>"); n != 1 {
		t.Errorf("%d disabled fieldsets, want only the code form's", n)
	}

	page := s.wantCurrencyRefused(t, s.postCurrency(t, "code", "EUR", 1, root), root, currencyPricesStored)
	if !strings.Contains(page, `<option value="EUR" selected>EUR</option>`) {
		t.Error("the refused code was not kept in the select")
	}
	if got := s.storedCurrency(t); got.Currency.Code != "USD" {
		t.Errorf("stored %+v, want USD kept", got)
	}
}

func TestChangingTheCurrencySymbol(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.storePrice(t)

	wantRedirect(t, s.postCurrency(t, "symbol", " US$ ", 1, root), "/currency")
	if got := s.storedCurrency(t); got.Symbol != "US$" || got.Version != 2 {
		t.Errorf("stored %+v, want symbol US$ at version 2", got)
	}
	if body := s.do(t, http.MethodGet, "/currency", nil, root).Body.String(); !strings.Contains(body, "<bdi>US$</bdi>") {
		t.Error("the page does not show the new symbol isolated")
	}

	page := s.wantCurrencyRefused(t, s.postCurrency(t, "symbol", "123456789", 2, root), root, currencyInvalidSymbol)
	if !strings.Contains(page, `value="123456789"`) {
		t.Error("the refused symbol was not refilled")
	}
}

func TestAStaleCurrencyFormIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	wantRedirect(t, s.postCurrency(t, "symbol", "US$", 1, root), "/currency")

	s.wantCurrencyRefused(t, s.postCurrency(t, "symbol", "$$", 1, root), root, currencyStale)
	s.wantCurrencyRefused(t, s.postCurrency(t, "code", "EUR", 1, root), root, currencyStale)
	if got := s.storedCurrency(t); got.Symbol != "US$" || got.Currency.Code != "USD" || got.Version != 2 {
		t.Errorf("stored %+v, want USD with US$ kept at version 2", got)
	}

	t.Run("the page shows what is stored, not what was refused", func(t *testing.T) {
		page := s.wantCurrencyRefused(t, s.postCurrency(t, "symbol", "OLD", 1, root), root, currencyStale)
		if strings.Contains(page, `value="OLD"`) || !strings.Contains(page, `name="symbol" value="US$"`) {
			t.Error("the symbol field does not hold the stored symbol")
		}
		if !strings.Contains(page, `<input type="hidden" name="version" value="2">`) {
			t.Error("the forms do not carry the current version")
		}
		page = s.wantCurrencyRefused(t, s.postCurrency(t, "code", "EUR", 1, root), root, currencyStale)
		if !strings.Contains(page, `<option value="USD" selected>USD</option>`) || strings.Contains(page, `<option value="EUR" selected>`) {
			t.Error("the code select does not hold the stored code")
		}
	})

	if rec := s.do(t, http.MethodPost, "/currency/symbol", url.Values{"symbol": {"X"}, "version": {"one"}}, root); rec.Code != http.StatusBadRequest {
		t.Errorf("an unreadable version got %d, want 400", rec.Code)
	}
}

func TestSignInLandsRootOnTheCurrencyPageUntilOneIsSet(t *testing.T) {
	t.Parallel()
	s, key := siteWithoutCurrency(t)
	clerk, clerkKey, err := s.site.users.Add(t.Context(), s.actor(t), "clerk")
	if err != nil {
		t.Fatal(err)
	}
	signIn := func(name, key string) *httptest.ResponseRecorder {
		t.Helper()
		return s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {name}, "key": {key}}, "")
	}

	wantRedirect(t, signIn(rootName, key), "/currency")
	wantRedirect(t, signIn(clerk.Name, clerkKey), "/")

	if _, err := s.currency.SetCode(t.Context(), s.actor(t), "USD", 0); err != nil {
		t.Fatal(err)
	}
	wantRedirect(t, signIn(rootName, key), "/")
	wantRedirect(t, signIn(clerk.Name, clerkKey), "/")
}
