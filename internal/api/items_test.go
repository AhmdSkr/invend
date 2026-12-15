package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// itemFields are the keys every item body has.
var itemFields = []string{
	"archived_at", "category", "created_at", "currency", "description", "has_image",
	"id", "image_id", "low_stock_threshold", "name", "selling_price", "sku", "tags", "unit", "updated_at",
}

// sendJSON sends body as JSON, with ifMatch as If-Match unless it is empty.
func (f *fixture) sendJSON(method, target, secret, body, ifMatch string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("Content-Type", "application/json")
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	return f.serve(r)
}

// item stores an item through the store, with the unit pcs when it names
// none.
func (f *fixture) item(in catalog.NewItem) catalog.Item {
	f.t.Helper()
	if in.Unit == "" {
		in.Unit = "pcs"
	}
	it, err := f.items.Create(f.t.Context(), f.actor(), in)
	if err != nil {
		f.t.Fatalf("create item: %v", err)
	}
	return it
}

func (f *fixture) setCurrency(code string) catalog.CurrencySetting {
	f.t.Helper()
	setting, err := f.currency.SetCode(f.t.Context(), f.actor(), code, 0)
	if err != nil {
		f.t.Fatalf("set currency: %v", err)
	}
	return setting
}

func itemPath(id int64) string {
	return "/api/v1/items/" + itoa(id)
}

// readFieldErrors checks rec is a 422 problem and returns its errors member
// as pointer to detail.
func readFieldErrors(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	p := readProblem(t, rec, http.StatusUnprocessableEntity)
	got := map[string]string{}
	for _, e := range p.Errors {
		if e.Detail == "" {
			t.Errorf("the error on %s has no detail", e.Pointer)
		}
		got[e.Pointer] = e.Detail
	}
	return got
}

func TestGetItemShowsEveryField(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	rec := f.get(itemPath(it.ID), secret)
	body := readJSON(t, rec)
	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, itemFields) {
		t.Errorf("fields = %v, want %v", got, itemFields)
	}
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	if body["id"] != float64(it.ID) || body["sku"] != "A-1" || body["name"] != "Apple" || body["unit"] != "pcs" ||
		body["has_image"] != false {
		t.Errorf("item = %v", body)
	}
	for _, field := range []string{"description", "category", "selling_price", "currency", "archived_at"} {
		if body[field] != nil {
			t.Errorf("%s = %v, want null", field, body[field])
		}
	}
	if tags, ok := body["tags"].([]any); !ok || len(tags) != 0 {
		t.Errorf("tags = %v, want []", body["tags"])
	}
	for _, field := range []string{"created_at", "updated_at"} {
		if s, _ := body[field].(string); !utcSecond.MatchString(s) {
			t.Errorf("%s = %v, want RFC 3339 in UTC", field, body[field])
		}
	}

	f.setCurrency("USD")
	if _, err := f.items.Patch(t.Context(), f.actor(), it.ID, catalog.Patch{SellingPrice: catalog.Set("12.5")}, 1); err != nil {
		t.Fatal(err)
	}
	body = readJSON(t, f.get(itemPath(it.ID), secret))
	if body["selling_price"] != "12.50" || body["currency"] != "USD" {
		t.Errorf("selling_price = %v, currency = %v; want \"12.50\" and USD", body["selling_price"], body["currency"])
	}
}

func TestCreateItemAnswers201WithTheItem(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)

	got := readFieldErrors(t, f.sendJSON(http.MethodPost, "/api/v1/items", secret, `{"description":"x"}`, ""))
	if _, ok := got["/sku"]; !ok || len(got) != 3 || got["/name"] == "" || got["/unit"] == "" {
		t.Errorf("errors = %v, want /sku, /name and /unit", got)
	}
	got = readFieldErrors(t, f.sendJSON(http.MethodPost, "/api/v1/items", secret,
		`{"sku":"A-1","name":"Apple","unit":"pcs","selling_price":"1"}`, ""))
	if len(got) != 1 || got["/selling_price"] == "" {
		t.Errorf("a price before a currency: errors = %v, want /selling_price", got)
	}

	f.setCurrency("USD")
	rec := f.sendJSON(http.MethodPost, "/api/v1/items", secret,
		`{"sku":"A-1","name":"Apple","unit":"kg","tags":["red","fruit"],"selling_price":"3.5","description":null}`, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body %q)", rec.Code, rec.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	id := int64(body["id"].(float64))
	if got := rec.Header().Get("Location"); got != itemPath(id) {
		t.Errorf("Location = %q, want %q", got, itemPath(id))
	}
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	tags, _ := body["tags"].([]any)
	if body["unit"] != "kg" || body["description"] != nil || body["selling_price"] != "3.50" || len(tags) != 2 ||
		tags[0] != "fruit" {
		t.Errorf("item = %v", body)
	}

	rec = f.sendJSON(http.MethodPost, "/api/v1/items", secret, `{"sku":"a-1","name":"Other","unit":"pcs"}`, "")
	readProblem(t, rec, http.StatusConflict)
	readProblem(t, f.sendJSON(http.MethodPost, "/api/v1/items", secret, `{"sku":5,"name":"x"}`, ""), http.StatusBadRequest)
}

func TestCreateItemRefusesABadUnit(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)

	tests := []struct {
		name string
		body string
	}{
		{"no unit", `{"sku":"A-1","name":"Apple"}`},
		{"a null unit", `{"sku":"A-1","name":"Apple","unit":null}`},
		{"an empty unit", `{"sku":"A-1","name":"Apple","unit":""}`},
		{"a blank unit", `{"sku":"A-1","name":"Apple","unit":"  "}`},
		{"a unit of 51", `{"sku":"A-1","name":"Apple","unit":"` + strings.Repeat("a", 51) + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readFieldErrors(t, f.sendJSON(http.MethodPost, "/api/v1/items", secret, tt.body, ""))
			if len(got) != 1 || got["/unit"] == "" {
				t.Errorf("errors = %v, want one on /unit", got)
			}
		})
	}
	if items, err := f.items.ListAfter(t.Context(), catalog.Filter{}, 0, 10); err != nil || len(items) != 0 {
		t.Errorf("items = %d, %v; want none stored", len(items), err)
	}
}

func TestItemWritesNeedAReadWriteToken(t *testing.T) {
	f := newFixture(t)
	root := f.root()
	readOnly, _ := f.token(root, auth.ScopeRead)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	writes := 0
	for pattern := range newAPI(Options{}).routes {
		method, target, _ := strings.Cut(pattern, " ")
		if method == http.MethodGet || !strings.HasPrefix(target, "/api/v1/items") {
			continue
		}
		writes++
		target = strings.ReplaceAll(target, "{id}", itoa(it.ID))
		t.Run(pattern, func(t *testing.T) {
			rec := f.sendJSON(method, target, readOnly, `{"sku":"B-2","name":"Banana"}`, `"1"`)
			readProblem(t, rec, http.StatusForbidden)
		})
	}
	if writes != 6 {
		t.Errorf("checked %d write routes, want 6", writes)
	}
	if cur, err := f.items.Get(t.Context(), it.ID); err != nil || cur.Version != 1 || cur.SKU != "A-1" {
		t.Errorf("item = %+v, %v; want it unchanged", cur, err)
	}
	if items, err := f.items.ListAfter(t.Context(), catalog.Filter{}, 0, 10); err != nil || len(items) != 1 {
		t.Errorf("items = %d, %v; want only the one", len(items), err)
	}
}

func TestPatchItemChangesOnlyTheFieldsSent(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple", Description: "Red", Unit: "kg", Tags: []string{"fruit"}})

	tests := []struct {
		name  string
		body  string
		field string
		want  any
	}{
		{"an absent field is kept", `{"name":"Green apple"}`, "description", "Red"},
		{"a value sets the field", `{"unit":"box"}`, "unit", "box"},
		{"null clears the field", `{"description":null}`, "description", nil},
		{"null clears the tags", `{"tags":null}`, "tags", []any{}},
	}
	version := it.Version
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.sendJSON(http.MethodPatch, itemPath(it.ID), secret, tt.body, etag(version))
			body := readJSON(t, rec)
			version++
			if got := rec.Header().Get("ETag"); got != etag(version) {
				t.Errorf("ETag = %q, want %q", got, etag(version))
			}
			got, _ := json.Marshal(body[tt.field])
			want, _ := json.Marshal(tt.want)
			if string(got) != string(want) {
				t.Errorf("%s = %s, want %s", tt.field, got, want)
			}
		})
	}
	stored, err := f.items.Get(t.Context(), it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "Green apple" || stored.Unit != "box" || stored.SKU != "A-1" {
		t.Errorf("stored = %+v", stored)
	}
}

func TestPatchItemRefusesBadBodies(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	got := readFieldErrors(t, f.sendJSON(http.MethodPatch, itemPath(it.ID), secret, `{"sku":null}`, `"1"`))
	if len(got) != 1 || got["/sku"] == "" {
		t.Errorf("errors = %v, want one on /sku", got)
	}
	for _, body := range []string{`{"unit":null}`, `{"unit":""}`, `{"unit":"  "}`} {
		t.Run(body, func(t *testing.T) {
			got := readFieldErrors(t, f.sendJSON(http.MethodPatch, itemPath(it.ID), secret, body, `"1"`))
			if len(got) != 1 || got["/unit"] == "" {
				t.Errorf("errors = %v, want one on /unit", got)
			}
		})
	}
	for _, body := range []string{`{"id":2}`, `{"has_image":true}`, `{"sku":5}`, `{"tags":"a"}`, `{"name":"x"`} {
		t.Run(body, func(t *testing.T) {
			readProblem(t, f.sendJSON(http.MethodPatch, itemPath(it.ID), secret, body, `"1"`), http.StatusBadRequest)
		})
	}
	if cur, err := f.items.Get(t.Context(), it.ID); err != nil || cur.Version != 1 {
		t.Errorf("version = %d, %v; want 1, unchanged", cur.Version, err)
	}
}

func TestPatchItemNeedsTheOneCurrentETag(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	if _, err := f.items.Patch(t.Context(), f.actor(), it.ID, catalog.Patch{Name: catalog.Set("Pear")}, 1); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		ifMatch []string
		want    int
	}{
		{"missing", nil, http.StatusPreconditionRequired},
		{"any", []string{"*"}, http.StatusPreconditionRequired},
		{"a list", []string{`"2", "1"`}, http.StatusPreconditionRequired},
		{"two lines", []string{`"2"`, `"1"`}, http.StatusPreconditionRequired},
		{"stale", []string{`"1"`}, http.StatusPreconditionFailed},
		{"weak", []string{`W/"2"`}, http.StatusPreconditionFailed},
		{"unquoted", []string{"2"}, http.StatusPreconditionFailed},
		{"current", []string{`"2"`}, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPatch, itemPath(it.ID), strings.NewReader(`{"unit":"kg"}`))
			r.Header.Set("Authorization", "Bearer "+secret)
			r.Header.Set("Content-Type", "application/json")
			for _, v := range tt.ifMatch {
				r.Header.Add("If-Match", v)
			}
			rec := f.serve(r)
			if tt.want == http.StatusOK {
				readJSON(t, rec)
				return
			}
			readProblem(t, rec, tt.want)
		})
	}
}

func TestPatchItemAnswersTheFirstCheckThatFails(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	if _, err := f.items.Archive(t.Context(), f.actor(), it.ID); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		target  string
		body    string
		ifMatch string
		want    int
	}{
		{"no If-Match before a malformed body", itemPath(it.ID), `{"name"`, "", http.StatusPreconditionRequired},
		{"a malformed body before a missing item", itemPath(999), `{"name"`, `"1"`, http.StatusBadRequest},
		{"a missing item", itemPath(999), `{"name":"x"}`, `"1"`, http.StatusNotFound},
		{"an id that isn't one", "/api/v1/items/abc", `{"name":"x"}`, `"1"`, http.StatusNotFound},
		{"stale before archived", itemPath(it.ID), `{"name":"x"}`, `"1"`, http.StatusPreconditionFailed},
		{"archived before bad values", itemPath(it.ID), `{"sku":null}`, `"2"`, http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, f.sendJSON(http.MethodPatch, tt.target, secret, tt.body, tt.ifMatch), tt.want)
		})
	}

	other := f.item(catalog.NewItem{SKU: "B-2", Name: "Banana"})
	rec := f.sendJSON(http.MethodPatch, itemPath(other.ID), secret, `{"sku":"a-1"}`, `"1"`)
	readProblem(t, rec, http.StatusConflict)
	rec = f.sendJSON(http.MethodPatch, itemPath(other.ID), secret, `{"sku":"a-1","name":null}`, `"1"`)
	if got := readFieldErrors(t, rec); len(got) != 1 || got["/name"] == "" {
		t.Errorf("bad values before a taken SKU: errors = %v, want one on /name", got)
	}
}

func TestArchiveAndUnarchiveItem(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	path := itemPath(it.ID)

	steps := []struct {
		name     string
		action   string
		want     int
		wantETag string
	}{
		{"archive", "/archive", http.StatusNoContent, `"2"`},
		{"archive again", "/archive", http.StatusConflict, ""},
		{"unarchive", "/unarchive", http.StatusNoContent, `"3"`},
		{"unarchive again", "/unarchive", http.StatusConflict, ""},
	}
	for _, s := range steps {
		rec := f.send(http.MethodPost, path+s.action, secret, nil)
		if s.want != http.StatusNoContent {
			readProblem(t, rec, s.want)
			continue
		}
		if rec.Code != s.want || rec.Body.Len() != 0 {
			t.Fatalf("%s: status = %d, body %q; want 204 and none", s.name, rec.Code, rec.Body)
		}
		if got := rec.Header().Get("ETag"); got != s.wantETag {
			t.Errorf("%s: ETag = %q, want %q", s.name, got, s.wantETag)
		}
	}
	readProblem(t, f.send(http.MethodPost, itemPath(999)+"/archive", secret, nil), http.StatusNotFound)

	f.send(http.MethodPost, path+"/archive", secret, nil)
	body := readJSON(t, f.get(path, secret))
	if s, _ := body["archived_at"].(string); !utcSecond.MatchString(s) {
		t.Errorf("archived_at = %v, want RFC 3339 in UTC", body["archived_at"])
	}
}

func TestListItemsPagesAndFilters(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	for _, in := range []catalog.NewItem{
		{SKU: "F-1", Name: "Apple", Category: "Fruit"},
		{SKU: "F-2", Name: "Banana", Category: "Fruit"},
		{SKU: "V-1", Name: "Carrot", Category: "Veg"},
		{SKU: "F-3", Name: "Cherry", Category: "Fruit"},
		{SKU: "F-4", Name: "Date", Category: "Fruit"},
	} {
		f.item(in)
	}
	archived := f.item(catalog.NewItem{SKU: "F-5", Name: "Elderberry", Category: "Fruit"})
	if _, err := f.items.Archive(t.Context(), f.actor(), archived.ID); err != nil {
		t.Fatal(err)
	}

	skus := func(target string) (all []string, pages int) {
		t.Helper()
		for ; target != ""; pages++ {
			if pages > 6 {
				t.Fatal("the pages never end")
			}
			body := readJSON(t, f.get(target, secret))
			items, _ := body["items"].([]any)
			for _, item := range items {
				all = append(all, item.(map[string]any)["sku"].(string))
			}
			target, _ = body["next"].(string)
		}
		return all, pages
	}

	tests := []struct {
		name      string
		query     string
		want      []string
		wantPages int
	}{
		{"every active item", "limit=2", []string{"F-1", "F-2", "V-1", "F-3", "F-4"}, 3},
		{"a category, carried to the next page", "category=Fruit&limit=2", []string{"F-1", "F-2", "F-3", "F-4"}, 2},
		{"a search", "q=an&limit=1", []string{"F-2"}, 1},
		{"archived included", "archived=include&category=Fruit&limit=3", []string{"F-1", "F-2", "F-3", "F-4", "F-5"}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, pages := skus("/api/v1/items?" + tt.query)
			if !slices.Equal(got, tt.want) || pages != tt.wantPages {
				t.Errorf("skus = %v in %d pages, want %v in %d", got, pages, tt.want, tt.wantPages)
			}
		})
	}

	for _, query := range []string{
		"archived=bogus",
		"archived=",
		"archived=include&archived=include",
		"q=" + strings.Repeat("x", 201),
		"q=a&q=b",
		"limit=0",
	} {
		t.Run("refuses "+query[:min(len(query), 20)], func(t *testing.T) {
			readProblem(t, f.get("/api/v1/items?"+query, secret), http.StatusBadRequest)
		})
	}
	if got, _ := skus("/api/v1/items?q=" + strings.Repeat("x", 200)); len(got) != 0 {
		t.Errorf("a 200-character search found %v", got)
	}
}

func TestItemPathsNotInCleanFormAreNotFound(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	for _, target := range []string{
		"/api/v1/items/",
		"/api/v1/items/" + itoa(it.ID) + "/",
		"/api/v1/items/0",
		"/api/v1/items/01",
		"/api/v1/items/abc",
		"/api/v1/items/999",
	} {
		t.Run(target, func(t *testing.T) {
			rec := f.get(target, secret)
			readProblem(t, rec, http.StatusNotFound)
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Errorf("Location = %q, want none", loc)
			}
		})
	}
}

func TestGetCurrencyAnswers404UntilOneIsSet(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)

	readProblem(t, f.get("/api/v1/currency", secret), http.StatusNotFound)

	setting := f.setCurrency("KWD")
	body := readJSON(t, f.get("/api/v1/currency", secret))
	want := map[string]any{"code": "KWD", "decimals": float64(3), "symbol": setting.Symbol, "version": float64(setting.Version)}
	if !maps.Equal(body, want) {
		t.Errorf("currency = %v, want %v", body, want)
	}

	rec := f.get("/api/v1/currency", secret)
	if got := rec.Header().Get("ETag"); got != etag(setting.Version) {
		t.Errorf("ETag = %q, want %q", got, etag(setting.Version))
	}
}

func TestItemBodyShowsItsImageID(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	if body := readJSON(t, f.get(itemPath(it.ID), secret)); body["image_id"] != nil {
		t.Errorf("image_id = %v, want null", body["image_id"])
	}
	withImage, err := f.items.SetImage(t.Context(), f.actor(), it.ID, pngImage, it.Version)
	if err != nil {
		t.Fatal(err)
	}
	if body := readJSON(t, f.get(itemPath(it.ID), secret)); body["image_id"] != float64(*withImage.ImageID) {
		t.Errorf("image_id = %v, want %d", body["image_id"], *withImage.ImageID)
	}
}
