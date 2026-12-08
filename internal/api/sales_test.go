package api

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// saleFields are the keys every sale body has.
var saleFields = []string{
	"client", "created_at", "id", "lines", "made_by", "note", "reference",
	"total", "updated_at", "version", "voided_at", "voided_by",
}

// postSale sends body to create a sale with key as its Idempotency-Key
// unless key is empty.
func (f *fixture) postSale(secret, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/sales", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return f.serve(r)
}

// oneSaleLine is a sale of one line.
func oneSaleLine(item catalog.Item, quantity int, price string) string {
	return fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":%d,"unit_price":%q}]}`, item.ID, quantity, price)
}

// sell stores a sale of one line straight through the store.
func (s shop) sell(item catalog.Item, quantity int64, price string) ledger.Sale {
	s.t.Helper()
	sale, _, err := s.sales.Create(s.t.Context(), s.actor(), "", ledger.NewSale{
		Lines: []ledger.NewSaleLine{{ItemID: item.ID, Quantity: quantity, UnitPrice: price}},
	})
	if err != nil {
		s.t.Fatalf("create sale: %v", err)
	}
	return sale
}

func salePath(id int64) string {
	return "/api/v1/sales/" + itoa(id)
}

// withoutRefunds drops the refunds a read of a sale adds to the body, which
// the answer of a write does not carry, so the two can be compared.
func withoutRefunds(body map[string]any) map[string]any {
	delete(body, "refunds")
	return body
}

// costKeys returns every key in v, at any depth, that speaks of a cost.
func costKeys(v any) []string {
	found := []string{}
	switch v := v.(type) {
	case map[string]any:
		for key, child := range v {
			if strings.Contains(key, "cost") {
				found = append(found, key)
			}
			found = append(found, costKeys(child)...)
		}
	case []any:
		for _, child := range v {
			found = append(found, costKeys(child)...)
		}
	}
	return found
}

func TestSaleRoutesNeedAToken(t *testing.T) {
	s := newShop(t)
	readOnly, _ := s.token(s.root(), auth.ScopeRead)
	s.buy(s.a, 10, "1.00")
	sale := s.sell(s.a, 1, "2.00")

	for _, route := range []string{
		"GET /api/v1/sales",
		"POST /api/v1/sales",
		"GET " + salePath(sale.ID),
		"PUT " + salePath(sale.ID),
		"POST " + salePath(sale.ID) + "/void",
		"POST " + salePath(sale.ID) + "/restore",
	} {
		method, target, _ := strings.Cut(route, " ")
		t.Run("no token "+route, func(t *testing.T) {
			r := httptest.NewRequest(method, target, strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			readProblem(t, s.serve(r), http.StatusUnauthorized)
		})
	}

	t.Run("a read token cannot write", func(t *testing.T) {
		rec := s.postSale(readOnly, oneSaleLine(s.a, 1, "2.00"), "")
		readProblem(t, rec, http.StatusForbidden)
		if got := rec.Header().Get("WWW-Authenticate"); !strings.Contains(got, "insufficient_scope") {
			t.Errorf("WWW-Authenticate = %q, want insufficient_scope", got)
		}
		if _, err := s.sales.Get(t.Context(), sale.ID+1); err == nil {
			t.Error("a sale was stored")
		}
		for _, rec := range []*httptest.ResponseRecorder{
			s.sendJSON(http.MethodPut, salePath(sale.ID), readOnly, oneSaleLine(s.a, 2, "2.00"), `"1"`),
			s.sendJSON(http.MethodPost, salePath(sale.ID)+"/void", readOnly, "", `"1"`),
			s.sendJSON(http.MethodPost, salePath(sale.ID)+"/restore", readOnly, "", `"1"`),
		} {
			readProblem(t, rec, http.StatusForbidden)
		}
		if got, err := s.sales.Get(t.Context(), sale.ID); err != nil || got.Version != 1 {
			t.Errorf("sale = version %d (%v), want it unchanged", got.Version, err)
		}
	})
	t.Run("a read token reads", func(t *testing.T) {
		for _, target := range []string{"/api/v1/sales", salePath(sale.ID)} {
			if rec := s.get(target, readOnly); rec.Code != http.StatusOK {
				t.Errorf("GET %s = %d, want 200", target, rec.Code)
			}
		}
	})
	t.Run("no route patches, removes or posts to a sale", func(t *testing.T) {
		for _, method := range []string{http.MethodPatch, http.MethodDelete, http.MethodPost} {
			rec := s.sendJSON(method, salePath(sale.ID), s.secret, `{}`, `"1"`)
			readProblem(t, rec, http.StatusMethodNotAllowed)
		}
	})
}

func TestCreateSaleNoteHoldsLineBreaksAndTabsButNoOtherControlCharacter(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	send := func(note string) *httptest.ResponseRecorder {
		return s.postSale(s.secret, fmt.Sprintf(`{"note":"%s","lines":[{"item_id":%d,"quantity":1,"unit_price":"12.00"}]}`, note, s.a.ID), "")
	}

	rec := send(`line one\r\nline two\tend`)
	if got := readCreated(t, rec)["note"]; got != "line one\nline two\tend" {
		t.Errorf("note = %q, want %q", got, "line one\nline two\tend")
	}
	for _, bad := range []string{`a\u0007b`, `a\u0000b`, `a\u000bb`} {
		got := readFieldErrors(t, send(bad))
		if _, ok := got["/note"]; !ok || len(got) != 1 {
			t.Errorf("note %s: errors = %v, want one at /note", bad, got)
		}
	}
}

func TestCreateSaleAnswers201WithTheSale(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	s.buy(s.b, 5, "1.00")

	rec := s.postSale(s.secret, fmt.Sprintf(
		`{"client":"  Ann  ","note":"","lines":[{"item_id":%d,"quantity":3,"unit_price":"12.00"},{"item_id":%d,"quantity":4,"unit_price":"0.5"}]}`,
		s.a.ID, s.b.ID), "")
	body := readCreated(t, rec)

	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, saleFields) {
		t.Errorf("fields = %v, want %v", got, saleFields)
	}
	if got := costKeys(body); len(got) != 0 {
		t.Errorf("the sale shows %v, want no cost", got)
	}
	id := int64(body["id"].(float64))
	if got := rec.Header().Get("Location"); got != salePath(id) {
		t.Errorf("Location = %q, want %q", got, salePath(id))
	}
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
		t.Errorf("Idempotent-Replayed = %q, want none", got)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	wantLines := []any{
		map[string]any{"line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 3.0, "refunded": 0.0, "unit_price": "12.00", "line_total": "36.00"},
		map[string]any{"line_no": 2.0, "item_id": float64(s.b.ID), "quantity": 4.0, "refunded": 0.0, "unit_price": "0.50", "line_total": "2.00"},
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 2 || fmt.Sprint(lines) != fmt.Sprint(wantLines) {
		t.Errorf("lines = %v, want %v", lines, wantLines)
	}
	if body["client"] != "Ann" || body["note"] != nil || body["reference"] != nil ||
		body["total"] != "38.00" || body["voided_at"] != nil || body["version"] != 1.0 ||
		body["made_by"] != float64(s.root().ID) {
		t.Errorf("sale = %v", body)
	}
	for _, field := range []string{"created_at", "updated_at"} {
		if got, _ := body[field].(string); !utcSecond.MatchString(got) {
			t.Errorf("%s = %q, want an RFC 3339 UTC time", field, body[field])
		}
	}

	read := withoutRefunds(readJSON(t, s.get(salePath(id), s.secret)))
	if fmt.Sprint(read) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the create answered, %v", read, body)
	}
	stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret))
	if stock["quantity"] != 2.0 || stock["value"] != "20.00" {
		t.Errorf("stock = %v, want 2 left at their cost", stock)
	}
}

func TestCreateSaleRefusesBadBodies(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	good := oneSaleLine(s.a, 1, "1.00")

	tests := []struct {
		name        string
		contentType string
		body        string
		want        int
	}{
		{"not JSON content", "text/plain", good, http.StatusUnsupportedMediaType},
		{"no content type", "", good, http.StatusUnsupportedMediaType},
		{"too large", "application/json", `{"note":"` + strings.Repeat("x", 1<<20) + `"}`, http.StatusRequestEntityTooLarge},
		{"malformed", "application/json", `{"lines":`, http.StatusBadRequest},
		{"empty", "application/json", ``, http.StatusBadRequest},
		{"null", "application/json", `null`, http.StatusBadRequest},
		{"an array", "application/json", `[]`, http.StatusBadRequest},
		{"two values", "application/json", good + good, http.StatusBadRequest},
		{"an unknown field", "application/json", `{"lines":[],"total":"1.00"}`, http.StatusBadRequest},
		{"a cost", "application/json", `{"lines":[{"item_id":1,"quantity":1,"unit_price":"1","unit_cost":"1"}]}`, http.StatusBadRequest},
		{"an unknown line field", "application/json", `{"lines":[{"item_id":1,"quantity":1,"unit_price":"1","note":"x"}]}`, http.StatusBadRequest},
		{"a quantity as a string", "application/json", `{"lines":[{"item_id":1,"quantity":"1","unit_price":"1"}]}`, http.StatusBadRequest},
		{"a fractional quantity", "application/json", `{"lines":[{"item_id":1,"quantity":1.5,"unit_price":"1"}]}`, http.StatusBadRequest},
		{"a fractional item", "application/json", `{"lines":[{"item_id":1.5,"quantity":1,"unit_price":"1"}]}`, http.StatusBadRequest},
		{"a price as a number", "application/json", `{"lines":[{"item_id":1,"quantity":1,"unit_price":1}]}`, http.StatusBadRequest},
		{"lines as an object", "application/json", `{"lines":{}}`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/sales", strings.NewReader(tt.body))
			r.Header.Set("Authorization", "Bearer "+s.secret)
			if tt.contentType != "" {
				r.Header.Set("Content-Type", tt.contentType)
			}
			readProblem(t, s.serve(r), tt.want)
		})
	}
	if _, err := s.sales.Get(t.Context(), 1); err == nil {
		t.Error("a refused request stored a sale")
	}
}

func TestCreateSaleReportsEveryBadField(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	archived := s.item(catalog.NewItem{SKU: "Z-9", Name: "Old"})
	if _, err := s.items.Archive(t.Context(), s.actor(), archived.ID); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 201)

	tests := []struct {
		name string
		body string
		want []string
	}{
		{"no lines", `{"lines":[]}`, []string{"/lines"}},
		{"no lines at all", `{}`, []string{"/lines"}},
		{"a bad price", oneSaleLine(s.a, 1, "ten"), []string{"/lines/0/unit_price"}},
		{"a missing price", fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":1}]}`, s.a.ID), []string{"/lines/0/unit_price"}},
		{"too many decimals", oneSaleLine(s.a, 1, "1.005"), []string{"/lines/0/unit_price"}},
		{"a negative price", oneSaleLine(s.a, 1, "-1"), []string{"/lines/0/unit_price"}},
		{"a price of 0", oneSaleLine(s.a, 1, "0"), []string{"/lines/0/unit_price"}},
		{"a price over its limit", oneSaleLine(s.a, 1, "10000000000.01"), []string{"/lines/0/unit_price"}},
		{"a quantity of zero", oneSaleLine(s.a, 0, "1"), []string{"/lines/0/quantity"}},
		{"a quantity over its limit", oneSaleLine(s.a, 1000000001, "1"), []string{"/lines/0/quantity"}},
		{"a line over its limit", oneSaleLine(s.a, 2, "6000000000.00"), []string{"/lines/0"}},
		{"an unknown item", `{"lines":[{"item_id":99,"quantity":1,"unit_price":"1"}]}`, []string{"/lines/0/item_id"}},
		{"no item", `{"lines":[{"quantity":1,"unit_price":"1"}]}`, []string{"/lines/0/item_id"}},
		{
			"an item twice",
			fmt.Sprintf(`{"lines":[{"item_id":%[1]d,"quantity":1,"unit_price":"1"},{"item_id":%[1]d,"quantity":1,"unit_price":"1"}]}`, s.a.ID),
			[]string{"/lines/1/item_id"},
		},
		{"a long client", fmt.Sprintf(`{"client":%q,"lines":[{"item_id":%d,"quantity":1,"unit_price":"1"}]}`, long, s.a.ID), []string{"/client"}},
		{
			"a bad reference and note",
			fmt.Sprintf(`{"reference":%q,"note":"a\u0007","lines":[{"item_id":%d,"quantity":1,"unit_price":"1"}]}`, long, s.a.ID),
			[]string{"/reference", "/note"},
		},
		{
			"every bad line together",
			fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":0,"unit_price":"x"},{"item_id":99,"quantity":1,"unit_price":"1"}]}`, s.a.ID),
			[]string{"/lines/0/quantity", "/lines/0/unit_price", "/lines/1/item_id"},
		},
		{
			"a bad value beside an archived item",
			fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":1,"unit_price":"1"},{"item_id":%d,"quantity":0,"unit_price":"1"}]}`, archived.ID, s.a.ID),
			[]string{"/lines/0/item_id", "/lines/0/quantity", "/lines/1/quantity"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readFieldErrors(t, s.postSale(s.secret, tt.body, ""))
			for _, pointer := range tt.want {
				if _, ok := got[pointer]; !ok {
					t.Errorf("errors = %v, want one at %s", got, pointer)
				}
			}
			if len(got) != len(tt.want) {
				t.Errorf("errors = %v, want exactly %v", got, tt.want)
			}
		})
	}
	if _, err := s.sales.Get(t.Context(), 1); err == nil {
		t.Error("a refused request stored a sale")
	}
}

func TestCreateSaleBeforeACurrencyIsSetIsRefusedOnTheFirstPrice(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	a := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	got := readFieldErrors(t, f.postSale(secret, oneSaleLine(a, 1, "1.00"), ""))
	reason := got["/lines/0/unit_price"]
	if len(got) != 1 || !strings.Contains(reason, "price") || strings.Contains(reason, "cost") {
		t.Errorf("errors = %v, want one at /lines/0/unit_price that speaks of a price", got)
	}
}

func TestCreateSaleRefusesArchivedItemsAndLinesOverTheirStock(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 2, "1.00")
	s.buy(s.b, 5, "1.00")
	box := s.item(catalog.NewItem{SKU: "C-3", Name: "Cherry", Unit: "box"})
	s.buy(box, 1, "1.00")
	old := s.item(catalog.NewItem{SKU: "Z-9", Name: "Old"})
	s.buy(old, 4, "1.00")
	if _, err := s.items.Archive(t.Context(), s.actor(), old.ID); err != nil {
		t.Fatal(err)
	}
	archivedReason := fmt.Sprintf("Item %d (Z-9) is archived; unarchive it first.", old.ID)

	tests := []struct {
		name string
		body string
		want []string
	}{
		{"an archived item", oneSaleLine(old, 1, "1"), []string{"/lines/0/item_id: " + archivedReason}},
		{"more than is in stock", oneSaleLine(s.a, 3, "1"), []string{"/lines/0/quantity: Only 2 pcs in stock"}},
		{"an archived item over its stock", oneSaleLine(old, 5, "1"), []string{
			"/lines/0/item_id: " + archivedReason,
			"/lines/0/quantity: Only 4 pcs in stock",
		}},
		{
			"every line that refuses the sale",
			fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":3,"unit_price":"1"},{"item_id":%d,"quantity":1,"unit_price":"1"},`+
				`{"item_id":%d,"quantity":2,"unit_price":"1"},{"item_id":%d,"quantity":1,"unit_price":"1"}]}`,
				s.a.ID, s.b.ID, box.ID, old.ID),
			[]string{
				"/lines/0/quantity: Only 2 pcs in stock",
				"/lines/2/quantity: Only 1 box in stock",
				"/lines/3/item_id: " + archivedReason,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readLineErrors(t, s.postSale(s.secret, tt.body, ""), "Some lines can't be sold; errors says which and why.")
			if !slices.Equal(got, tt.want) {
				t.Errorf("errors = %q, want %q", got, tt.want)
			}
		})
	}
	// The sale with a line over its stock took nothing out of stock.
	if stock := readJSON(t, s.get(itemPath(s.b.ID)+"/stock", s.secret)); stock["quantity"] != 5.0 {
		t.Errorf("stock = %v, want 5 units, none sold", stock)
	}
}

func TestCreateSaleWithABadFieldAlsoReportsLinesOverTheirStock(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 2, "1.00")
	s.buy(s.b, 5, "1.00")

	tests := []struct {
		name string
		body string
		want []string
	}{
		{
			"a line over its stock and a line with no price",
			fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":3,"unit_price":"1"},{"item_id":%d,"quantity":1}]}`, s.a.ID, s.b.ID),
			[]string{
				"/lines/1/unit_price: ",
				"/lines/0/quantity: Only 2 pcs in stock",
			},
		},
		{
			"a line with a bad quantity is not checked",
			fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":3,"unit_price":"1"},{"item_id":%d,"quantity":0,"unit_price":"1"}]}`, s.a.ID, s.b.ID),
			[]string{
				"/lines/1/quantity: ",
				"/lines/0/quantity: Only 2 pcs in stock",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := readProblem(t, s.postSale(s.secret, tt.body, ""), http.StatusUnprocessableEntity)
			if len(p.Errors) != len(tt.want) {
				t.Fatalf("errors = %+v, want %d entries like %q", p.Errors, len(tt.want), tt.want)
			}
			for i, want := range tt.want {
				pointer, reason, _ := strings.Cut(want, ": ")
				if p.Errors[i].Pointer != pointer || !strings.HasPrefix(p.Errors[i].Detail, reason) {
					t.Errorf("error %d = %s: %s, want %s starting %q", i, p.Errors[i].Pointer, p.Errors[i].Detail, pointer, reason)
				}
			}
		})
	}
	if _, err := s.sales.Get(t.Context(), 1); err == nil {
		t.Error("a refused request stored a sale")
	}
}

func TestCreateSaleRepliesToARepeatedIdempotencyKey(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "1.00")
	body := oneSaleLine(s.a, 2, "5.00")

	first := s.postSale(s.secret, body, "key-1")
	created := readCreated(t, first)
	if got := first.Header().Get("Idempotent-Replayed"); got != "" {
		t.Errorf("Idempotent-Replayed = %q on the first, want none", got)
	}

	again := s.postSale(s.secret, body, "key-1")
	replayed := readCreated(t, again)
	if got := again.Header().Get("Idempotent-Replayed"); got != "true" {
		t.Errorf("Idempotent-Replayed = %q, want true", got)
	}
	if fmt.Sprint(replayed) != fmt.Sprint(created) {
		t.Errorf("replay = %v, want %v", replayed, created)
	}
	for _, header := range []string{"Location", "ETag"} {
		if got, want := again.Header().Get(header), first.Header().Get(header); got != want || got == "" {
			t.Errorf("replay %s = %q, want %q", header, got, want)
		}
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 8.0 {
		t.Errorf("stock = %v, want 8 units, sold once", stock)
	}
	if rows := readJSON(t, s.get("/api/v1/sales", s.secret))["items"].([]any); len(rows) != 1 {
		t.Errorf("%d sales, want 1", len(rows))
	}

	t.Run("the same key for another request", func(t *testing.T) {
		readProblem(t, s.postSale(s.secret, oneSaleLine(s.a, 3, "5.00"), "key-1"), http.StatusUnprocessableEntity)
	})
	t.Run("a refused request keeps no key", func(t *testing.T) {
		readFieldErrors(t, s.postSale(s.secret, oneSaleLine(s.a, 0, "5.00"), "key-2"))
		rec := s.postSale(s.secret, oneSaleLine(s.a, 1, "5.00"), "key-2")
		readCreated(t, rec)
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
	})
	t.Run("another user may use the same key", func(t *testing.T) {
		ann, _ := s.token(s.user("ann"), auth.ScopeReadWrite)
		rec := s.postSale(ann, body, "key-1")
		readCreated(t, rec)
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
	})
}

func TestCreateSaleRefusesABadIdempotencyKey(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "1.00")
	body := oneSaleLine(s.a, 1, "1.00")

	tests := []struct {
		name string
		keys []string
	}{
		{"an empty key", []string{""}},
		{"a space", []string{"a b"}},
		{"a non-ASCII character", []string{"clé"}},
		{"a key of 65 characters", []string{strings.Repeat("k", 65)}},
		{"two keys", []string{"one", "two"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/sales", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+s.secret)
			r.Header.Set("Content-Type", "application/json")
			r.Header["Idempotency-Key"] = tt.keys
			readProblem(t, s.serve(r), http.StatusBadRequest)
		})
	}

	t.Run("a key of 64 characters", func(t *testing.T) {
		readCreated(t, s.postSale(s.secret, body, strings.Repeat("k", 64)))
	})
	t.Run("the body is checked before the key", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/sales", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+s.secret)
		r.Header.Set("Content-Type", "text/plain")
		r.Header.Set("Idempotency-Key", "a b")
		readProblem(t, s.serve(r), http.StatusUnsupportedMediaType)
	})
	t.Run("a bad key is checked before the values", func(t *testing.T) {
		readProblem(t, s.postSale(s.secret, oneSaleLine(s.a, 0, "x"), "a b"), http.StatusBadRequest)
	})
}

func TestGetSaleShowsEveryField(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	s.buy(s.b, 5, "1.00")
	full := readCreated(t, s.postSale(s.secret, fmt.Sprintf(
		`{"client":"Ann","reference":"R-7","note":"Rush","lines":[{"item_id":%d,"quantity":2,"unit_price":"1.25"}]}`, s.a.ID), ""))
	bare := s.sell(s.b, 1, "0.01")

	rec := s.get(salePath(int64(full["id"].(float64))), s.secret)
	body := readJSON(t, rec)
	if body["client"] != "Ann" || body["reference"] != "R-7" || body["note"] != "Rush" || body["total"] != "2.50" {
		t.Errorf("sale = %v", body)
	}
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	if got := costKeys(body); len(got) != 0 {
		t.Errorf("the sale shows %v, want no cost", got)
	}

	body = readJSON(t, s.get(salePath(bare.ID), s.secret))
	if body["client"] != nil || body["reference"] != nil || body["note"] != nil || body["total"] != "0.01" {
		t.Errorf("bare sale = %v, want null text", body)
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["line_total"] != "0.01" {
		t.Errorf("lines = %v, want one totalling 0.01", lines)
	}
}

func TestGetSaleAnswers404ForAnythingUnknown(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 1, "1.00")
	s.sell(s.a, 1, "1.00")

	for _, target := range []string{
		"/api/v1/sales/99",
		"/api/v1/sales/0",
		"/api/v1/sales/01",
		"/api/v1/sales/abc",
		"/api/v1/sales/1/",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		})
	}
}

func TestListSalesPagesNewestFirstThroughEverySale(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "1.00")
	var ids []int64
	for range 5 {
		ids = append(ids, s.sell(s.a, 1, "2.00").ID)
	}
	slices.Reverse(ids)

	target := "/api/v1/sales?limit=2"
	var got []int64
	pages := 0
	for target != "" {
		if pages++; pages > 10 {
			t.Fatal("the pages never end")
		}
		body := readJSON(t, s.get(target, s.secret))
		for _, row := range body["items"].([]any) {
			got = append(got, int64(row.(map[string]any)["id"].(float64)))
		}
		target, _ = body["next"].(string)
	}
	if !slices.Equal(got, ids) || pages != 3 {
		t.Errorf("ids = %v in %d pages, want %v in 3", got, pages, ids)
	}

	row := readJSON(t, s.get("/api/v1/sales?limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	wantFields := []string{"client", "created_at", "id", "line_count", "made_by", "reference", "refunded", "total", "voided_at"}
	if keys := slices.Sorted(maps.Keys(row)); !slices.Equal(keys, wantFields) {
		t.Errorf("row fields = %v, want %v", keys, wantFields)
	}
	if row["line_count"] != 1.0 || row["total"] != "2.00" || row["refunded"] != "0.00" || row["made_by"] != float64(s.root().ID) {
		t.Errorf("row = %v", row)
	}
}

func TestListSalesRowCarriesWhatWasRefunded(t *testing.T) {
	w := newRefunded(t) // 3 sold at 20.00, 2 refunded
	row := readJSON(t, w.get("/api/v1/sales?limit=1", w.secret))["items"].([]any)[0].(map[string]any)
	if row["id"] != float64(w.sale.ID) || row["total"] != "60.00" || row["refunded"] != "40.00" {
		t.Errorf("row = %v, want sale %d with total 60.00 and refunded 40.00", row, w.sale.ID)
	}
}

func TestListSalesRowOfAVoidedSaleKeepsItsLinesAndTotal(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	sale := s.sell(s.a, 3, "20.00")
	if _, err := s.sales.Void(t.Context(), s.actor(), sale.ID, 1); err != nil {
		t.Fatal(err)
	}
	row := readJSON(t, s.get("/api/v1/sales?voided=include&limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	if row["id"] != float64(sale.ID) || row["voided_at"] == nil || row["line_count"] != 1.0 || row["total"] != "60.00" {
		t.Errorf("row = %v, want the voided sale %d with the 1 line and 60.00 it held", row, sale.ID)
	}
}

func TestListSalesFiltersOverTheAPI(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	s.buy(s.b, 5, "1.00")
	ann := s.user("ann")
	annSecret, _ := s.token(ann, auth.ScopeReadWrite)
	first := readCreated(t, s.postSale(s.secret, fmt.Sprintf(
		`{"client":"Acme_Co","reference":"R-1","lines":[{"item_id":%d,"quantity":1,"unit_price":"1"}]}`, s.a.ID), ""))
	second := readCreated(t, s.postSale(annSecret, fmt.Sprintf(
		`{"note":"Fruit 100%%","lines":[{"item_id":%d,"quantity":1,"unit_price":"1"}]}`, s.b.ID), ""))
	firstID, secondID := int64(first["id"].(float64)), int64(second["id"].(float64))
	today := time.Now().UTC().Format(time.DateOnly)
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)

	tests := []struct {
		name  string
		query string
		want  []int64
	}{
		{"everything", "", []int64{secondID, firstID}},
		{"a search in the client", "q=acme_", []int64{firstID}},
		{"a search where _ is not a wildcard", "q=acme-co", nil},
		{"a search in the reference", "q=r-1", []int64{firstID}},
		{"a search in the note, with %", "q=100%25", []int64{secondID}},
		{"a search in an item's name", "q=banana", []int64{secondID}},
		{"a search in an item's SKU", "q=a-1", []int64{firstID}},
		{"an item", "item=" + itoa(s.b.ID), []int64{secondID}},
		{"an unknown item", "item=99", nil},
		{"a maker", "made_by=" + itoa(ann.ID), []int64{secondID}},
		{"an unknown maker", "made_by=99", nil},
		{"from today", "from=" + today, []int64{secondID, firstID}},
		{"from tomorrow", "from=" + tomorrow, nil},
		{"to today", "to=" + today, []int64{secondID, firstID}},
		{"to yesterday", "to=" + yesterday, nil},
		{"a day", "from=" + today + "&to=" + today, []int64{secondID, firstID}},
		{"from after to", "from=" + tomorrow + "&to=" + yesterday, nil},
		{"voided included", "voided=include", []int64{secondID, firstID}},
		{"filters together", "q=a&made_by=" + itoa(s.root().ID) + "&item=" + itoa(s.a.ID), []int64{firstID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows := readJSON(t, s.get("/api/v1/sales?"+tt.query, s.secret))["items"].([]any)
			var got []int64
			for _, row := range rows {
				got = append(got, int64(row.(map[string]any)["id"].(float64)))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ids = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("a filter is carried to the next page", func(t *testing.T) {
		body := readJSON(t, s.get("/api/v1/sales?limit=1&from="+today, s.secret))
		next, _ := body["next"].(string)
		if !strings.Contains(next, "from="+today) || !strings.Contains(next, "limit=1") || !strings.Contains(next, "cursor=") {
			t.Errorf("next = %q, want the filter, the limit and a cursor", next)
		}
	})
}

func TestListSalesRefusesWhatItCannotRead(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 1, "1.00")
	s.sell(s.a, 1, "1.00")

	for _, query := range []string{
		"q=" + strings.Repeat("x", 201),
		"q=a&q=b",
		"item=abc",
		"item=0",
		"item=01",
		"item=1&item=1",
		"item=",
		"made_by=-1",
		"made_by=x",
		"from=2024-1-1",
		"from=2024-13-01",
		"from=20240101",
		"from=2024-01-01T00:00:00Z",
		"from=2024-01-01&from=2024-01-01",
		"to=yesterday",
		"to=",
		"voided=true",
		"voided=",
		"voided=include&voided=include",
		"limit=0",
		"limit=101",
		"cursor=nope",
		"cursor=" + encodeCursor(1),
		"cursor=" + encodeParts("0", "1"),
		"cursor=" + encodeParts("1", "1", "1"),
		"cursor=" + encodeParts("01", "1"),
		"q=%zz",
	} {
		t.Run(query[:min(len(query), 30)], func(t *testing.T) {
			readProblem(t, s.get("/api/v1/sales?"+query, s.secret), http.StatusBadRequest)
		})
	}
	if rows := readJSON(t, s.get("/api/v1/sales?q="+strings.Repeat("x", 200), s.secret))["items"].([]any); len(rows) != 0 {
		t.Errorf("a 200-character search found %v", rows)
	}
}

func TestListSalesWithNoneIsAnEmptyList(t *testing.T) {
	s := newShop(t)
	body := readJSON(t, s.get("/api/v1/sales", s.secret))
	items, ok := body["items"].([]any)
	if !ok || len(items) != 0 {
		t.Errorf("items = %v, want []", body["items"])
	}
	if _, ok := body["next"]; ok {
		t.Error("an empty list has a next page")
	}
}

func TestSaleCursor(t *testing.T) {
	row := ledger.SaleRow{ID: 17, CreatedAt: time.UnixMilli(1_700_000_123_456)}
	got, ok := decodeDocumentCursor(saleCursor(row))
	if !ok || got.ID != 17 || got.CreatedAt.UnixMilli() != 1_700_000_123_456 {
		t.Errorf("decode = %+v, %v; want the row's position", got, ok)
	}
}

// soldOut is item A bought 5, then sold 2 and 3: its stock is none, so the
// first sale can't take more.
type soldOut struct {
	shop
	made []ledger.Sale
}

func newSoldOut(t *testing.T) soldOut {
	t.Helper()
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	w := soldOut{shop: s}
	for _, quantity := range []int64{2, 3} {
		w.made = append(w.made, s.sell(s.a, quantity, "20.00"))
	}
	return w
}

func TestPutSaleAnswers200WithTheEditedSale(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "10.00")
	sale := s.sell(s.a, 2, "20.00")

	rec := s.sendJSON(http.MethodPut, salePath(sale.ID), s.secret, oneSaleLine(s.a, 3, "21.00"), `"1"`)
	raw := rec.Body.String()
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"2"` {
		t.Errorf("ETag = %q, want %q", got, `"2"`)
	}
	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, saleFields) {
		t.Errorf("fields = %v, want %v", got, saleFields)
	}
	lines, _ := body["lines"].([]any)
	wantLine := map[string]any{
		"line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 3.0, "refunded": 0.0, "unit_price": "21.00", "line_total": "63.00",
	}
	if len(lines) != 1 || fmt.Sprint(lines[0]) != fmt.Sprint(wantLine) {
		t.Errorf("lines = %v, want %v", lines, wantLine)
	}
	if body["total"] != "63.00" || body["version"] != 2.0 || body["voided_at"] != nil {
		t.Errorf("sale = %v", body)
	}
	if strings.Contains(raw, "cost") {
		t.Errorf("the answer %s speaks of a cost", raw)
	}
	read := withoutRefunds(readJSON(t, s.get(salePath(sale.ID), s.secret)))
	if fmt.Sprint(read) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the edit answered, %v", read, body)
	}
}

func TestPutSaleLeavesOutALineTheEditRemoved(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "10.00")
	s.buy(s.b, 10, "10.00")
	sale := s.sell(s.a, 2, "20.00")

	rec := s.sendJSON(http.MethodPut, salePath(sale.ID), s.secret, oneSaleLine(s.b, 1, "30.00"), `"1"`)
	body := readJSON(t, rec)
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 || body["total"] != "30.00" {
		t.Fatalf("sale = %v, want only the new line and its total", body)
	}
	if line, _ := lines[0].(map[string]any); line["item_id"] != float64(s.b.ID) {
		t.Errorf("line = %v, want the line of item %d", lines[0], s.b.ID)
	}
	if read := withoutRefunds(readJSON(t, s.get(salePath(sale.ID), s.secret))); fmt.Sprint(read) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the edit answered, %v", read, body)
	}
}

func TestPutSaleThatChangesNothingKeepsItsVersion(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "10.00")
	sale := s.sell(s.a, 2, "20.00")

	rec := s.sendJSON(http.MethodPut, salePath(sale.ID), s.secret, oneSaleLine(s.a, 2, "20.00"), `"1"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	if body["version"] != 1.0 || body["total"] != "40.00" {
		t.Errorf("sale = %v, want it as it was", body)
	}
}

func TestPutSaleAnswersTheFirstCheckThatFails(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "10.00")
	sale := s.sell(s.a, 2, "20.00")
	voided, err := s.sales.Void(t.Context(), s.actor(), s.sell(s.a, 1, "20.00").ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	good := oneSaleLine(s.a, 3, "21.00")
	bad := oneSaleLine(s.a, 0, "21.00")

	tests := []struct {
		name    string
		target  string
		body    string
		ifMatch string
		want    int
	}{
		{"no If-Match before a bad body", salePath(99), "{", "", http.StatusPreconditionRequired},
		{"If-Match * before a bad body", salePath(99), "{", "*", http.StatusPreconditionRequired},
		{"a list in If-Match", salePath(sale.ID), good, `"1", "2"`, http.StatusPreconditionRequired},
		{"a bad body before an unknown sale", salePath(99), "{", `"1"`, http.StatusBadRequest},
		{"an unknown field", salePath(sale.ID), `{"lines":[],"x":1}`, `"1"`, http.StatusBadRequest},
		{"an unknown sale before a stale ETag", salePath(99), bad, `"9"`, http.StatusNotFound},
		{"a malformed ID", "/api/v1/sales/01", good, `"1"`, http.StatusNotFound},
		{"a stale ETag before a voided sale", salePath(voided.ID), bad, `"1"`, http.StatusPreconditionFailed},
		{"a weak ETag", salePath(sale.ID), good, `W/"1"`, http.StatusPreconditionFailed},
		{"a voided sale before bad values", salePath(voided.ID), bad, `"2"`, http.StatusConflict},
		{"bad values", salePath(sale.ID), bad, `"1"`, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, s.sendJSON(http.MethodPut, tt.target, s.secret, tt.body, tt.ifMatch), tt.want)
		})
	}

	got := readFieldErrors(t, s.sendJSON(http.MethodPut, salePath(sale.ID), s.secret, bad, `"1"`))
	if len(got) != 1 || got["/lines/0/quantity"] == "" {
		t.Errorf("errors = %v, want one at /lines/0/quantity, as a create names it", got)
	}
	if got, err := s.sales.Get(t.Context(), sale.ID); err != nil || got.Version != 1 {
		t.Errorf("sale = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestPutSaleNamesEveryArchivedLine(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	s.buy(s.b, 5, "1.00")
	sale, _, err := s.sales.Create(t.Context(), s.actor(), "", ledger.NewSale{
		Lines: []ledger.NewSaleLine{
			{ItemID: s.a.ID, Quantity: 1, UnitPrice: "2.00"},
			{ItemID: s.b.ID, Quantity: 1, UnitPrice: "2.00"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []catalog.Item{s.a, s.b} {
		if _, err := s.items.Archive(t.Context(), s.actor(), it.ID); err != nil {
			t.Fatal(err)
		}
	}

	// A is changed, at its line of the request; B is removed, so it is named
	// by its item.
	rec := s.sendJSON(http.MethodPut, salePath(sale.ID), s.secret, oneSaleLine(s.a, 2, "2.00"), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{
		fmt.Sprintf("/lines/0/item_id: Item %d (A-1) is archived; unarchive it first.", s.a.ID),
		fmt.Sprintf("/lines: Item %d (B-2) is archived; unarchive it first.", s.b.ID),
	}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestPutSaleNamesAShortfallAtItsLine(t *testing.T) {
	w := newSoldOut(t)
	// 5 bought, then 2 and 3 sold: taking 3 in the first leaves the second
	// short by 1.
	day := w.made[1].CreatedAt.UTC().Format(time.RFC3339)

	rec := w.sendJSON(http.MethodPut, salePath(w.made[0].ID), w.secret, oneSaleLine(w.a, 3, "20.00"), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines/0/quantity: Item %d (A-1): stock would fall to -1 pcs on %s.", w.a.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if got, err := w.sales.Get(t.Context(), w.made[0].ID); err != nil || got.Version != 1 {
		t.Errorf("sale = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestVoidSaleAnswers200WithTheVoidedSale(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	sale := s.sell(s.a, 3, "20.00")

	rec := s.sendJSON(http.MethodPost, salePath(sale.ID)+"/void", s.secret, "", `"1"`)
	raw := rec.Body.String()
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"2"` {
		t.Errorf("ETag = %q, want %q", got, `"2"`)
	}
	if got, _ := body["voided_at"].(string); !utcSecond.MatchString(got) {
		t.Errorf("voided_at = %v, want an RFC 3339 UTC time", body["voided_at"])
	}
	if body["voided_by"] != float64(s.root().ID) {
		t.Errorf("voided_by = %v, want the user who voided it, %d", body["voided_by"], s.root().ID)
	}
	lines, _ := body["lines"].([]any)
	wantLine := map[string]any{
		"line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 3.0, "refunded": 0.0, "unit_price": "20.00", "line_total": "60.00",
	}
	if len(lines) != 1 || fmt.Sprint(lines[0]) != fmt.Sprint(wantLine) {
		t.Errorf("lines = %v, want the line it held, %v", lines, wantLine)
	}
	if body["total"] != "60.00" || body["version"] != 2.0 {
		t.Errorf("sale = %v, want the total it held and version 2", body)
	}
	if strings.Contains(raw, "cost") {
		t.Errorf("the answer %s speaks of a cost", raw)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 5.0 {
		t.Errorf("stock = %v, want the 5 bought, the sale's goods back", stock)
	}
	if got := readJSON(t, s.get(salePath(sale.ID), s.secret)); got["voided_at"] != body["voided_at"] {
		t.Errorf("GET voided_at = %v, want %v", got["voided_at"], body["voided_at"])
	}
}

func TestVoidSaleAnswersTheFirstCheckThatFails(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	sale := s.sell(s.a, 1, "20.00")
	voided, err := s.sales.Void(t.Context(), s.actor(), s.sell(s.a, 1, "20.00").ID, 1)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		target  string
		ifMatch string
		want    int
	}{
		{"no If-Match before an unknown sale", salePath(99) + "/void", "", http.StatusPreconditionRequired},
		{"an unknown sale", salePath(99) + "/void", `"1"`, http.StatusNotFound},
		{"a stale ETag before a voided sale", salePath(voided.ID) + "/void", `"1"`, http.StatusPreconditionFailed},
		{"a voided sale", salePath(voided.ID) + "/void", `"2"`, http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, s.sendJSON(http.MethodPost, tt.target, s.secret, "", tt.ifMatch), tt.want)
		})
	}
	if got, err := s.sales.Get(t.Context(), sale.ID); err != nil || got.Version != 1 {
		t.Errorf("sale = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestVoidSaleNamesAnArchivedItem(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	sale := s.sell(s.a, 1, "20.00")
	if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
		t.Fatal(err)
	}

	rec := s.sendJSON(http.MethodPost, salePath(sale.ID)+"/void", s.secret, "", `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines: Item %d (A-1) is archived; unarchive it first.", s.a.ID)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if got, err := s.sales.Get(t.Context(), sale.ID); err != nil || got.Version != 1 || !got.VoidedAt.IsZero() {
		t.Errorf("sale = %+v (%v), want it live and unchanged", got, err)
	}
}

func TestRestoreSaleAnswers200WithTheLiveSale(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	sale := s.sell(s.a, 3, "20.00")
	if _, err := s.sales.Void(t.Context(), s.actor(), sale.ID, 1); err != nil {
		t.Fatal(err)
	}

	rec := s.sendJSON(http.MethodPost, salePath(sale.ID)+"/restore", s.secret, "", `"2"`)
	raw := rec.Body.String()
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"3"` {
		t.Errorf("ETag = %q, want %q", got, `"3"`)
	}
	if body["voided_at"] != nil || body["total"] != "60.00" || body["version"] != 3.0 {
		t.Errorf("sale = %v, want it live with its total at version 3", body)
	}
	lines, _ := body["lines"].([]any)
	wantLine := map[string]any{
		"line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 3.0, "refunded": 0.0, "unit_price": "20.00", "line_total": "60.00",
	}
	if len(lines) != 1 || fmt.Sprint(lines[0]) != fmt.Sprint(wantLine) {
		t.Errorf("lines = %v, want the line it held, %v", lines, wantLine)
	}
	if strings.Contains(raw, "cost") {
		t.Errorf("the answer %s speaks of a cost", raw)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 2.0 {
		t.Errorf("stock = %v, want the 2 left, the sale's goods out again", stock)
	}
	if got := withoutRefunds(readJSON(t, s.get(salePath(sale.ID), s.secret))); fmt.Sprint(got) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the restore answered, %v", got, body)
	}
}

func TestRestoreSaleAnswersTheFirstCheckThatFails(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	live := s.sell(s.a, 1, "20.00")
	voided, err := s.sales.Void(t.Context(), s.actor(), s.sell(s.a, 1, "20.00").ID, 1)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		target  string
		ifMatch string
		want    int
	}{
		{"no If-Match before an unknown sale", salePath(99) + "/restore", "", http.StatusPreconditionRequired},
		{"an unknown sale", salePath(99) + "/restore", `"1"`, http.StatusNotFound},
		{"a stale ETag before a live sale", salePath(voided.ID) + "/restore", `"1"`, http.StatusPreconditionFailed},
		{"a sale that is not voided", salePath(live.ID) + "/restore", `"1"`, http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, s.sendJSON(http.MethodPost, tt.target, s.secret, "", tt.ifMatch), tt.want)
		})
	}
	if got, err := s.sales.Get(t.Context(), live.ID); err != nil || got.Version != 1 {
		t.Errorf("sale = version %d (%v), want it unchanged", got.Version, err)
	}
	if got, err := s.sales.Get(t.Context(), voided.ID); err != nil || got.Version != 2 || got.VoidedAt.IsZero() {
		t.Errorf("voided sale = %+v (%v), want it still voided at version 2", got, err)
	}
}

func TestRestoreSaleTwiceIsRefused(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	sale := s.sell(s.a, 1, "20.00")
	if _, err := s.sales.Void(t.Context(), s.actor(), sale.ID, 1); err != nil {
		t.Fatal(err)
	}

	readJSON(t, s.sendJSON(http.MethodPost, salePath(sale.ID)+"/restore", s.secret, "", `"2"`))
	readProblem(t, s.sendJSON(http.MethodPost, salePath(sale.ID)+"/restore", s.secret, "", `"2"`), http.StatusPreconditionFailed)
	readProblem(t, s.sendJSON(http.MethodPost, salePath(sale.ID)+"/restore", s.secret, "", `"3"`), http.StatusConflict)
}

func TestRestoreSaleNamesAShortfallByItemAndDate(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 5, "10.00")
	sale := s.sell(s.a, 3, "20.00")
	if _, err := s.sales.Void(t.Context(), s.actor(), sale.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.purchases.Void(t.Context(), s.actor(), purchase.ID, 1); err != nil {
		t.Fatal(err)
	}
	day := sale.CreatedAt.UTC().Format(time.RFC3339)

	rec := s.sendJSON(http.MethodPost, salePath(sale.ID)+"/restore", s.secret, "", `"2"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines: Item %d (A-1): stock would fall to -3 pcs on %s.", s.a.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if got, err := s.sales.Get(t.Context(), sale.ID); err != nil || got.Version != 2 || got.VoidedAt.IsZero() {
		t.Errorf("sale = %+v (%v), want it still voided and unchanged", got, err)
	}
}

func TestRestoreSaleNamesAnArchivedItem(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	sale := s.sell(s.a, 1, "20.00")
	if _, err := s.sales.Void(t.Context(), s.actor(), sale.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
		t.Fatal(err)
	}

	rec := s.sendJSON(http.MethodPost, salePath(sale.ID)+"/restore", s.secret, "", `"2"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines: Item %d (A-1) is archived; unarchive it first.", s.a.ID)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if got, err := s.sales.Get(t.Context(), sale.ID); err != nil || got.Version != 2 || got.VoidedAt.IsZero() {
		t.Errorf("sale = %+v (%v), want it still voided and unchanged", got, err)
	}
}
