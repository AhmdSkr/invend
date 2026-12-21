package web

import (
	"bytes"
	"html/template"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
)

// postNewItem sends the new item form as a browser does, in one multipart
// body, with image as the chosen file; nil sends the empty file input a
// browser sends when none was chosen. A form that sends no unit sends pcs,
// which the form starts with.
func (s *testSite) postNewItem(t *testing.T, form url.Values, image []byte, token string) *httptest.ResponseRecorder {
	t.Helper()
	withUnit(form)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for name, values := range form {
		for _, v := range values {
			if err := mw.WriteField(name, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	filename := ""
	if image != nil {
		filename = "picture.png"
	}
	fw, err := mw.CreateFormFile("image", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(image); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, newItemPath, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

// editItem posts the edit form of item id at version with form's fields,
// the unit pcs when they send none.
func (s *testSite) editItem(t *testing.T, id, version int64, form url.Values, token string) *httptest.ResponseRecorder {
	t.Helper()
	withUnit(form)
	form.Set("version", strconv.FormatInt(version, 10))
	return s.do(t, http.MethodPost, itemEditPath(id), form, token)
}

// withUnit sets the unit of an item form that sends none to pcs, as a
// browser always sends the unit picked.
func withUnit(form url.Values) {
	if !form.Has(catalog.FieldUnit) && !form.Has("new_"+catalog.FieldUnit) {
		form.Set(catalog.FieldUnit, "pcs")
	}
}

// wantRefusedTo checks rec redirects to the page at to with the refusal
// cookie and follows it as the session token: the page says message in an
// error toast, once. It returns the page.
func (s *testSite) wantRefusedTo(t *testing.T, rec *httptest.ResponseRecorder, token, to, message string) string {
	t.Helper()
	c := refusalCookieIn(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != to || c == nil {
		t.Fatalf("got %d to %q with refusal cookie %v, want 303 to %s with one: %s",
			rec.Code, rec.Header().Get("Location"), c, to, rec.Body.String())
	}
	page := s.doWith(t, http.MethodGet, to, nil, session(token), c)
	body := page.Body.String()
	if page.Code != http.StatusOK || !inErrorToast(body, message) {
		t.Errorf("want %s saying %q in a toast, got %d: %s", to, message, page.Code, body)
	}
	if again := s.doWith(t, http.MethodGet, to, nil, session(token), c); strings.Contains(again.Body.String(), toastStack) {
		t.Error("a reload shows the refusal again")
	}
	return body
}

// inErrorToast reports whether body says message in an error toast.
func inErrorToast(body, message string) bool {
	_, toasts, ok := strings.Cut(body, toastStack)
	return ok && strings.Contains(toasts, `role="alert"`) && strings.Contains(toasts, template.HTMLEscapeString(message))
}

// itemCount is how many items are stored, archived ones included.
func (s *testSite) itemCount(t *testing.T) int {
	t.Helper()
	_, total, err := s.items.List(t.Context(), catalog.Filter{IncludeArchived: true}, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	return total
}

// historyCount is how many earlier versions of item id are kept.
func (s *testSite) historyCount(t *testing.T, id int64) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM items_history WHERE id = ?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreatingAnItem(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	clerk := s.signInClerk(t)

	t.Run("minimal", func(t *testing.T) {
		rec := s.postNewItem(t, url.Values{"sku": {"LMP"}, "name": {"Desk lamp"}, "selling_price": {""}, "tags": {""}}, nil, clerk)
		item := s.storedItem(t, 1)
		wantRedirect(t, rec, itemPath(item.ID))
		if item.SKU != "LMP" || item.Name != "Desk lamp" || len(item.Tags) != 0 || item.SellingPrice != nil || item.HasImage || item.Unit != "pcs" {
			t.Errorf("stored %+v, want only the SKU, the name and the unit pcs", item)
		}
	})
	t.Run("every field and an image", func(t *testing.T) {
		rec := s.postNewItem(t, url.Values{
			"sku": {"BLB-1"}, "name": {"Bulb"}, "description": {"Warm white.\nE27."}, "unit": {"box"}, "category": {""},
			"new_category": {"Bulbs"}, "tags": {" warm , ,led,"}, "selling_price": {"1234.5"},
		}, pngImage, clerk)
		item := s.storedItem(t, 2)
		wantRedirect(t, rec, itemPath(item.ID))
		if item.Version != 1 || s.historyCount(t, item.ID) != 0 {
			t.Errorf("item at version %d with %d history rows, want one version and no history",
				item.Version, s.historyCount(t, item.ID))
		}
		if item.Description != "Warm white.\nE27." || item.Unit != "box" || item.Category != "Bulbs" || !item.HasImage {
			t.Errorf("stored %+v, want every field and the image", item)
		}
		if !slices.Equal(item.Tags, []string{"led", "warm"}) {
			t.Errorf("tags %q, want [led warm]", item.Tags)
		}
		if item.SellingPrice == nil || *item.SellingPrice != 123450 {
			t.Errorf("price %v, want 123450", item.SellingPrice)
		}
	})
	t.Run("sent without a multipart body", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newItemPath, url.Values{"sku": {"CRD"}, "name": {"Cord"}, "unit": {"pcs"}}, clerk)
		wantRedirect(t, rec, itemPath(3))
	})
}

func TestTheNewItemFormStartsWithPcs(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "box"})

	form := s.do(t, http.MethodGet, newItemPath, nil, root).Body.String()
	if !strings.Contains(form, `<option value="pcs" selected>pcs</option>`) || !strings.Contains(form, `<option value="box">box</option>`) {
		t.Error("the new item form does not start with pcs picked beside the units in use")
	}
}

func TestTheSKUBoxOffersARandomSKUAndAScan(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "box"})

	for name, path := range map[string]string{"new": newItemPath, "edit": itemPath(item.ID) + "/edit"} {
		form := s.do(t, http.MethodGet, path, nil, root).Body.String()
		for _, want := range []string{"data-sku-generate", "data-sku-scan", `id="scan-dialog"`} {
			if !strings.Contains(form, want) {
				t.Errorf("the %s item form is missing %q", name, want)
			}
		}
	}
}

func TestANewItemWithoutAUnitIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	for _, unit := range []string{"", "  ", strings.Repeat("a", 51)} {
		t.Run(strconv.Quote(unit), func(t *testing.T) {
			rec := s.postNewItem(t, url.Values{"sku": {"LMP"}, "name": {"Desk lamp"}, "unit": {unit}}, nil, root)
			body := rec.Body.String()
			if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, `<p id="unit-error"`) {
				t.Errorf("got %d, want 422 with the unit marked: %s", rec.Code, body)
			}
		})
	}
	if n := s.itemCount(t); n != 0 {
		t.Errorf("%d items stored, want none", n)
	}
}

func TestAnImageRefusedAfterCreatingLeavesTheItem(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	tests := []struct {
		name    string
		data    []byte
		message string
	}{
		{name: "a GIF", data: gifImage, message: itemImageType},
		{name: "a file too large", data: append(bytes.Clone(pngImage), make([]byte, catalog.MaxImageBytes)...), message: itemImageTooLarge},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sku := "LMP-" + strconv.Itoa(i)
			rec := s.postNewItem(t, url.Values{"sku": {sku}, "name": {"Desk lamp"}}, tt.data, root)
			id := int64(i + 1)
			s.wantRefusedTo(t, rec, root, itemPath(id), tt.message)
			if item := s.storedItem(t, id); item.SKU != sku || item.HasImage {
				t.Errorf("stored %+v, want the item without an image", item)
			}
			if item := s.storedItem(t, id); item.Version != 1 || s.historyCount(t, id) != 0 {
				t.Errorf("stored version %d with %d history rows, want one version and no history",
					item.Version, s.historyCount(t, id))
			}
		})
	}
}

func TestARefusedNewItemComesBackWithWhatWasSent(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	rec := s.postNewItem(t, url.Values{
		"sku": {"  "}, "name": {"Desk lamp"}, "description": {"Brass."}, "unit": {"box"}, "new_category": {"Lamps"},
		"tags": {"office, " + strings.Repeat("x", 51)}, "selling_price": {"12.5.0"},
	}, pngImage, root)
	body := rec.Body.String()
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("got %d, want 422", rec.Code)
	}
	if !inErrorToast(body, itemFormRefused) {
		t.Error("no toast says the item was not saved")
	}
	for _, want := range []string{
		`action="/items/new"`, `value="Desk lamp"`, ">Brass.</textarea>", `<option value="box" selected>box</option>`,
		`<option value="Lamps" selected>Lamps</option>`, `value="office, ` + strings.Repeat("x", 51) + `"`, `value="12.5.0"`,
		`aria-describedby="sku-error"`, `<p id="sku-error"`, `<p id="tags-error"`, `<p id="price-error"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
	if strings.Contains(body, `<p id="name-error"`) {
		t.Error("a field that was not refused is marked")
	}
	if n := s.itemCount(t); n != 0 {
		t.Errorf("%d items stored, want none", n)
	}
}

// A browser can't refill a file input, so a refused new item form that had
// an image says it was not kept, and one without says nothing of it.
func TestARefusedNewItemSaysItsImageWasNotKept(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	const note = `<p id="image-error" data-image-dropped class="mt-1 text-xs text-error">The image wasn&#39;t kept; choose it again.</p>`
	const described = `aria-label="Item image" aria-describedby="image-error"`

	tests := []struct {
		name     string
		image    []byte
		wantNote bool
	}{
		{"with an image", pngImage, true},
		{"without one", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.postNewItem(t, url.Values{"sku": {""}, "name": {"Desk lamp"}}, tt.image, root)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("got %d, want 422", rec.Code)
			}
			body := rec.Body.String()
			if got := strings.Contains(body, note); got != tt.wantNote {
				t.Errorf("the form says the image was not kept = %v, want %v", got, tt.wantNote)
			}
			if got := strings.Contains(body, described); got != tt.wantNote {
				t.Errorf("the image field is described by the note = %v, want %v", got, tt.wantNote)
			}
		})
	}
}

func TestATakenSKUIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	taken := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	other := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})

	for name, send := range map[string]func() *httptest.ResponseRecorder{
		"new": func() *httptest.ResponseRecorder {
			return s.postNewItem(t, url.Values{"sku": {"lmp"}, "name": {"Floor lamp"}}, nil, root)
		},
		"edit": func() *httptest.ResponseRecorder {
			return s.editItem(t, other.ID, other.Version, url.Values{"sku": {"lmp"}, "name": {"Floor lamp"}}, root)
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := send()
			body := rec.Body.String()
			if rec.Code != http.StatusConflict || !inErrorToast(body, itemSKUTaken) {
				t.Fatalf("got %d, want 409 with a toast: %s", rec.Code, body)
			}
			if !strings.Contains(body, `<p id="sku-error" class="text-xs text-error">`+template.HTMLEscapeString(itemSKUTakenField)+`</p>`) ||
				!strings.Contains(body, `value="lmp"`) || !strings.Contains(body, `value="Floor lamp"`) {
				t.Error("the form does not come back with what was sent and the SKU marked")
			}
		})
	}
	if got := s.storedItem(t, other.ID); got.Version != other.Version || s.itemCount(t) != 2 || s.storedItem(t, taken.ID).Name != "Desk lamp" {
		t.Error("a refused form changed something")
	}
}

func TestEditingAnItem(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	clerk := s.signInClerk(t)
	item := s.addItem(t, catalog.NewItem{
		SKU: "LMP", Name: "Desk lamp", Description: "Brass.", Unit: "piece", Category: "Lamps",
		Tags: []string{"office", "warm"}, SellingPrice: new("1234.5"),
	})

	form := s.do(t, http.MethodGet, itemEditPath(item.ID), nil, clerk)
	body := form.Body.String()
	if form.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", itemEditPath(item.ID), form.Code)
	}
	for _, want := range []string{
		`action="` + itemEditPath(item.ID) + `"`, `name="version" value="1"`, `value="Desk lamp"`, ">Brass.</textarea>",
		`<option value="piece" selected>piece</option>`, `<option value="Lamps" selected>Lamps</option>`,
		`value="office, warm"`, `value="1234.50"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the edit form is missing %q", want)
		}
	}

	wantRedirect(t, s.editItem(t, item.ID, 1, url.Values{
		"sku": {"LMP-2"}, "name": {"Brass lamp"}, "description": {" "}, "unit": {"piece"}, "category": {"Lamps"},
		"new_category": {"Desk lamps"}, "tags": {""}, "selling_price": {""},
	}, clerk), itemPath(item.ID))
	got := s.storedItem(t, item.ID)
	if got.SKU != "LMP-2" || got.Name != "Brass lamp" || got.Description != "" || got.Unit != "piece" || got.Category != "Desk lamps" ||
		len(got.Tags) != 0 || got.SellingPrice != nil || got.Version != 2 {
		t.Errorf("after the edit: %+v, want the SKU, name and category set, the unit kept and the rest cleared", got)
	}

	wantRedirect(t, s.editItem(t, item.ID, 2, url.Values{
		"sku": {"LMP-2"}, "name": {"Brass lamp"}, "unit": {"box"}, "tags": {"desk,office"}, "selling_price": {"7"},
	}, clerk), itemPath(item.ID))
	got = s.storedItem(t, item.ID)
	if got.Unit != "box" || !slices.Equal(got.Tags, []string{"desk", "office"}) || got.SellingPrice == nil || *got.SellingPrice != 700 {
		t.Errorf("after the second edit: %+v, want the unit, tags and a price of 700", got)
	}

	t.Run("an item that does not exist", func(t *testing.T) {
		wantNotFound(t, s.do(t, http.MethodGet, "/items/999/edit", nil, clerk))
		wantNotFound(t, s.editItem(t, 999, 1, url.Values{"sku": {"X"}, "name": {"X"}}, clerk))
	})
	t.Run("a version no page sent", func(t *testing.T) {
		if rec := s.editItem(t, item.ID, 0, url.Values{"sku": {"X"}, "name": {"X"}}, clerk); rec.Code != http.StatusBadRequest {
			t.Errorf("got %d, want 400", rec.Code)
		}
	})
}

func TestARefusedEditComesBackWithWhatWasSent(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})

	rec := s.editItem(t, item.ID, item.Version, url.Values{"sku": {"LMP"}, "name": {""}, "description": {"Brass."}, "unit": {""}, "selling_price": {"-1"}}, root)
	body := rec.Body.String()
	if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, itemFormRefused) {
		t.Fatalf("got %d, want 422 with a toast: %s", rec.Code, body)
	}
	for _, want := range []string{
		`name="version" value="1"`, `href="/items/1"`, ">Desk lamp</a>", ">Brass.</textarea>", `value="-1"`, `<p id="name-error"`, `<p id="unit-error"`, `<p id="price-error"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
	if got := s.storedItem(t, item.ID); got.Version != item.Version {
		t.Error("a refused edit changed the item")
	}
}

func TestAnArchivedItemCannotBeEdited(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	archived, err := s.items.Archive(t.Context(), s.actor(t), item.ID)
	if err != nil {
		t.Fatal(err)
	}

	s.wantRefusedTo(t, s.do(t, http.MethodGet, itemEditPath(item.ID), nil, root), root, itemPath(item.ID), itemArchivedEdit)
	s.wantRefusedTo(t, s.editItem(t, item.ID, archived.Version, url.Values{"sku": {"LMP"}, "name": {"Mine"}}, root),
		root, itemPath(item.ID), itemArchivedEdit)
	if got := s.storedItem(t, item.ID); got.Version != archived.Version || got.Name != "Desk lamp" {
		t.Error("an archived item was edited")
	}
}

func TestAStaleEditShowsTheCurrentValues(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	// Someone else renames it after this form was read at item.Version.
	now, err := s.items.Patch(t.Context(), s.actor(t), item.ID, catalog.Patch{Name: catalog.Set("Brass lamp")}, item.Version)
	if err != nil {
		t.Fatal(err)
	}

	rec := s.editItem(t, item.ID, item.Version, url.Values{"sku": {"LMP"}, "name": {"Mine"}}, root)
	body := s.wantRefusedTo(t, rec, root, itemEditPath(item.ID), itemStale)
	if !strings.Contains(body, `value="Brass lamp"`) || !strings.Contains(body, `name="version" value="`+strconv.FormatInt(now.Version, 10)+`"`) {
		t.Error("the form does not show the item as it is now")
	}
	if strings.Contains(body, "Mine") {
		t.Error("the form keeps what the stale edit sent")
	}
	if got := s.storedItem(t, item.ID); got.Name != "Brass lamp" || got.Version != now.Version {
		t.Error("a stale edit changed the item")
	}
}

// The price is joined to the currency's code, with an example written in
// that currency's decimals.
func TestThePriceShowsTheCurrencyCodeAndAnExample(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		currency currency.Currency
		want     []string
	}{
		{"two decimals", currency.Currency{Code: "USD", Exponent: 2}, []string{
			`<span class="label font-mono">USD</span>`, `placeholder="12.50"`, "In USD, e.g. 12.50.",
		}},
		{"no decimals", currency.Currency{Code: "JPY", Exponent: 0}, []string{
			`<span class="label font-mono">JPY</span>`, `placeholder="1250"`, "In JPY, e.g. 1250.",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := itemFormPage{
				viewer: viewer{Username: "clerk"},
				prices: prices{setting: &catalog.CurrencySetting{Currency: tt.currency, Symbol: "¤"}},
			}
			body := renderPage(t, p).Body.String()
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("the form is missing %q", want)
				}
			}
			if strings.Contains(body, `class="label font-mono">¤`) {
				t.Error("the price shows the symbol, not the code")
			}
		})
	}
}

// The first refused field takes the focus, in the order the form shows
// them; a fresh new form focuses the name and a fresh edit form nothing.
func TestTheFirstRefusedFieldTakesTheFocus(t *testing.T) {
	t.Parallel()
	autofocused := regexp.MustCompile(`<(?:input|select|textarea) [^>]*\bid="([a-z_]+)"[^>]*\bautofocus\b`)
	usd := prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}}
	tests := []struct {
		name    string
		itemID  int64
		reasons map[string]string
		want    []string
	}{
		{"fresh new form", 0, nil, []string{"name"}},
		{"fresh edit form", 4, nil, nil},
		{"sku refused", 0, map[string]string{catalog.FieldSKU: "taken"}, []string{"sku"}},
		{"unit and price refused", 4, map[string]string{catalog.FieldSellingPrice: "bad", catalog.FieldUnit: "bad"}, []string{"unit"}},
		{"description and tags refused", 0, map[string]string{catalog.FieldDescription: "long", catalog.FieldTags: "bad"}, []string{"tags"}},
		{"price refused", 0, map[string]string{catalog.FieldSellingPrice: "bad"}, []string{"selling_price"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := itemFormPage{viewer: viewer{Username: "clerk"}, prices: usd, ItemID: tt.itemID, Reasons: tt.reasons}
			var got []string
			for _, m := range autofocused.FindAllStringSubmatch(renderPage(t, p).Body.String(), -1) {
				got = append(got, m[1])
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("autofocus on %q, want %q", got, tt.want)
			}
		})
	}
}

func TestThePriceIsDisabledBeforeACurrency(t *testing.T) {
	t.Parallel()
	s, key := siteWithoutCurrency(t)
	root := s.signIn(t, rootName, key)
	clerk := s.signInClerk(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	const disabled = `name="selling_price" inputmode="decimal" disabled`
	const link = `<a href="/currency" class="link">Set the currency</a>`

	for _, target := range []string{newItemPath, itemEditPath(item.ID)} {
		t.Run(target, func(t *testing.T) {
			if body := s.do(t, http.MethodGet, target, nil, root).Body.String(); !strings.Contains(body, disabled) || !strings.Contains(body, link) {
				t.Error("root is not shown the price disabled with the way to set the currency")
			}
			body := s.do(t, http.MethodGet, target, nil, clerk).Body.String()
			if !strings.Contains(body, disabled) || !strings.Contains(body, "Root hasn't set the currency yet") || strings.Contains(body, link) {
				t.Error("a user who is not root is not shown the price disabled, without the link")
			}
		})
	}
	t.Run("an edit leaves the price unsent", func(t *testing.T) {
		wantRedirect(t, s.editItem(t, item.ID, item.Version, url.Values{"sku": {"LMP"}, "name": {"Brass lamp"}}, clerk), itemPath(item.ID))
	})
}

func TestTheNewBoxWinsOverThePickedValue(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "piece", Category: "Lamps"})

	form := s.do(t, http.MethodGet, newItemPath, nil, root).Body.String()
	for _, want := range []string{`<option value="piece">piece</option>`, `<option value="Lamps">Lamps</option>`, `<option value="">No category</option>`} {
		if !strings.Contains(form, want) {
			t.Errorf("the pickers do not offer %q", want)
		}
	}
	if strings.Contains(form, "No unit") {
		t.Error("the unit picker offers no unit")
	}

	rec := s.postNewItem(t, url.Values{
		"sku": {"BLB"}, "name": {"Bulb"}, "unit": {"piece"}, "new_unit": {" crate "}, "category": {"Lamps"}, "new_category": {"  "},
	}, nil, root)
	wantRedirect(t, rec, itemPath(2))
	if got := s.storedItem(t, 2); got.Unit != "crate" || got.Category != "Lamps" {
		t.Errorf("unit %q and category %q, want the typed crate and the picked Lamps", got.Unit, got.Category)
	}
}

func TestSplitTags(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		line string
		want []string
	}{
		{name: "empty", line: "", want: []string{}},
		{name: "only commas and space", line: " , ,", want: []string{}},
		{name: "one", line: "warm", want: []string{"warm"}},
		{name: "trimmed and empties dropped", line: " warm , ,led,", want: []string{"warm", "led"}},
		{name: "spaces inside a tag kept", line: "warm white, led", want: []string{"warm white", "led"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := splitTags(tt.line)
			if got == nil || !slices.Equal(got, tt.want) {
				t.Errorf("splitTags(%q) = %q, want %q", tt.line, got, tt.want)
			}
		})
	}
}

func TestAnItemFormTooLargeToReadComesBackEmpty(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})

	body := s.wantRefusedTo(t, s.postNewItem(t, url.Values{"sku": {"BLB"}, "name": {"Bulb"}}, make([]byte, maxBodyBytes+1), root),
		root, newItemPath, itemFormTooLarge)
	if strings.Contains(body, `value="Bulb"`) {
		t.Error("the new form keeps what could not be read")
	}
	if n := s.itemCount(t); n != 1 {
		t.Errorf("%d items stored, want only the first", n)
	}

	big := url.Values{"sku": {"LMP"}, "name": {strings.Repeat("x", maxBodyBytes)}}
	s.wantRefusedTo(t, s.editItem(t, item.ID, item.Version, big, root), root, itemEditPath(item.ID), itemFormTooLarge)
	if got := s.storedItem(t, item.ID); got.Version != item.Version {
		t.Error("an edit too large to read changed the item")
	}
}

func TestTheFormsSuggestTheTagsInUse(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Tags: []string{"office", "Warm"}})
	const want = `<datalist id="tag-suggestions"><option value="office"></option><option value="Warm"></option></datalist>`
	for _, target := range []string{newItemPath, itemEditPath(item.ID)} {
		t.Run(target, func(t *testing.T) {
			if body := s.do(t, http.MethodGet, target, nil, root).Body.String(); !strings.Contains(body, want) {
				t.Error("the form does not suggest the tags in use")
			}
		})
	}
}
