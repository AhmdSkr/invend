package api

import (
	"encoding/json"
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

// purchaseFields are the keys every purchase body has.
var purchaseFields = []string{
	"created_at", "id", "lines", "made_by", "note", "reference", "supplier",
	"total", "updated_at", "version", "voided_at", "voided_by",
}

// shop is a currency in USD, items A-1 and B-2, and a read-write token for
// root.
type shop struct {
	*fixture
	secret string
	a, b   catalog.Item
}

func newShop(t *testing.T) shop {
	t.Helper()
	f := newFixture(t)
	f.setCurrency("USD")
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	return shop{
		fixture: f,
		secret:  secret,
		a:       f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"}),
		b:       f.item(catalog.NewItem{SKU: "B-2", Name: "Banana"}),
	}
}

// post sends body to create a purchase with key as its Idempotency-Key
// unless key is empty.
func (f *fixture) post(secret, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/purchases", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return f.serve(r)
}

// readCreated checks rec is a 201 JSON answer and decodes it.
func readCreated(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body %q)", rec.Code, rec.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not JSON: %v", rec.Body, err)
	}
	return body
}

// oneLine is a purchase of one line.
func oneLine(item catalog.Item, quantity int, cost string) string {
	return fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":%d,"unit_cost":%q}]}`, item.ID, quantity, cost)
}

// buy stores a purchase of one line straight through the store.
func (s shop) buy(item catalog.Item, quantity int64, cost string) ledger.Purchase {
	s.t.Helper()
	p, _, err := s.purchases.Create(s.t.Context(), s.actor(), "", ledger.NewPurchase{
		Lines: []ledger.NewLine{{ItemID: item.ID, Quantity: quantity, UnitCost: cost}},
	})
	if err != nil {
		s.t.Fatalf("create purchase: %v", err)
	}
	return p
}

func purchasePath(id int64) string {
	return "/api/v1/purchases/" + itoa(id)
}

// withoutReturns drops the returns a read of a purchase adds to the body, which
// the answer of a write does not carry, so the two can be compared.
func withoutReturns(body map[string]any) map[string]any {
	delete(body, "returns")
	return body
}

func TestPurchaseRoutesNeedAToken(t *testing.T) {
	s := newShop(t)
	readOnly, _ := s.token(s.root(), auth.ScopeRead)
	p := s.buy(s.a, 1, "1.00")

	for _, route := range []string{
		"GET /api/v1/purchases",
		"POST /api/v1/purchases",
		"GET " + purchasePath(p.ID),
		"PUT " + purchasePath(p.ID),
		"POST " + purchasePath(p.ID) + "/void",
		"POST " + purchasePath(p.ID) + "/restore",
		"GET " + itemPath(s.a.ID) + "/stock",
		"GET " + itemPath(s.a.ID) + "/ledger",
	} {
		method, target, _ := strings.Cut(route, " ")
		t.Run("no token "+route, func(t *testing.T) {
			r := httptest.NewRequest(method, target, strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			readProblem(t, s.serve(r), http.StatusUnauthorized)
		})
	}

	t.Run("a read token cannot write", func(t *testing.T) {
		rec := s.post(readOnly, oneLine(s.a, 1, "1.00"), "")
		readProblem(t, rec, http.StatusForbidden)
		if got := rec.Header().Get("WWW-Authenticate"); !strings.Contains(got, "insufficient_scope") {
			t.Errorf("WWW-Authenticate = %q, want insufficient_scope", got)
		}
		if _, err := s.purchases.Get(t.Context(), p.ID+1); err == nil {
			t.Error("a purchase was stored")
		}
		for _, rec := range []*httptest.ResponseRecorder{
			s.sendJSON(http.MethodPut, purchasePath(p.ID), readOnly, oneLine(s.a, 2, "1.00"), `"1"`),
			s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/void", readOnly, "", `"1"`),
			s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/restore", readOnly, "", `"1"`),
		} {
			readProblem(t, rec, http.StatusForbidden)
		}
		if got, err := s.purchases.Get(t.Context(), p.ID); err != nil || got.Version != 1 {
			t.Errorf("purchase = version %d (%v), want it unchanged", got.Version, err)
		}
	})
	t.Run("a read token reads", func(t *testing.T) {
		for _, target := range []string{
			"/api/v1/purchases",
			purchasePath(p.ID),
			itemPath(s.a.ID) + "/stock",
			itemPath(s.a.ID) + "/ledger",
		} {
			if rec := s.get(target, readOnly); rec.Code != http.StatusOK {
				t.Errorf("GET %s = %d, want 200", target, rec.Code)
			}
		}
	})
	t.Run("no route patches, removes or posts to a purchase", func(t *testing.T) {
		for _, method := range []string{http.MethodPatch, http.MethodDelete, http.MethodPost} {
			rec := s.sendJSON(method, purchasePath(p.ID), s.secret, `{}`, `"1"`)
			readProblem(t, rec, http.StatusMethodNotAllowed)
		}
	})
}

func TestCreatePurchaseNoteHoldsLineBreaksAndTabsButNoOtherControlCharacter(t *testing.T) {
	s := newShop(t)
	send := func(note string) *httptest.ResponseRecorder {
		return s.post(s.secret, fmt.Sprintf(`{"note":"%s","lines":[{"item_id":%d,"quantity":1,"unit_cost":"10.00"}]}`, note, s.a.ID), "")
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

func TestCreatePurchaseAnswers201WithThePurchase(t *testing.T) {
	s := newShop(t)

	rec := s.post(s.secret, fmt.Sprintf(
		`{"supplier":"  Acme  ","note":"","lines":[{"item_id":%d,"quantity":3,"unit_cost":"10.00"},{"item_id":%d,"quantity":4,"unit_cost":"0.5"}]}`,
		s.a.ID, s.b.ID), "")
	body := readCreated(t, rec)

	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, purchaseFields) {
		t.Errorf("fields = %v, want %v", got, purchaseFields)
	}
	id := int64(body["id"].(float64))
	if got := rec.Header().Get("Location"); got != purchasePath(id) {
		t.Errorf("Location = %q, want %q", got, purchasePath(id))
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
		map[string]any{"line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 3.0, "returned": 0.0, "unit_cost": "10.00", "line_cost": "30.00"},
		map[string]any{"line_no": 2.0, "item_id": float64(s.b.ID), "quantity": 4.0, "returned": 0.0, "unit_cost": "0.50", "line_cost": "2.00"},
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 2 || fmt.Sprint(lines) != fmt.Sprint(wantLines) {
		t.Errorf("lines = %v, want %v", lines, wantLines)
	}
	if body["supplier"] != "Acme" || body["note"] != nil || body["reference"] != nil ||
		body["total"] != "32.00" || body["voided_at"] != nil || body["version"] != 1.0 ||
		body["made_by"] != float64(s.root().ID) {
		t.Errorf("purchase = %v", body)
	}
	for _, field := range []string{"created_at", "updated_at"} {
		if got, _ := body[field].(string); !utcSecond.MatchString(got) {
			t.Errorf("%s = %q, want an RFC 3339 UTC time", field, body[field])
		}
	}

	read := withoutReturns(readJSON(t, s.get(purchasePath(id), s.secret)))
	if fmt.Sprint(read) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the create answered, %v", read, body)
	}
	stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret))
	if stock["quantity"] != 3.0 || stock["value"] != "30.00" || stock["latest_cost"] != "10.00" {
		t.Errorf("stock = %v", stock)
	}
}

func TestCreatePurchaseRefusesBadBodies(t *testing.T) {
	s := newShop(t)
	good := oneLine(s.a, 1, "1.00")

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
		{"an unknown line field", "application/json", `{"lines":[{"item_id":1,"quantity":1,"unit_cost":"1","note":"x"}]}`, http.StatusBadRequest},
		{"a quantity as a string", "application/json", `{"lines":[{"item_id":1,"quantity":"1","unit_cost":"1"}]}`, http.StatusBadRequest},
		{"a fractional quantity", "application/json", `{"lines":[{"item_id":1,"quantity":1.5,"unit_cost":"1"}]}`, http.StatusBadRequest},
		{"a fractional item", "application/json", `{"lines":[{"item_id":1.5,"quantity":1,"unit_cost":"1"}]}`, http.StatusBadRequest},
		{"a cost as a number", "application/json", `{"lines":[{"item_id":1,"quantity":1,"unit_cost":1}]}`, http.StatusBadRequest},
		{"lines as an object", "application/json", `{"lines":{}}`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/purchases", strings.NewReader(tt.body))
			r.Header.Set("Authorization", "Bearer "+s.secret)
			if tt.contentType != "" {
				r.Header.Set("Content-Type", tt.contentType)
			}
			readProblem(t, s.serve(r), tt.want)
		})
	}
	if _, err := s.purchases.Get(t.Context(), 1); err == nil {
		t.Error("a refused request stored a purchase")
	}
}

func TestCreatePurchaseReportsEveryBadField(t *testing.T) {
	s := newShop(t)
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
		{"a bad cost", oneLine(s.a, 1, "ten"), []string{"/lines/0/unit_cost"}},
		{"a missing cost", fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":1}]}`, s.a.ID), []string{"/lines/0/unit_cost"}},
		{"too many decimals", oneLine(s.a, 1, "1.005"), []string{"/lines/0/unit_cost"}},
		{"a negative cost", oneLine(s.a, 1, "-1"), []string{"/lines/0/unit_cost"}},
		{"a cost over its limit", oneLine(s.a, 1, "10000000000.01"), []string{"/lines/0/unit_cost"}},
		{"a quantity of zero", oneLine(s.a, 0, "1"), []string{"/lines/0/quantity"}},
		{"a quantity over its limit", oneLine(s.a, 1000000001, "0"), []string{"/lines/0/quantity"}},
		{"a line over its limit", oneLine(s.a, 2, "6000000000.00"), []string{"/lines/0"}},
		{"an unknown item", `{"lines":[{"item_id":99,"quantity":1,"unit_cost":"1"}]}`, []string{"/lines/0/item_id"}},
		{"no item", `{"lines":[{"quantity":1,"unit_cost":"1"}]}`, []string{"/lines/0/item_id"}},
		{
			"an item twice",
			fmt.Sprintf(`{"lines":[{"item_id":%[1]d,"quantity":1,"unit_cost":"1"},{"item_id":%[1]d,"quantity":1,"unit_cost":"1"}]}`, s.a.ID),
			[]string{"/lines/1/item_id"},
		},
		{"a long supplier", fmt.Sprintf(`{"supplier":%q,"lines":[{"item_id":%d,"quantity":1,"unit_cost":"1"}]}`, long, s.a.ID), []string{"/supplier"}},
		{
			"a bad reference and note",
			fmt.Sprintf(`{"reference":%q,"note":"a\u0007","lines":[{"item_id":%d,"quantity":1,"unit_cost":"1"}]}`, long, s.a.ID),
			[]string{"/reference", "/note"},
		},
		{
			"every bad line together",
			fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":0,"unit_cost":"x"},{"item_id":99,"quantity":1,"unit_cost":"1"}]}`, s.a.ID),
			[]string{"/lines/0/quantity", "/lines/0/unit_cost", "/lines/1/item_id"},
		},
		{
			"a bad value before an archived item",
			fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":1,"unit_cost":"1"},{"item_id":%d,"quantity":0,"unit_cost":"1"}]}`, archived.ID, s.a.ID),
			[]string{"/lines/1/quantity"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.post(s.secret, tt.body, "")
			got := readFieldErrors(t, rec)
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
	if _, err := s.purchases.Get(t.Context(), 1); err == nil {
		t.Error("a refused request stored a purchase")
	}
}

func TestCreatePurchaseBeforeACurrencyIsSetIsRefusedOnTheFirstCost(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	a := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	got := readFieldErrors(t, f.post(secret, oneLine(a, 1, "1.00"), ""))
	if len(got) != 1 || got["/lines/0/unit_cost"] == "" {
		t.Errorf("errors = %v, want one at /lines/0/unit_cost", got)
	}
	stock := readJSON(t, f.get(itemPath(a.ID)+"/stock", secret))
	if stock["quantity"] != 0.0 || stock["value"] != "0" || stock["latest_cost"] != nil {
		t.Errorf("stock = %v, want none", stock)
	}
}

// readLineErrors checks rec is a 409 with detail naming refused lines and
// returns its errors as "pointer: detail", in order.
func readLineErrors(t *testing.T, rec *httptest.ResponseRecorder, detail string) []string {
	t.Helper()
	p := readProblem(t, rec, http.StatusConflict)
	if p.Detail != detail {
		t.Errorf("detail = %q, want %q", p.Detail, detail)
	}
	got := []string{}
	for _, e := range p.Errors {
		got = append(got, e.Pointer+": "+e.Detail)
	}
	return got
}

func TestCreatePurchaseRefusesAnArchivedItemAndAStockLimit(t *testing.T) {
	s := newShop(t)
	archived := s.item(catalog.NewItem{SKU: "Z-9", Name: "Old"})
	old := s.item(catalog.NewItem{SKU: "Y-8", Name: "Older"})
	for _, it := range []catalog.Item{archived, old} {
		if _, err := s.items.Archive(t.Context(), s.actor(), it.ID); err != nil {
			t.Fatal(err)
		}
	}
	s.buy(s.b, 1_000_000_000, "0")
	full := s.item(catalog.NewItem{SKU: "C-3", Name: "Cherry"})
	_, err := s.db.ExecContext(t.Context(),
		"INSERT INTO item_stock (item_id, quantity, value) VALUES (?, 1, 9007199254740991)", full.ID)
	if err != nil {
		t.Fatal(err)
	}
	archivedReason := func(it catalog.Item) string {
		return fmt.Sprintf("Item %d (%s) is archived; unarchive it first.", it.ID, it.SKU)
	}

	tests := []struct {
		name string
		body string
		want []string
	}{
		{
			"an archived item",
			fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":1,"unit_cost":"1"},{"item_id":%d,"quantity":1,"unit_cost":"1"}]}`, s.a.ID, archived.ID),
			[]string{"/lines/1/item_id: " + archivedReason(archived)},
		},
		{
			"the quantity limit",
			oneLine(s.b, 1, "0"),
			[]string{fmt.Sprintf("/lines/0/quantity: Item %d (B-2) would go over its stock quantity limit.", s.b.ID)},
		},
		{
			"the value limit",
			oneLine(full, 1, "0.01"),
			[]string{fmt.Sprintf("/lines/0/quantity: Item %d (C-3) would go over its stock value limit.", full.ID)},
		},
		{
			"two archived items and a limit",
			fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":1,"unit_cost":"1"},{"item_id":%d,"quantity":1,"unit_cost":"0"},`+
				`{"item_id":%d,"quantity":1,"unit_cost":"1"},{"item_id":%d,"quantity":1,"unit_cost":"1"}]}`,
				archived.ID, s.b.ID, s.a.ID, old.ID),
			[]string{
				"/lines/0/item_id: " + archivedReason(archived),
				fmt.Sprintf("/lines/1/quantity: Item %d (B-2) would go over its stock quantity limit.", s.b.ID),
				"/lines/3/item_id: " + archivedReason(old),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readLineErrors(t, s.post(s.secret, tt.body, ""), "Some lines can't be bought; errors says which and why.")
			if !slices.Equal(got, tt.want) {
				t.Errorf("errors = %q, want %q", got, tt.want)
			}
		})
	}
	// The purchases with an archived item took nothing into stock.
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 0.0 {
		t.Errorf("stock = %v, want none", stock)
	}
}

func TestCreatePurchaseRepliesToARepeatedIdempotencyKey(t *testing.T) {
	s := newShop(t)
	body := oneLine(s.a, 2, "5.00")

	first := s.post(s.secret, body, "key-1")
	created := readCreated(t, first)
	if got := first.Header().Get("Idempotent-Replayed"); got != "" {
		t.Errorf("Idempotent-Replayed = %q on the first, want none", got)
	}

	again := s.post(s.secret, body, "key-1")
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
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 2.0 {
		t.Errorf("stock = %v, want 2 units, bought once", stock)
	}
	if rows := readJSON(t, s.get("/api/v1/purchases", s.secret))["items"].([]any); len(rows) != 1 {
		t.Errorf("%d purchases, want 1", len(rows))
	}

	t.Run("the same key for another request", func(t *testing.T) {
		readProblem(t, s.post(s.secret, oneLine(s.a, 3, "5.00"), "key-1"), http.StatusUnprocessableEntity)
	})
	t.Run("a refused request keeps no key", func(t *testing.T) {
		readFieldErrors(t, s.post(s.secret, oneLine(s.a, 0, "5.00"), "key-2"))
		rec := s.post(s.secret, oneLine(s.a, 1, "5.00"), "key-2")
		readCreated(t, rec)
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
	})
	t.Run("another user may use the same key", func(t *testing.T) {
		ann, _ := s.token(s.user("ann"), auth.ScopeReadWrite)
		rec := s.post(ann, body, "key-1")
		readCreated(t, rec)
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
	})
}

func TestCreatePurchaseRefusesABadIdempotencyKey(t *testing.T) {
	s := newShop(t)
	body := oneLine(s.a, 1, "1.00")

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
			r := httptest.NewRequest(http.MethodPost, "/api/v1/purchases", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+s.secret)
			r.Header.Set("Content-Type", "application/json")
			r.Header["Idempotency-Key"] = tt.keys
			readProblem(t, s.serve(r), http.StatusBadRequest)
		})
	}

	t.Run("a key of 64 characters", func(t *testing.T) {
		readCreated(t, s.post(s.secret, body, strings.Repeat("k", 64)))
	})
	t.Run("the body is checked before the key", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/purchases", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+s.secret)
		r.Header.Set("Content-Type", "text/plain")
		r.Header.Set("Idempotency-Key", "a b")
		readProblem(t, s.serve(r), http.StatusUnsupportedMediaType)
	})
	t.Run("a bad key is checked before the values", func(t *testing.T) {
		readProblem(t, s.post(s.secret, oneLine(s.a, 0, "x"), "a b"), http.StatusBadRequest)
	})
}

func TestGetPurchaseShowsEveryField(t *testing.T) {
	s := newShop(t)
	full := readCreated(t, s.post(s.secret, fmt.Sprintf(
		`{"supplier":"Acme","reference":"INV-7","note":"Rush","lines":[{"item_id":%d,"quantity":2,"unit_cost":"1.25"}]}`, s.a.ID), ""))
	bare := s.buy(s.b, 1, "0")

	rec := s.get(purchasePath(int64(full["id"].(float64))), s.secret)
	body := readJSON(t, rec)
	if body["supplier"] != "Acme" || body["reference"] != "INV-7" || body["note"] != "Rush" || body["total"] != "2.50" {
		t.Errorf("purchase = %v", body)
	}
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}

	body = readJSON(t, s.get(purchasePath(bare.ID), s.secret))
	if body["supplier"] != nil || body["reference"] != nil || body["note"] != nil || body["total"] != "0.00" {
		t.Errorf("bare purchase = %v, want null text and a zero total", body)
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["line_cost"] != "0.00" {
		t.Errorf("lines = %v, want one costing 0.00", lines)
	}
}

func TestGetPurchaseAnswers404ForAnythingUnknown(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 1, "1.00")

	for _, target := range []string{
		"/api/v1/purchases/99",
		"/api/v1/purchases/0",
		"/api/v1/purchases/01",
		"/api/v1/purchases/abc",
		"/api/v1/purchases/1/",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		})
	}
}

// worked is the purchases and sales of one item: P1 of 3 at 10.00, P2 of 4
// at 11.00, then sales of 2, 3 and 2.
type worked struct {
	shop
	p1, p2 ledger.Purchase
	sales  []ledger.Sale
}

func newWorked(t *testing.T) worked {
	t.Helper()
	s := newShop(t)
	w := worked{shop: s, p1: s.buy(s.a, 3, "10.00"), p2: s.buy(s.a, 4, "11.00")}
	for _, quantity := range []int64{2, 3, 2} {
		w.sales = append(w.sales, s.sell(s.a, quantity, "20.00"))
	}
	return w
}

func TestPutPurchaseAnswers200WithTheEditedPurchase(t *testing.T) {
	w := newWorked(t)

	rec := w.sendJSON(http.MethodPut, purchasePath(w.p2.ID), w.secret, oneLine(w.a, 4, "12.00"), `"1"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"2"` {
		t.Errorf("ETag = %q, want %q", got, `"2"`)
	}
	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, purchaseFields) {
		t.Errorf("fields = %v, want %v", got, purchaseFields)
	}
	lines, _ := body["lines"].([]any)
	wantLine := map[string]any{
		"line_no": 1.0, "item_id": float64(w.a.ID), "quantity": 4.0, "returned": 0.0, "unit_cost": "12.00", "line_cost": "48.00",
	}
	if len(lines) != 1 || fmt.Sprint(lines[0]) != fmt.Sprint(wantLine) {
		t.Errorf("lines = %v, want %v", lines, wantLine)
	}
	if body["total"] != "48.00" || body["version"] != 2.0 || body["voided_at"] != nil {
		t.Errorf("purchase = %v", body)
	}
	read := withoutReturns(readJSON(t, w.get(purchasePath(w.p2.ID), w.secret)))
	if fmt.Sprint(read) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the edit answered, %v", read, body)
	}
}

func TestPutPurchaseThatChangesNothingKeepsItsVersion(t *testing.T) {
	w := newWorked(t)

	rec := w.sendJSON(http.MethodPut, purchasePath(w.p2.ID), w.secret, oneLine(w.a, 4, "11.00"), `"1"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	if body["version"] != 1.0 || body["total"] != "44.00" {
		t.Errorf("purchase = %v, want it as it was", body)
	}
}

func TestPutPurchaseAnswersTheFirstCheckThatFails(t *testing.T) {
	w := newWorked(t)
	voided, err := w.purchases.Void(t.Context(), w.actor(), w.buy(w.b, 1, "1.00").ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	good := oneLine(w.a, 4, "12.00")
	bad := oneLine(w.a, 0, "12.00")

	tests := []struct {
		name    string
		target  string
		body    string
		ifMatch string
		want    int
	}{
		{"no If-Match before a bad body", purchasePath(99), "{", "", http.StatusPreconditionRequired},
		{"If-Match * before a bad body", purchasePath(99), "{", "*", http.StatusPreconditionRequired},
		{"a list in If-Match", purchasePath(w.p2.ID), good, `"1", "2"`, http.StatusPreconditionRequired},
		{"a bad body before an unknown purchase", purchasePath(99), "{", `"1"`, http.StatusBadRequest},
		{"an unknown field", purchasePath(w.p2.ID), `{"lines":[],"x":1}`, `"1"`, http.StatusBadRequest},
		{"an unknown purchase before a stale ETag", purchasePath(99), bad, `"9"`, http.StatusNotFound},
		{"a malformed ID", "/api/v1/purchases/01", good, `"1"`, http.StatusNotFound},
		{"a stale ETag before a voided purchase", purchasePath(voided.ID), bad, `"1"`, http.StatusPreconditionFailed},
		{"a weak ETag", purchasePath(w.p2.ID), good, `W/"1"`, http.StatusPreconditionFailed},
		{"a voided purchase before bad values", purchasePath(voided.ID), bad, `"2"`, http.StatusConflict},
		{"bad values", purchasePath(w.p2.ID), bad, `"1"`, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, w.sendJSON(http.MethodPut, tt.target, w.secret, tt.body, tt.ifMatch), tt.want)
		})
	}

	got := readFieldErrors(t, w.sendJSON(http.MethodPut, purchasePath(w.p2.ID), w.secret, bad, `"1"`))
	if len(got) != 1 || got["/lines/0/quantity"] == "" {
		t.Errorf("errors = %v, want one at /lines/0/quantity, as a create names it", got)
	}
	if p, err := w.purchases.Get(t.Context(), w.p2.ID); err != nil || p.Version != 1 {
		t.Errorf("purchase = version %d (%v), want it unchanged", p.Version, err)
	}
}

func TestPutPurchaseNamesEveryArchivedLine(t *testing.T) {
	s := newShop(t)
	p, _, err := s.purchases.Create(t.Context(), s.actor(), "", ledger.NewPurchase{
		Lines: []ledger.NewLine{
			{ItemID: s.a.ID, Quantity: 1, UnitCost: "1.00"},
			{ItemID: s.b.ID, Quantity: 1, UnitCost: "1.00"},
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
	rec := s.sendJSON(http.MethodPut, purchasePath(p.ID), s.secret, oneLine(s.a, 2, "1.00"), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{
		fmt.Sprintf("/lines/0/item_id: Item %d (A-1) is archived; unarchive it first.", s.a.ID),
		fmt.Sprintf("/lines: Item %d (B-2) is archived; unarchive it first.", s.b.ID),
	}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestPutPurchaseNamesAShortfallAtItsLine(t *testing.T) {
	w := newWorked(t)
	// 3 and 2 bought, then 2, 3 and 2 sold: the last sale takes it to -2.
	day := w.sales[2].CreatedAt.UTC().Format(time.RFC3339)

	rec := w.sendJSON(http.MethodPut, purchasePath(w.p2.ID), w.secret, oneLine(w.a, 2, "11.00"), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines/0/quantity: Item %d (A-1): stock would fall to -2 pcs on %s.", w.a.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestVoidPurchaseAnswers200WithTheVoidedPurchase(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 3, "10.00")

	rec := s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/void", s.secret, "", `"1"`)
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
		"line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 3.0, "returned": 0.0, "unit_cost": "10.00", "line_cost": "30.00",
	}
	if len(lines) != 1 || fmt.Sprint(lines[0]) != fmt.Sprint(wantLine) {
		t.Errorf("lines = %v, want the line it held, %v", lines, wantLine)
	}
	if body["total"] != "30.00" || body["version"] != 2.0 {
		t.Errorf("purchase = %v, want the total it held and version 2", body)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 0.0 {
		t.Errorf("stock = %v, want none", stock)
	}
}

func TestVoidPurchaseAnswersTheFirstCheckThatFails(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 1, "1.00")
	voided, err := s.purchases.Void(t.Context(), s.actor(), s.buy(s.b, 1, "1.00").ID, 1)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		target  string
		ifMatch string
		want    int
	}{
		{"no If-Match before an unknown purchase", purchasePath(99) + "/void", "", http.StatusPreconditionRequired},
		{"an unknown purchase", purchasePath(99) + "/void", `"1"`, http.StatusNotFound},
		{"a stale ETag before a voided purchase", purchasePath(voided.ID) + "/void", `"1"`, http.StatusPreconditionFailed},
		{"a voided purchase", purchasePath(voided.ID) + "/void", `"2"`, http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, s.sendJSON(http.MethodPost, tt.target, s.secret, "", tt.ifMatch), tt.want)
		})
	}
	if got, err := s.purchases.Get(t.Context(), p.ID); err != nil || got.Version != 1 {
		t.Errorf("purchase = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestVoidPurchaseNamesAShortfallByItemAndDate(t *testing.T) {
	w := newWorked(t)
	day := w.sales[1].CreatedAt.UTC().Format(time.RFC3339)

	rec := w.sendJSON(http.MethodPost, purchasePath(w.p2.ID)+"/void", w.secret, "", `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines: Item %d (A-1): stock would fall to -2 pcs on %s.", w.a.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if p, err := w.purchases.Get(t.Context(), w.p2.ID); err != nil || p.Version != 1 || !p.VoidedAt.IsZero() {
		t.Errorf("purchase = %+v (%v), want it live and unchanged", p, err)
	}
}

func TestRestorePurchaseAnswers200WithTheLivePurchase(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 3, "10.00")
	if _, err := s.purchases.Void(t.Context(), s.actor(), p.ID, 1); err != nil {
		t.Fatal(err)
	}

	rec := s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/restore", s.secret, "", `"2"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"3"` {
		t.Errorf("ETag = %q, want %q", got, `"3"`)
	}
	if body["voided_at"] != nil || body["total"] != "30.00" || body["version"] != 3.0 {
		t.Errorf("purchase = %v, want it live with its total at version 3", body)
	}
	lines, _ := body["lines"].([]any)
	wantLine := map[string]any{
		"line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 3.0, "returned": 0.0, "unit_cost": "10.00", "line_cost": "30.00",
	}
	if len(lines) != 1 || fmt.Sprint(lines[0]) != fmt.Sprint(wantLine) {
		t.Errorf("lines = %v, want the line it held, %v", lines, wantLine)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 3.0 {
		t.Errorf("stock = %v, want the 3 bought, back in stock", stock)
	}
	if got := withoutReturns(readJSON(t, s.get(purchasePath(p.ID), s.secret))); fmt.Sprint(got) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the restore answered, %v", got, body)
	}
}

func TestRestorePurchaseAnswersTheFirstCheckThatFails(t *testing.T) {
	s := newShop(t)
	live := s.buy(s.a, 1, "1.00")
	voided, err := s.purchases.Void(t.Context(), s.actor(), s.buy(s.b, 1, "1.00").ID, 1)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		target  string
		ifMatch string
		want    int
	}{
		{"no If-Match before an unknown purchase", purchasePath(99) + "/restore", "", http.StatusPreconditionRequired},
		{"an unknown purchase", purchasePath(99) + "/restore", `"1"`, http.StatusNotFound},
		{"a stale ETag before a live purchase", purchasePath(voided.ID) + "/restore", `"1"`, http.StatusPreconditionFailed},
		{"a purchase that is not voided", purchasePath(live.ID) + "/restore", `"1"`, http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, s.sendJSON(http.MethodPost, tt.target, s.secret, "", tt.ifMatch), tt.want)
		})
	}
	if got, err := s.purchases.Get(t.Context(), live.ID); err != nil || got.Version != 1 {
		t.Errorf("purchase = version %d (%v), want it unchanged", got.Version, err)
	}
	if got, err := s.purchases.Get(t.Context(), voided.ID); err != nil || got.Version != 2 || got.VoidedAt.IsZero() {
		t.Errorf("voided purchase = %+v (%v), want it still voided at version 2", got, err)
	}
}

func TestRestorePurchaseTwiceIsRefused(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 1, "1.00")
	if _, err := s.purchases.Void(t.Context(), s.actor(), p.ID, 1); err != nil {
		t.Fatal(err)
	}

	readJSON(t, s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/restore", s.secret, "", `"2"`))
	readProblem(t, s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/restore", s.secret, "", `"2"`), http.StatusPreconditionFailed)
	readProblem(t, s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/restore", s.secret, "", `"3"`), http.StatusConflict)
}

func TestRestorePurchaseNamesAnArchivedItem(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 1, "1.00")
	if _, err := s.purchases.Void(t.Context(), s.actor(), p.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
		t.Fatal(err)
	}

	rec := s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/restore", s.secret, "", `"2"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines: Item %d (A-1) is archived; unarchive it first.", s.a.ID)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if got, err := s.purchases.Get(t.Context(), p.ID); err != nil || got.Version != 2 || got.VoidedAt.IsZero() {
		t.Errorf("purchase = %+v (%v), want it still voided and unchanged", got, err)
	}
}

func TestListPurchasesPagesNewestFirstThroughEveryPurchase(t *testing.T) {
	s := newShop(t)
	var ids []int64
	for range 5 {
		ids = append(ids, s.buy(s.a, 1, "1.00").ID)
	}
	slices.Reverse(ids)

	target := "/api/v1/purchases?limit=2"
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

	row := readJSON(t, s.get("/api/v1/purchases?limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	wantFields := []string{"created_at", "id", "line_count", "made_by", "reference", "returned", "supplier", "total", "voided_at"}
	if keys := slices.Sorted(maps.Keys(row)); !slices.Equal(keys, wantFields) {
		t.Errorf("row fields = %v, want %v", keys, wantFields)
	}
	if row["line_count"] != 1.0 || row["total"] != "1.00" || row["returned"] != "0.00" || row["made_by"] != float64(s.root().ID) {
		t.Errorf("row = %v", row)
	}
}

func TestListPurchasesRowCarriesWhatWasReturned(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 5, "3.00")
	s.returnUnits(p, 2)
	row := readJSON(t, s.get("/api/v1/purchases?limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	if row["id"] != float64(p.ID) || row["total"] != "15.00" || row["returned"] != "6.00" {
		t.Errorf("row = %v, want purchase %d with total 15.00 and returned 6.00", row, p.ID)
	}
}

func TestListPurchasesRowOfAVoidedPurchaseKeepsItsLinesAndTotal(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 5, "3.00")
	if _, err := s.purchases.Void(t.Context(), s.actor(), p.ID, 1); err != nil {
		t.Fatal(err)
	}
	row := readJSON(t, s.get("/api/v1/purchases?voided=include&limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	if row["id"] != float64(p.ID) || row["voided_at"] == nil || row["line_count"] != 1.0 || row["total"] != "15.00" {
		t.Errorf("row = %v, want the voided purchase %d with the 1 line and 15.00 it held", row, p.ID)
	}
}

func TestListPurchasesFilters(t *testing.T) {
	s := newShop(t)
	ann := s.user("ann")
	annSecret, _ := s.token(ann, auth.ScopeReadWrite)
	first := readCreated(t, s.post(s.secret, fmt.Sprintf(
		`{"supplier":"Acme_Co","reference":"INV-1","lines":[{"item_id":%d,"quantity":1,"unit_cost":"1"}]}`, s.a.ID), ""))
	second := readCreated(t, s.post(annSecret, fmt.Sprintf(
		`{"note":"Fruit 100%%","lines":[{"item_id":%d,"quantity":1,"unit_cost":"1"}]}`, s.b.ID), ""))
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
		{"a search in the supplier", "q=acme_", []int64{firstID}},
		{"a search where _ is not a wildcard", "q=acme-co", nil},
		{"a search in the reference", "q=inv-1", []int64{firstID}},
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
			rows := readJSON(t, s.get("/api/v1/purchases?"+tt.query, s.secret))["items"].([]any)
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
		body := readJSON(t, s.get("/api/v1/purchases?limit=1&from="+today, s.secret))
		next, _ := body["next"].(string)
		if !strings.Contains(next, "from="+today) || !strings.Contains(next, "limit=1") || !strings.Contains(next, "cursor=") {
			t.Errorf("next = %q, want the filter, the limit and a cursor", next)
		}
	})
}

func TestListPurchasesRefusesWhatItCannotRead(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 1, "1.00")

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
			readProblem(t, s.get("/api/v1/purchases?"+query, s.secret), http.StatusBadRequest)
		})
	}
	if rows := readJSON(t, s.get("/api/v1/purchases?q="+strings.Repeat("x", 200), s.secret))["items"].([]any); len(rows) != 0 {
		t.Errorf("a 200-character search found %v", rows)
	}
}

func TestListPurchasesWithNoneIsAnEmptyList(t *testing.T) {
	s := newShop(t)
	body := readJSON(t, s.get("/api/v1/purchases", s.secret))
	items, ok := body["items"].([]any)
	if !ok || len(items) != 0 {
		t.Errorf("items = %v, want []", body["items"])
	}
	if _, ok := body["next"]; ok {
		t.Error("an empty list has a next page")
	}
}

func TestPurchaseCursor(t *testing.T) {
	row := ledger.PurchaseRow{ID: 17, CreatedAt: time.UnixMilli(1_700_000_123_456)}
	got, ok := decodeDocumentCursor(purchaseCursor(row))
	if !ok || got.ID != 17 || got.CreatedAt.UnixMilli() != 1_700_000_123_456 {
		t.Errorf("decode = %+v, %v; want the row's position", got, ok)
	}
	for _, bad := range []string{"", "!!!", encodeCursor(5), encodeParts("1", "0"), encodeParts("0", "1"),
		encodeParts("1", "2", "3"), encodeParts("1", "-2"), encodeParts("x", "2"), encodeParts("1125899906842625", "2"),
		purchaseCursor(row) + "="} {
		if got, ok := decodeDocumentCursor(bad); ok {
			t.Errorf("decode(%q) = %+v, want it refused", bad, got)
		}
	}
}
