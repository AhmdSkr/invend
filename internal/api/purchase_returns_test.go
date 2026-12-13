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
	"github.com/AhmdSkr/invend/internal/ledger"
)

// purchaseReturnFields are the keys every return body has.
var purchaseReturnFields = []string{
	"created_at", "id", "lines", "made_by", "note", "purchase_id", "total",
	"updated_at", "version", "voided_at", "voided_by",
}

// purchaseReturnRowFields are the keys every row of a list of returns has.
var purchaseReturnRowFields = []string{
	"created_at", "id", "line_count", "made_by", "note", "purchase_id", "total",
	"units", "version", "voided_at",
}

func purchaseReturnPath(id int64) string {
	return "/api/v1/purchase-returns/" + itoa(id)
}

// otherCostKeys returns every key in v, at any depth, that speaks of a cost
// other than the unit_cost of a return's line.
func otherCostKeys(v any) []string {
	return slices.DeleteFunc(costKeys(v), func(key string) bool { return key == "unit_cost" })
}

// postPurchaseReturn sends body to create a return with key as its
// Idempotency-Key unless key is empty.
func (f *fixture) postPurchaseReturn(secret, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/purchase-returns", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return f.serve(r)
}

// oneReturnLine is a return of one line of a purchase.
func oneReturnLine(purchaseID, lineNo, quantity int64) string {
	return fmt.Sprintf(`{"purchase_id":%d,"lines":[{"purchase_line_no":%d,"quantity":%d}]}`, purchaseID, lineNo, quantity)
}

// editReturnLine is the body that replaces a return with one line.
func editReturnLine(lineNo, quantity int64) string {
	return fmt.Sprintf(`{"note":"","lines":[{"purchase_line_no":%d,"quantity":%d}]}`, lineNo, quantity)
}

// returnUnits stores a return of quantity units of line 1 of purchase
// straight through the store.
func (s shop) returnUnits(purchase ledger.Purchase, quantity int64) ledger.PurchaseReturn {
	s.t.Helper()
	ret, _, err := s.purchaseReturns.Create(s.t.Context(), s.actor(), "", ledger.NewPurchaseReturn{
		PurchaseID: purchase.ID,
		Note:       "damaged",
		Lines:      []ledger.NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: quantity}},
	})
	if err != nil {
		s.t.Fatalf("create return: %v", err)
	}
	return ret
}

// returned is item A bought 10 at 10.00, of which 2 are sent back.
type returned struct {
	shop
	purchase ledger.Purchase
	ret      ledger.PurchaseReturn
}

func newReturned(t *testing.T) returned {
	t.Helper()
	s := newShop(t)
	purchase := s.buy(s.a, 10, "10.00")
	return returned{shop: s, purchase: purchase, ret: s.returnUnits(purchase, 2)}
}

func TestPurchaseReturnRoutesNeedAToken(t *testing.T) {
	w := newReturned(t)
	readOnly, _ := w.token(w.root(), auth.ScopeRead)

	for _, route := range []string{
		"GET /api/v1/purchase-returns",
		"POST /api/v1/purchase-returns",
		"GET " + purchaseReturnPath(w.ret.ID),
		"PUT " + purchaseReturnPath(w.ret.ID),
		"POST " + purchaseReturnPath(w.ret.ID) + "/void",
		"GET " + purchaseReturnPath(w.ret.ID) + "/versions",
		"GET " + purchaseReturnPath(w.ret.ID) + "/versions/1",
		"GET " + purchasePath(w.purchase.ID) + "/returns",
	} {
		method, target, _ := strings.Cut(route, " ")
		t.Run("no token "+route, func(t *testing.T) {
			r := httptest.NewRequest(method, target, strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			readProblem(t, w.serve(r), http.StatusUnauthorized)
		})
	}

	t.Run("a read token cannot write", func(t *testing.T) {
		rec := w.postPurchaseReturn(readOnly, oneReturnLine(w.purchase.ID, 1, 1), "")
		readProblem(t, rec, http.StatusForbidden)
		if got := rec.Header().Get("WWW-Authenticate"); !strings.Contains(got, "insufficient_scope") {
			t.Errorf("WWW-Authenticate = %q, want insufficient_scope", got)
		}
		for _, rec := range []*httptest.ResponseRecorder{
			w.sendJSON(http.MethodPut, purchaseReturnPath(w.ret.ID), readOnly, editReturnLine(1, 1), `"1"`),
			w.sendJSON(http.MethodPost, purchaseReturnPath(w.ret.ID)+"/void", readOnly, "", `"1"`),
		} {
			readProblem(t, rec, http.StatusForbidden)
		}
		got, err := w.purchaseReturns.Get(t.Context(), w.ret.ID)
		if err != nil || got.Version != 1 || got.Total != w.ret.Total {
			t.Errorf("return = version %d (%v), want it unchanged", got.Version, err)
		}
		if rows, err := w.purchaseReturns.ListForPurchase(t.Context(), w.purchase.ID); err != nil || len(rows) != 1 {
			t.Errorf("%d returns (%v), want the one made before", len(rows), err)
		}
	})
	t.Run("a read token reads", func(t *testing.T) {
		for _, target := range []string{
			"/api/v1/purchase-returns",
			purchaseReturnPath(w.ret.ID),
			purchaseReturnPath(w.ret.ID) + "/versions",
			purchaseReturnPath(w.ret.ID) + "/versions/1",
			purchasePath(w.purchase.ID) + "/returns",
		} {
			if rec := w.get(target, readOnly); rec.Code != http.StatusOK {
				t.Errorf("GET %s = %d, want 200", target, rec.Code)
			}
		}
	})
	t.Run("no route patches or removes a return", func(t *testing.T) {
		for _, method := range []string{http.MethodPatch, http.MethodDelete, http.MethodPost} {
			rec := w.sendJSON(method, purchaseReturnPath(w.ret.ID), w.secret, `{}`, `"1"`)
			readProblem(t, rec, http.StatusMethodNotAllowed)
		}
	})
}

func TestCreatePurchaseReturnNoteHoldsLineBreaksAndTabsButNoOtherControlCharacter(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 10, "10.00")
	send := func(note string) *httptest.ResponseRecorder {
		return s.postPurchaseReturn(s.secret, fmt.Sprintf(`{"purchase_id":%d,"note":"%s","lines":[{"purchase_line_no":1,"quantity":1}]}`, purchase.ID, note), "")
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

func TestCreatePurchaseReturnAnswers201WithTheReturn(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 10, "10.00")

	rec := s.postPurchaseReturn(s.secret, fmt.Sprintf(
		`{"purchase_id":%d,"note":"  damaged  ","lines":[{"purchase_line_no":1,"quantity":2}]}`, purchase.ID), "")
	body := readCreated(t, rec)

	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, purchaseReturnFields) {
		t.Errorf("fields = %v, want %v", got, purchaseReturnFields)
	}
	if got := otherCostKeys(body); len(got) != 0 {
		t.Errorf("the return shows %v, want no cost but unit_cost", got)
	}
	id := int64(body["id"].(float64))
	if got := rec.Header().Get("Location"); got != purchaseReturnPath(id) {
		t.Errorf("Location = %q, want %q", got, purchaseReturnPath(id))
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
	wantLine := map[string]any{
		"line_no": 1.0, "purchase_line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 2.0,
		"unit_cost": "10.00", "line_total": "20.00",
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 || fmt.Sprint(lines[0]) != fmt.Sprint(wantLine) {
		t.Errorf("lines = %v, want %v", lines, wantLine)
	}
	if body["purchase_id"] != float64(purchase.ID) || body["note"] != "damaged" || body["total"] != "20.00" ||
		body["voided_at"] != nil || body["version"] != 1.0 || body["made_by"] != float64(s.root().ID) {
		t.Errorf("return = %v", body)
	}
	for _, field := range []string{"created_at", "updated_at"} {
		if got, _ := body[field].(string); !utcSecond.MatchString(got) {
			t.Errorf("%s = %q, want an RFC 3339 UTC time", field, body[field])
		}
	}
	if read := readJSON(t, s.get(purchaseReturnPath(id), s.secret)); fmt.Sprint(read) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the create answered, %v", read, body)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 8.0 {
		t.Errorf("stock = %v, want the 2 units gone, 8 in all", stock)
	}
}

func TestCreatePurchaseReturnRefusesBadBodies(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 5, "1.00")
	good := oneReturnLine(purchase.ID, 1, 1)

	tests := []struct {
		name        string
		contentType string
		body        string
		want        int
	}{
		{"not json", "text/plain", good, http.StatusUnsupportedMediaType},
		{"empty", "application/json", "", http.StatusBadRequest},
		{"an array", "application/json", `[]`, http.StatusBadRequest},
		{"an unknown field", "application/json", `{"purchase_id":1,"lines":[],"cost":"1.00"}`, http.StatusBadRequest},
		{"a line with an item", "application/json", fmt.Sprintf(`{"purchase_id":%d,"lines":[{"item_id":1,"quantity":1}]}`, purchase.ID), http.StatusBadRequest},
		{"a line with a cost", "application/json", fmt.Sprintf(`{"purchase_id":%d,"lines":[{"purchase_line_no":1,"quantity":1,"unit_cost":"1"}]}`, purchase.ID), http.StatusBadRequest},
		{"a string quantity", "application/json", fmt.Sprintf(`{"purchase_id":%d,"lines":[{"purchase_line_no":1,"quantity":"1"}]}`, purchase.ID), http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/purchase-returns", strings.NewReader(tt.body))
			r.Header.Set("Authorization", "Bearer "+s.secret)
			r.Header.Set("Content-Type", tt.contentType)
			readProblem(t, s.serve(r), tt.want)
		})
	}
	if rows, err := s.purchaseReturns.ListForPurchase(t.Context(), purchase.ID); err != nil || len(rows) != 0 {
		t.Errorf("%d returns (%v), want none stored", len(rows), err)
	}
}

func TestCreatePurchaseReturnOfAnUnknownPurchaseIsRefusedAtItsPurchase(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 3, "2.00")

	got := readFieldErrors(t, s.postPurchaseReturn(s.secret, oneReturnLine(purchase.ID+99, 1, 1), ""))
	if _, ok := got["/purchase_id"]; !ok || len(got) != 1 {
		t.Errorf("errors = %v, want exactly one at /purchase_id", got)
	}
}

func TestCreatePurchaseReturnReportsEveryBadField(t *testing.T) {
	s := newShop(t)
	purchase, _, err := s.purchases.Create(t.Context(), s.actor(), "", ledger.NewPurchase{Lines: []ledger.NewLine{
		{ItemID: s.a.ID, Quantity: 3, UnitCost: "2.00"},
		{ItemID: s.b.ID, Quantity: 1, UnitCost: "2.00"},
	}})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		body string
		want []string
	}{
		{"a quantity above what is left", oneReturnLine(purchase.ID, 1, 4), []string{"/lines/0/quantity"}},
		{"a quantity of 0", oneReturnLine(purchase.ID, 1, 0), []string{"/lines/0/quantity"}},
		{"an unknown purchase line", oneReturnLine(purchase.ID, 9, 1), []string{"/lines/0/purchase_line_no"}},
		{"no lines", fmt.Sprintf(`{"purchase_id":%d,"lines":[]}`, purchase.ID), []string{"/lines"}},
		{"a repeated line", fmt.Sprintf(
			`{"purchase_id":%d,"lines":[{"purchase_line_no":1,"quantity":1},{"purchase_line_no":1,"quantity":1}]}`, purchase.ID),
			[]string{"/lines/1/purchase_line_no"}},
		{"a note over its length", fmt.Sprintf(`{"purchase_id":%d,"note":%q,"lines":[{"purchase_line_no":1,"quantity":1}]}`,
			purchase.ID, strings.Repeat("n", 501)), []string{"/note"}},
		{"several together", fmt.Sprintf(
			`{"purchase_id":%d,"note":%q,"lines":[{"purchase_line_no":1,"quantity":9},{"purchase_line_no":7,"quantity":1}]}`,
			purchase.ID, strings.Repeat("n", 501)), []string{"/note", "/lines/0/quantity", "/lines/1/purchase_line_no"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readFieldErrors(t, s.postPurchaseReturn(s.secret, tt.body, ""))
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
	if rows, err := s.purchaseReturns.ListForPurchase(t.Context(), purchase.ID); err != nil || len(rows) != 0 {
		t.Errorf("%d returns (%v), want none stored", len(rows), err)
	}
}

func TestCreatePurchaseReturnOfAVoidedPurchaseIsRefused(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 5, "1.00")
	if _, err := s.purchases.Void(t.Context(), s.actor(), purchase.ID, 1); err != nil {
		t.Fatal(err)
	}
	readProblem(t, s.postPurchaseReturn(s.secret, oneReturnLine(purchase.ID, 1, 1), ""), http.StatusConflict)
}

func TestCreatePurchaseReturnNamesAnArchivedItem(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 5, "1.00")
	if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
		t.Fatal(err)
	}

	rec := s.postPurchaseReturn(s.secret, oneReturnLine(purchase.ID, 1, 1), "")
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines/0/purchase_line_no: Item %d (A-1) is archived; unarchive it first.", s.a.ID)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestCreatePurchaseReturnNamesAShortfallByItemAndDate(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 5, "10.00")
	// The 5 bought are all sold before the second purchase, so units of the
	// first can't be sent back: it would leave the sale short.
	sale := s.sell(s.a, 5, "20.00")
	s.buy(s.a, 5, "10.00")
	day := sale.CreatedAt.UTC().Format(time.RFC3339)

	rec := s.postPurchaseReturn(s.secret, oneReturnLine(purchase.ID, 1, 2), "")
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines: Item %d (A-1): stock would fall to -2 pcs on %s.", s.a.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if rows, err := s.purchaseReturns.ListForPurchase(t.Context(), purchase.ID); err != nil || len(rows) != 0 {
		t.Errorf("%d returns (%v), want none stored", len(rows), err)
	}
}

func TestCreatePurchaseReturnRepliesToARepeatedIdempotencyKey(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 10, "1.00")
	body := oneReturnLine(purchase.ID, 1, 2)

	first := s.postPurchaseReturn(s.secret, body, "key-1")
	created := readCreated(t, first)
	if got := first.Header().Get("Idempotent-Replayed"); got != "" {
		t.Errorf("Idempotent-Replayed = %q on the first, want none", got)
	}

	again := s.postPurchaseReturn(s.secret, body, "key-1")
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
	if rows, err := s.purchaseReturns.ListForPurchase(t.Context(), purchase.ID); err != nil || len(rows) != 1 {
		t.Errorf("%d returns (%v), want 1, made once", len(rows), err)
	}

	t.Run("the same key for another request", func(t *testing.T) {
		readProblem(t, s.postPurchaseReturn(s.secret, oneReturnLine(purchase.ID, 1, 3), "key-1"), http.StatusUnprocessableEntity)
	})
	t.Run("a bad key", func(t *testing.T) {
		readProblem(t, s.postPurchaseReturn(s.secret, body, strings.Repeat("k", 65)), http.StatusBadRequest)
	})
	t.Run("a refused request keeps no key", func(t *testing.T) {
		readFieldErrors(t, s.postPurchaseReturn(s.secret, oneReturnLine(purchase.ID, 1, 0), "key-2"))
		rec := s.postPurchaseReturn(s.secret, oneReturnLine(purchase.ID, 1, 1), "key-2")
		readCreated(t, rec)
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
	})
}

func TestGetPurchaseReturnShowsEveryField(t *testing.T) {
	w := newReturned(t)

	rec := w.get(purchaseReturnPath(w.ret.ID), w.secret)
	body := readJSON(t, rec)
	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, purchaseReturnFields) {
		t.Errorf("fields = %v, want %v", got, purchaseReturnFields)
	}
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	if body["id"] != float64(w.ret.ID) || body["purchase_id"] != float64(w.purchase.ID) || body["note"] != "damaged" ||
		body["total"] != "20.00" {
		t.Errorf("return = %v", body)
	}
	if got := otherCostKeys(body); len(got) != 0 {
		t.Errorf("the return shows %v, want no cost but unit_cost", got)
	}
}

func TestGetPurchaseReturnAnswers404ForAnythingUnknown(t *testing.T) {
	w := newReturned(t)

	for _, target := range []string{
		"/api/v1/purchase-returns/99",
		"/api/v1/purchase-returns/0",
		"/api/v1/purchase-returns/01",
		"/api/v1/purchase-returns/x",
		"/api/v1/purchases/99/returns",
		"/api/v1/purchase-returns/99/versions",
		"/api/v1/purchase-returns/99/versions/1",
		purchaseReturnPath(w.ret.ID) + "/versions/2",
		purchaseReturnPath(w.ret.ID) + "/versions/0",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, w.get(target, w.secret), http.StatusNotFound)
		})
	}
}

func TestGetVoidedPurchaseReturnKeepsItsLinesAndTotal(t *testing.T) {
	w := newReturned(t)
	rec := w.sendJSON(http.MethodPost, purchaseReturnPath(w.ret.ID)+"/void", w.secret, "", `"1"`)
	body := readJSON(t, rec)
	read := readJSON(t, w.get(purchaseReturnPath(w.ret.ID), w.secret))

	for _, got := range []map[string]any{body, read} {
		lines, _ := got["lines"].([]any)
		if len(lines) != 1 || lines[0].(map[string]any)["quantity"] != 2.0 {
			t.Errorf("lines = %v, want the line the void removed", got["lines"])
		}
		if got["total"] != "20.00" || got["version"] != 2.0 {
			t.Errorf("return = %v, want the total it held and version 2", got)
		}
		if at, _ := got["voided_at"].(string); !utcSecond.MatchString(at) {
			t.Errorf("voided_at = %v, want an RFC 3339 UTC time", got["voided_at"])
		}
	}
}

func TestGetVoidedPurchaseReturnShowsOnlyTheLinesItsVoidRemoved(t *testing.T) {
	s := newShop(t)
	purchase, _, err := s.purchases.Create(t.Context(), s.actor(), "", ledger.NewPurchase{Lines: []ledger.NewLine{
		{ItemID: s.a.ID, Quantity: 10, UnitCost: "10.00"}, {ItemID: s.b.ID, Quantity: 10, UnitCost: "10.00"},
	}})
	if err != nil {
		t.Fatalf("create purchase: %v", err)
	}
	ret, _, err := s.purchaseReturns.Create(t.Context(), s.actor(), "", ledger.NewPurchaseReturn{PurchaseID: purchase.ID, Lines: []ledger.NewPurchaseReturnLine{
		{PurchaseLineNo: 1, Quantity: 2}, {PurchaseLineNo: 2, Quantity: 1},
	}})
	if err != nil {
		t.Fatalf("create return: %v", err)
	}
	// The edit removes line 2, then the void removes line 1.
	if _, err := s.purchaseReturns.Edit(t.Context(), s.actor(), ret.ID, 1, ledger.EditPurchaseReturn{Lines: []ledger.NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}}}); err != nil {
		t.Fatalf("edit return: %v", err)
	}
	voided := readJSON(t, s.sendJSON(http.MethodPost, purchaseReturnPath(ret.ID)+"/void", s.secret, "", `"2"`))
	// Both removals land in the same millisecond.
	for _, q := range []string{
		"DROP TRIGGER purchase_return_lines_version_must_rise",
		"UPDATE purchase_return_lines SET removed_at = (SELECT voided_at FROM purchase_returns WHERE id = purchase_return_id)",
	} {
		if _, err := s.db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	read := readJSON(t, s.get(purchaseReturnPath(ret.ID), s.secret))

	for _, got := range []map[string]any{voided, read} {
		lines, _ := got["lines"].([]any)
		if len(lines) != 1 || lines[0].(map[string]any)["quantity"] != 2.0 {
			t.Errorf("lines = %v, want only the line the void removed", got["lines"])
		}
		if got["total"] != "20.00" || got["version"] != 3.0 {
			t.Errorf("return = %v, want the total it held and version 3", got)
		}
	}
}

func TestListPurchaseReturnsPagesNewestFirstThroughEveryReturn(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 10, "1.00")
	var ids []int64
	for range 3 {
		ids = append(ids, s.returnUnits(purchase, 1).ID)
	}

	first := readJSON(t, s.get("/api/v1/purchase-returns?limit=2", s.secret))
	items, _ := first["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["id"] != float64(ids[2]) || items[1].(map[string]any)["id"] != float64(ids[1]) {
		t.Fatalf("first page = %v, want returns %d and %d", items, ids[2], ids[1])
	}
	if got := slices.Sorted(maps.Keys(items[0].(map[string]any))); !slices.Equal(got, purchaseReturnRowFields) {
		t.Errorf("row fields = %v, want %v", got, purchaseReturnRowFields)
	}
	next, _ := first["next"].(string)
	if !strings.HasPrefix(next, "/api/v1/purchase-returns?") {
		t.Fatalf("next = %q, want the path of the next page", next)
	}
	last := readJSON(t, s.get(next, s.secret))
	items, _ = last["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != float64(ids[0]) {
		t.Errorf("last page = %v, want return %d", items, ids[0])
	}
	if _, ok := last["next"]; ok {
		t.Errorf("the last page has next = %v", last["next"])
	}
	row := items[0].(map[string]any)
	if row["line_count"] != 1.0 || row["units"] != 1.0 || row["total"] != "1.00" || row["note"] != "damaged" {
		t.Errorf("row = %v", row)
	}
}

func TestListPurchaseReturnsFilters(t *testing.T) {
	s := newShop(t)
	one := s.buy(s.a, 5, "1.00")
	two := s.buy(s.a, 5, "1.00")
	live := s.returnUnits(one, 1)
	voided := s.returnUnits(two, 1)
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(), voided.ID, 1); err != nil {
		t.Fatal(err)
	}
	other := s.returnUnits(two, 1)

	tests := []struct {
		name  string
		query string
		want  []int64
	}{
		{"voided ones are hidden", "", []int64{other.ID, live.ID}},
		{"a purchase", "?purchase_id=" + itoa(one.ID), []int64{live.ID}},
		{"a purchase with its voided ones", "?purchase_id=" + itoa(two.ID) + "&voided=include", []int64{other.ID, voided.ID}},
		{"every one", "?voided=include", []int64{other.ID, voided.ID, live.ID}},
		{"an unknown purchase", "?purchase_id=99", []int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, _ := readJSON(t, s.get("/api/v1/purchase-returns"+tt.query, s.secret))["items"].([]any)
			got := []int64{}
			for _, row := range rows {
				got = append(got, int64(row.(map[string]any)["id"].(float64)))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("returns = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestListPurchaseReturnsRefusesWhatItCannotRead(t *testing.T) {
	s := newShop(t)

	for _, query := range []string{
		"?purchase_id=x",
		"?purchase_id=0",
		"?purchase_id=01",
		"?purchase_id=1&purchase_id=2",
		"?voided=yes",
		"?voided=include&voided=include",
		"?limit=0",
		"?cursor=x",
		"?%zz",
	} {
		t.Run(query, func(t *testing.T) {
			readProblem(t, s.get("/api/v1/purchase-returns"+query, s.secret), http.StatusBadRequest)
		})
	}
	t.Run("none is an empty list", func(t *testing.T) {
		body := readJSON(t, s.get("/api/v1/purchase-returns", s.secret))
		if items, ok := body["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("items = %v, want []", body["items"])
		}
	})
}

func TestListReturnsOfPurchasePagesNewestFirstWithVoidedOnes(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 12, "1.00")
	other := s.buy(s.a, 5, "1.00")
	var ids []int64
	for _, units := range []int64{1, 2, 1, 1, 1} {
		ids = append(ids, s.returnUnits(purchase, units).ID)
	}
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(), ids[1], 1); err != nil {
		t.Fatal(err)
	}
	s.returnUnits(other, 1)
	path := purchasePath(purchase.ID) + "/returns"

	t.Run("newest first with the voided one", func(t *testing.T) {
		body := readJSON(t, s.get(path, s.secret))
		rows, _ := body["items"].([]any)
		var got []float64
		for _, row := range rows {
			got = append(got, row.(map[string]any)["id"].(float64))
		}
		want := []float64{float64(ids[4]), float64(ids[3]), float64(ids[2]), float64(ids[1]), float64(ids[0])}
		if !slices.Equal(got, want) {
			t.Fatalf("ids = %v, want %v", got, want)
		}
		if _, ok := body["next"]; ok {
			t.Errorf("next = %v, want the list whole", body["next"])
		}
		row := rows[3].(map[string]any)
		if got := slices.Sorted(maps.Keys(row)); !slices.Equal(got, purchaseReturnRowFields) {
			t.Errorf("row fields = %v, want %v", got, purchaseReturnRowFields)
		}
		if row["voided_at"] == nil || row["units"] != 2.0 || row["total"] != "2.00" || row["version"] != 2.0 {
			t.Errorf("voided row = %v, want what it held, voided", row)
		}
		if got := otherCostKeys(body); len(got) != 0 {
			t.Errorf("the list shows %v, want no cost", got)
		}
	})
	t.Run("pages follow next without repeats or gaps", func(t *testing.T) {
		first := readJSON(t, s.get(path+"?limit=2", s.secret))
		items, _ := first["items"].([]any)
		if len(items) != 2 {
			t.Fatalf("first page = %v, want two rows", items)
		}
		var got []float64
		for _, row := range items {
			got = append(got, row.(map[string]any)["id"].(float64))
		}
		next, _ := first["next"].(string)
		if !strings.HasPrefix(next, path+"?") {
			t.Fatalf("next = %q, want the path of the next page", next)
		}
		for next != "" {
			body := readJSON(t, s.get(next, s.secret))
			rows, _ := body["items"].([]any)
			for _, row := range rows {
				got = append(got, row.(map[string]any)["id"].(float64))
			}
			next, _ = body["next"].(string)
		}
		want := []float64{float64(ids[4]), float64(ids[3]), float64(ids[2]), float64(ids[1]), float64(ids[0])}
		if !slices.Equal(got, want) {
			t.Errorf("ids over the pages = %v, want %v", got, want)
		}
	})
	t.Run("a query that can't be read is 400", func(t *testing.T) {
		for _, query := range []string{"?limit=0", "?limit=x", "?cursor=x", "?%zz"} {
			readProblem(t, s.get(path+query, s.secret), http.StatusBadRequest)
		}
	})
	t.Run("an unknown purchase is 404", func(t *testing.T) {
		readProblem(t, s.get(purchasePath(purchase.ID+99)+"/returns", s.secret), http.StatusNotFound)
	})
	t.Run("a purchase with none is an empty list", func(t *testing.T) {
		empty := readJSON(t, s.get(purchasePath(s.buy(s.a, 1, "1.00").ID)+"/returns", s.secret))
		if items, ok := empty["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("items = %v, want []", empty["items"])
		}
	})
}

func TestPutPurchaseReturnAnswers200WithTheEditedReturn(t *testing.T) {
	w := newReturned(t)

	rec := w.sendJSON(http.MethodPut, purchaseReturnPath(w.ret.ID), w.secret, editReturnLine(1, 3), `"1"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"2"` {
		t.Errorf("ETag = %q, want %q", got, `"2"`)
	}
	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, purchaseReturnFields) {
		t.Errorf("fields = %v, want %v", got, purchaseReturnFields)
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["quantity"] != 3.0 {
		t.Errorf("lines = %v, want the one line at 3", lines)
	}
	if body["total"] != "30.00" || body["version"] != 2.0 || body["note"] != nil {
		t.Errorf("return = %v", body)
	}
	if got := otherCostKeys(body); len(got) != 0 {
		t.Errorf("the answer shows %v, want no cost but unit_cost", got)
	}
	if read := readJSON(t, w.get(purchaseReturnPath(w.ret.ID), w.secret)); fmt.Sprint(read) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the edit answered, %v", read, body)
	}
}

func TestPutPurchaseReturnThatChangesNothingKeepsItsVersion(t *testing.T) {
	w := newReturned(t)

	rec := w.sendJSON(http.MethodPut, purchaseReturnPath(w.ret.ID), w.secret,
		`{"note":"damaged","lines":[{"purchase_line_no":1,"quantity":2}]}`, `"1"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	if body["version"] != 1.0 || body["total"] != "20.00" {
		t.Errorf("return = %v, want it as it was", body)
	}
}

func TestPutPurchaseReturnAnswersTheFirstCheckThatFails(t *testing.T) {
	w := newReturned(t)
	voided := w.returnUnits(w.purchase, 1)
	if _, err := w.purchaseReturns.Void(t.Context(), w.actor(), voided.ID, 1); err != nil {
		t.Fatal(err)
	}
	good := editReturnLine(1, 1)

	tests := []struct {
		name    string
		target  string
		body    string
		ifMatch string
		want    int
	}{
		{"no If-Match", purchaseReturnPath(w.ret.ID), good, "", http.StatusPreconditionRequired},
		{"a list of tags", purchaseReturnPath(w.ret.ID), good, `"1", "2"`, http.StatusPreconditionRequired},
		{"If-Match first, before the body", purchaseReturnPath(w.ret.ID), `[]`, "", http.StatusPreconditionRequired},
		{"a bad body", purchaseReturnPath(w.ret.ID), `[]`, `"1"`, http.StatusBadRequest},
		{"a body with a purchase", purchaseReturnPath(w.ret.ID), fmt.Sprintf(`{"purchase_id":%d,"lines":[]}`, w.purchase.ID), `"1"`, http.StatusBadRequest},
		{"an unknown return", purchaseReturnPath(w.ret.ID + 99), good, `"1"`, http.StatusNotFound},
		{"a stale tag", purchaseReturnPath(w.ret.ID), good, `"9"`, http.StatusPreconditionFailed},
		{"a voided return", purchaseReturnPath(voided.ID), good, `"2"`, http.StatusConflict},
		{"bad values", purchaseReturnPath(w.ret.ID), editReturnLine(1, 0), `"1"`, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, w.sendJSON(http.MethodPut, tt.target, w.secret, tt.body, tt.ifMatch), tt.want)
		})
	}
	if got, err := w.purchaseReturns.Get(t.Context(), w.ret.ID); err != nil || got.Version != 1 {
		t.Errorf("return = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestPutPurchaseReturnReportsBadQuantities(t *testing.T) {
	w := newReturned(t)

	// 10 bought and 2 sent back: the return itself may take all 10, but not 11.
	got := readFieldErrors(t, w.sendJSON(http.MethodPut, purchaseReturnPath(w.ret.ID), w.secret, editReturnLine(1, 11), `"1"`))
	if _, ok := got["/lines/0/quantity"]; !ok || len(got) != 1 {
		t.Errorf("errors = %v, want one at /lines/0/quantity", got)
	}
	got = readFieldErrors(t, w.sendJSON(http.MethodPut, purchaseReturnPath(w.ret.ID), w.secret, `{"lines":[]}`, `"1"`))
	if _, ok := got["/lines"]; !ok || len(got) != 1 {
		t.Errorf("errors = %v, want one at /lines", got)
	}
}

func TestPutPurchaseReturnNamesAShortfallByItemAndDate(t *testing.T) {
	s := newShop(t)
	purchase := s.buy(s.a, 5, "10.00")
	ret := s.returnUnits(purchase, 1)
	// 5 bought, 1 sent back: 4 on hand, all sold after the return.
	sale := s.sell(s.a, 4, "20.00")
	day := sale.CreatedAt.UTC().Format(time.RFC3339)

	rec := s.sendJSON(http.MethodPut, purchaseReturnPath(ret.ID), s.secret, editReturnLine(1, 2), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines: Item %d (A-1): stock would fall to -1 pcs on %s.", s.a.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if got, err := s.purchaseReturns.Get(t.Context(), ret.ID); err != nil || got.Version != 1 {
		t.Errorf("return = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestVoidPurchaseReturnAnswers200WithTheVoidedReturn(t *testing.T) {
	w := newReturned(t)

	rec := w.sendJSON(http.MethodPost, purchaseReturnPath(w.ret.ID)+"/void", w.secret, "", `"1"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"2"` {
		t.Errorf("ETag = %q, want %q", got, `"2"`)
	}
	if got, _ := body["voided_at"].(string); !utcSecond.MatchString(got) {
		t.Errorf("voided_at = %v, want an RFC 3339 UTC time", body["voided_at"])
	}
	if body["voided_by"] != float64(w.root().ID) {
		t.Errorf("voided_by = %v, want the user who voided it, %d", body["voided_by"], w.root().ID)
	}
	if got := otherCostKeys(body); len(got) != 0 {
		t.Errorf("the answer shows %v, want no cost but unit_cost", got)
	}
	if stock := readJSON(t, w.get(itemPath(w.a.ID)+"/stock", w.secret)); stock["quantity"] != 10.0 {
		t.Errorf("stock = %v, want the 2 units back, 10 in all", stock)
	}
	purchase := readJSON(t, w.get(purchasePath(w.purchase.ID), w.secret))
	lines, _ := purchase["lines"].([]any)
	if lines[0].(map[string]any)["returned"] != 0.0 {
		t.Errorf("purchase lines = %v, want nothing returned", lines)
	}
}

func TestVoidPurchaseReturnAnswersTheFirstCheckThatFails(t *testing.T) {
	w := newReturned(t)
	id := purchaseReturnPath(w.ret.ID) + "/void"

	readProblem(t, w.sendJSON(http.MethodPost, id, w.secret, "", ""), http.StatusPreconditionRequired)
	readProblem(t, w.sendJSON(http.MethodPost, purchaseReturnPath(w.ret.ID+99)+"/void", w.secret, "", `"1"`), http.StatusNotFound)
	readProblem(t, w.sendJSON(http.MethodPost, id, w.secret, "", `"9"`), http.StatusPreconditionFailed)
	readJSON(t, w.sendJSON(http.MethodPost, id, w.secret, "", `"1"`))
	readProblem(t, w.sendJSON(http.MethodPost, id, w.secret, "", `"1"`), http.StatusPreconditionFailed)
	readProblem(t, w.sendJSON(http.MethodPost, id, w.secret, "", `"2"`), http.StatusConflict)
}

func TestGetPurchaseCarriesItsReturns(t *testing.T) {
	w := newReturned(t)
	voided := w.returnUnits(w.purchase, 1)
	if _, err := w.purchaseReturns.Void(t.Context(), w.actor(), voided.ID, 1); err != nil {
		t.Fatal(err)
	}

	body := readJSON(t, w.get(purchasePath(w.purchase.ID), w.secret))
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["returned"] != 2.0 {
		t.Errorf("lines = %v, want 2 returned", lines)
	}
	returns, _ := body["returns"].([]any)
	if len(returns) != 2 {
		t.Fatalf("returns = %v, want 2", body["returns"])
	}
	live := returns[0].(map[string]any)
	if got := slices.Sorted(maps.Keys(live)); !slices.Equal(got, []string{"id", "lines", "version", "voided_at"}) {
		t.Errorf("return keys = %v", got)
	}
	wantLines := []any{map[string]any{"purchase_line_no": 1.0, "quantity": 2.0}}
	if live["id"] != float64(w.ret.ID) || live["version"] != 1.0 || live["voided_at"] != nil ||
		fmt.Sprint(live["lines"]) != fmt.Sprint(wantLines) {
		t.Errorf("live return = %v", live)
	}
	gone := returns[1].(map[string]any)
	wantLines = []any{map[string]any{"purchase_line_no": 1.0, "quantity": 1.0}}
	if gone["id"] != float64(voided.ID) || gone["version"] != 2.0 || gone["voided_at"] == nil ||
		fmt.Sprint(gone["lines"]) != fmt.Sprint(wantLines) {
		t.Errorf("voided return = %v, want the line it held", gone)
	}

	t.Run("a purchase with none has an empty list", func(t *testing.T) {
		bare := readJSON(t, w.get(purchasePath(w.buy(w.a, 1, "1.00").ID), w.secret))
		if returns, ok := bare["returns"].([]any); !ok || len(returns) != 0 {
			t.Errorf("returns = %v, want []", bare["returns"])
		}
	})
}

func TestPutPurchaseNeverTakesReturnsAndStaysAboveWhatIsReturned(t *testing.T) {
	w := newReturned(t)
	purchase := purchasePath(w.purchase.ID)

	t.Run("returns are refused as an unknown field", func(t *testing.T) {
		body := fmt.Sprintf(`{"returns":[],"lines":[{"item_id":%d,"quantity":10,"unit_cost":"10.00"}]}`, w.a.ID)
		readProblem(t, w.sendJSON(http.MethodPut, purchase, w.secret, body, `"2"`), http.StatusBadRequest)
	})
	t.Run("a line's returned is refused too", func(t *testing.T) {
		body := fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":10,"unit_cost":"10.00","returned":2}]}`, w.a.ID)
		readProblem(t, w.sendJSON(http.MethodPut, purchase, w.secret, body, `"2"`), http.StatusBadRequest)
	})
	t.Run("a quantity below what is returned", func(t *testing.T) {
		rec := w.sendJSON(http.MethodPut, purchase, w.secret, oneLine(w.a, 1, "10.00"), `"2"`)
		got := readFieldErrors(t, rec)
		if _, ok := got["/lines/0/quantity"]; !ok || len(got) != 1 {
			t.Errorf("errors = %v, want one at /lines/0/quantity", got)
		}
	})
	t.Run("a quantity at what is returned", func(t *testing.T) {
		rec := w.sendJSON(http.MethodPut, purchase, w.secret, oneLine(w.a, 2, "10.00"), `"2"`)
		body := readJSON(t, rec)
		lines, _ := body["lines"].([]any)
		if len(lines) != 1 || lines[0].(map[string]any)["returned"] != 2.0 {
			t.Errorf("lines = %v, want 2 returned", lines)
		}
		if _, ok := body["returns"]; ok {
			t.Errorf("the edit answered returns, which it never reads")
		}
	})
}

func TestPurchaseReturnBodiesShowNoCostButTheUnitCost(t *testing.T) {
	w := newReturned(t)
	voided := w.returnUnits(w.purchase, 1)
	if _, err := w.purchaseReturns.Void(t.Context(), w.actor(), voided.ID, 1); err != nil {
		t.Fatal(err)
	}

	for _, target := range []string{
		"/api/v1/purchase-returns?voided=include",
		purchaseReturnPath(w.ret.ID),
		purchaseReturnPath(voided.ID),
		purchasePath(w.purchase.ID) + "/returns",
	} {
		t.Run(target, func(t *testing.T) {
			rec := w.get(target, w.secret)
			var body any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("body %q: %v", rec.Body, err)
			}
			if got := otherCostKeys(body); len(got) != 0 {
				t.Errorf("%s shows %v, want no cost but unit_cost", target, got)
			}
		})
	}
}
