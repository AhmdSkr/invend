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

// refundFields are the keys every refund body has.
var refundFields = []string{
	"created_at", "id", "lines", "made_by", "note", "sale_id", "total",
	"updated_at", "version", "voided_at", "voided_by",
}

// refundRowFields are the keys every row of a list of refunds has.
var refundRowFields = []string{
	"created_at", "id", "line_count", "made_by", "note", "sale_id", "total",
	"units", "version", "voided_at",
}

func refundPath(id int64) string {
	return "/api/v1/refunds/" + itoa(id)
}

// postRefund sends body to create a refund with key as its Idempotency-Key
// unless key is empty.
func (f *fixture) postRefund(secret, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/refunds", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return f.serve(r)
}

// oneRefundLine is a refund of one line of a sale.
func oneRefundLine(saleID, lineNo, quantity int64) string {
	return fmt.Sprintf(`{"sale_id":%d,"lines":[{"sale_line_no":%d,"quantity":%d}]}`, saleID, lineNo, quantity)
}

// editRefundLine is the body that replaces a refund with one line.
func editRefundLine(lineNo, quantity int64) string {
	return fmt.Sprintf(`{"note":"","lines":[{"sale_line_no":%d,"quantity":%d}]}`, lineNo, quantity)
}

// refundUnits stores a refund of quantity units of line 1 of sale straight
// through the store.
func (s shop) refundUnits(sale ledger.Sale, quantity int64) ledger.Refund {
	s.t.Helper()
	refund, _, err := s.refunds.Create(s.t.Context(), s.actor(), "", ledger.NewRefund{
		SaleID: sale.ID,
		Note:   "damaged",
		Lines:  []ledger.NewRefundLine{{SaleLineNo: 1, Quantity: quantity}},
	})
	if err != nil {
		s.t.Fatalf("create refund: %v", err)
	}
	return refund
}

// refunded is item A bought 10, sold 3 at 20.00, of which 2 are refunded.
type refunded struct {
	shop
	sale   ledger.Sale
	refund ledger.Refund
}

func newRefunded(t *testing.T) refunded {
	t.Helper()
	s := newShop(t)
	s.buy(s.a, 10, "10.00")
	sale := s.sell(s.a, 3, "20.00")
	return refunded{shop: s, sale: sale, refund: s.refundUnits(sale, 2)}
}

func TestRefundRoutesNeedAToken(t *testing.T) {
	w := newRefunded(t)
	readOnly, _ := w.token(w.root(), auth.ScopeRead)

	for _, route := range []string{
		"GET /api/v1/refunds",
		"POST /api/v1/refunds",
		"GET " + refundPath(w.refund.ID),
		"PUT " + refundPath(w.refund.ID),
		"POST " + refundPath(w.refund.ID) + "/void",
		"GET " + refundPath(w.refund.ID) + "/versions",
		"GET " + refundPath(w.refund.ID) + "/versions/1",
		"GET " + salePath(w.sale.ID) + "/refunds",
	} {
		method, target, _ := strings.Cut(route, " ")
		t.Run("no token "+route, func(t *testing.T) {
			r := httptest.NewRequest(method, target, strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			readProblem(t, w.serve(r), http.StatusUnauthorized)
		})
	}

	t.Run("a read token cannot write", func(t *testing.T) {
		rec := w.postRefund(readOnly, oneRefundLine(w.sale.ID, 1, 1), "")
		readProblem(t, rec, http.StatusForbidden)
		if got := rec.Header().Get("WWW-Authenticate"); !strings.Contains(got, "insufficient_scope") {
			t.Errorf("WWW-Authenticate = %q, want insufficient_scope", got)
		}
		for _, rec := range []*httptest.ResponseRecorder{
			w.sendJSON(http.MethodPut, refundPath(w.refund.ID), readOnly, editRefundLine(1, 1), `"1"`),
			w.sendJSON(http.MethodPost, refundPath(w.refund.ID)+"/void", readOnly, "", `"1"`),
		} {
			readProblem(t, rec, http.StatusForbidden)
		}
		got, err := w.refunds.Get(t.Context(), w.refund.ID)
		if err != nil || got.Version != 1 || got.Total != w.refund.Total {
			t.Errorf("refund = version %d (%v), want it unchanged", got.Version, err)
		}
		if rows, err := w.refunds.ListForSale(t.Context(), w.sale.ID); err != nil || len(rows) != 1 {
			t.Errorf("%d refunds (%v), want the one made before", len(rows), err)
		}
	})
	t.Run("a read token reads", func(t *testing.T) {
		for _, target := range []string{
			"/api/v1/refunds",
			refundPath(w.refund.ID),
			refundPath(w.refund.ID) + "/versions",
			refundPath(w.refund.ID) + "/versions/1",
			salePath(w.sale.ID) + "/refunds",
		} {
			if rec := w.get(target, readOnly); rec.Code != http.StatusOK {
				t.Errorf("GET %s = %d, want 200", target, rec.Code)
			}
		}
	})
	t.Run("no route patches or removes a refund", func(t *testing.T) {
		for _, method := range []string{http.MethodPatch, http.MethodDelete, http.MethodPost} {
			rec := w.sendJSON(method, refundPath(w.refund.ID), w.secret, `{}`, `"1"`)
			readProblem(t, rec, http.StatusMethodNotAllowed)
		}
	})
}

func TestCreateRefundNoteHoldsLineBreaksAndTabsButNoOtherControlCharacter(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "10.00")
	sale := s.sell(s.a, 3, "20.00")
	send := func(note string) *httptest.ResponseRecorder {
		return s.postRefund(s.secret, fmt.Sprintf(`{"sale_id":%d,"note":"%s","lines":[{"sale_line_no":1,"quantity":1}]}`, sale.ID, note), "")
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

func TestCreateRefundAnswers201WithTheRefund(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "10.00")
	sale := s.sell(s.a, 3, "20.00")

	rec := s.postRefund(s.secret, fmt.Sprintf(
		`{"sale_id":%d,"note":"  damaged  ","lines":[{"sale_line_no":1,"quantity":2}]}`, sale.ID), "")
	body := readCreated(t, rec)

	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, refundFields) {
		t.Errorf("fields = %v, want %v", got, refundFields)
	}
	if got := costKeys(body); len(got) != 0 {
		t.Errorf("the refund shows %v, want no cost", got)
	}
	id := int64(body["id"].(float64))
	if got := rec.Header().Get("Location"); got != refundPath(id) {
		t.Errorf("Location = %q, want %q", got, refundPath(id))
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
		"line_no": 1.0, "sale_line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 2.0,
		"unit_price": "20.00", "line_total": "40.00",
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 || fmt.Sprint(lines[0]) != fmt.Sprint(wantLine) {
		t.Errorf("lines = %v, want %v", lines, wantLine)
	}
	if body["sale_id"] != float64(sale.ID) || body["note"] != "damaged" || body["total"] != "40.00" ||
		body["voided_at"] != nil || body["version"] != 1.0 || body["made_by"] != float64(s.root().ID) {
		t.Errorf("refund = %v", body)
	}
	for _, field := range []string{"created_at", "updated_at"} {
		if got, _ := body[field].(string); !utcSecond.MatchString(got) {
			t.Errorf("%s = %q, want an RFC 3339 UTC time", field, body[field])
		}
	}
	if read := readJSON(t, s.get(refundPath(id), s.secret)); fmt.Sprint(read) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the create answered, %v", read, body)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 9.0 {
		t.Errorf("stock = %v, want the 2 units back, 9 in all", stock)
	}
}

func TestCreateRefundRefusesBadBodies(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	sale := s.sell(s.a, 3, "2.00")
	good := oneRefundLine(sale.ID, 1, 1)

	tests := []struct {
		name        string
		contentType string
		body        string
		want        int
	}{
		{"not json", "text/plain", good, http.StatusUnsupportedMediaType},
		{"empty", "application/json", "", http.StatusBadRequest},
		{"an array", "application/json", `[]`, http.StatusBadRequest},
		{"an unknown field", "application/json", `{"sale_id":1,"lines":[],"cost":"1.00"}`, http.StatusBadRequest},
		{"a line with an item", "application/json", fmt.Sprintf(`{"sale_id":%d,"lines":[{"item_id":1,"quantity":1}]}`, sale.ID), http.StatusBadRequest},
		{"a string quantity", "application/json", fmt.Sprintf(`{"sale_id":%d,"lines":[{"sale_line_no":1,"quantity":"1"}]}`, sale.ID), http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/refunds", strings.NewReader(tt.body))
			r.Header.Set("Authorization", "Bearer "+s.secret)
			r.Header.Set("Content-Type", tt.contentType)
			readProblem(t, s.serve(r), tt.want)
		})
	}
	if rows, err := s.refunds.ListForSale(t.Context(), sale.ID); err != nil || len(rows) != 0 {
		t.Errorf("%d refunds (%v), want none stored", len(rows), err)
	}
}

func TestCreateRefundReportsEveryBadField(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	s.buy(s.b, 5, "1.00")
	sale, _, err := s.sales.Create(t.Context(), s.actor(), "", ledger.NewSale{Lines: []ledger.NewSaleLine{
		{ItemID: s.a.ID, Quantity: 3, UnitPrice: "2.00"},
		{ItemID: s.b.ID, Quantity: 1, UnitPrice: "2.00"},
	}})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		body string
		want []string
	}{
		{"a quantity above what is left", oneRefundLine(sale.ID, 1, 4), []string{"/lines/0/quantity"}},
		{"a quantity of 0", oneRefundLine(sale.ID, 1, 0), []string{"/lines/0/quantity"}},
		{"an unknown sale line", oneRefundLine(sale.ID, 9, 1), []string{"/lines/0/sale_line_no"}},
		{"no lines", fmt.Sprintf(`{"sale_id":%d,"lines":[]}`, sale.ID), []string{"/lines"}},
		{"a repeated line", fmt.Sprintf(
			`{"sale_id":%d,"lines":[{"sale_line_no":1,"quantity":1},{"sale_line_no":1,"quantity":1}]}`, sale.ID),
			[]string{"/lines/1/sale_line_no"}},
		{"a note over its length", fmt.Sprintf(`{"sale_id":%d,"note":%q,"lines":[{"sale_line_no":1,"quantity":1}]}`,
			sale.ID, strings.Repeat("n", 501)), []string{"/note"}},
		{"several together", fmt.Sprintf(
			`{"sale_id":%d,"note":%q,"lines":[{"sale_line_no":1,"quantity":9},{"sale_line_no":7,"quantity":1}]}`,
			sale.ID, strings.Repeat("n", 501)), []string{"/note", "/lines/0/quantity", "/lines/1/sale_line_no"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readFieldErrors(t, s.postRefund(s.secret, tt.body, ""))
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
	if rows, err := s.refunds.ListForSale(t.Context(), sale.ID); err != nil || len(rows) != 0 {
		t.Errorf("%d refunds (%v), want none stored", len(rows), err)
	}
}

func TestCreateRefundOfAnUnknownSaleIsRefusedAtItsSale(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	sale := s.sell(s.a, 3, "2.00")

	got := readFieldErrors(t, s.postRefund(s.secret, oneRefundLine(sale.ID+99, 1, 1), ""))
	if _, ok := got["/sale_id"]; !ok || len(got) != 1 {
		t.Errorf("errors = %v, want exactly one at /sale_id", got)
	}
}

func TestCreateRefundOfAVoidedSaleIsRefused(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	sale := s.sell(s.a, 3, "2.00")
	if _, err := s.sales.Void(t.Context(), s.actor(), sale.ID, 1); err != nil {
		t.Fatal(err)
	}
	readProblem(t, s.postRefund(s.secret, oneRefundLine(sale.ID, 1, 1), ""), http.StatusConflict)
}

func TestCreateRefundNamesAnArchivedItem(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "1.00")
	sale := s.sell(s.a, 3, "2.00")
	if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
		t.Fatal(err)
	}

	rec := s.postRefund(s.secret, oneRefundLine(sale.ID, 1, 1), "")
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines/0/sale_line_no: Item %d (A-1) is archived; unarchive it first.", s.a.ID)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestCreateRefundRepliesToARepeatedIdempotencyKey(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "1.00")
	sale := s.sell(s.a, 5, "5.00")
	body := oneRefundLine(sale.ID, 1, 2)

	first := s.postRefund(s.secret, body, "key-1")
	created := readCreated(t, first)
	if got := first.Header().Get("Idempotent-Replayed"); got != "" {
		t.Errorf("Idempotent-Replayed = %q on the first, want none", got)
	}

	again := s.postRefund(s.secret, body, "key-1")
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
	if rows, err := s.refunds.ListForSale(t.Context(), sale.ID); err != nil || len(rows) != 1 {
		t.Errorf("%d refunds (%v), want 1, made once", len(rows), err)
	}

	t.Run("the same key for another request", func(t *testing.T) {
		readProblem(t, s.postRefund(s.secret, oneRefundLine(sale.ID, 1, 3), "key-1"), http.StatusUnprocessableEntity)
	})
	t.Run("a bad key", func(t *testing.T) {
		readProblem(t, s.postRefund(s.secret, body, strings.Repeat("k", 65)), http.StatusBadRequest)
	})
	t.Run("a refused request keeps no key", func(t *testing.T) {
		readFieldErrors(t, s.postRefund(s.secret, oneRefundLine(sale.ID, 1, 0), "key-2"))
		rec := s.postRefund(s.secret, oneRefundLine(sale.ID, 1, 1), "key-2")
		readCreated(t, rec)
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
	})
}

func TestGetRefundShowsEveryField(t *testing.T) {
	w := newRefunded(t)

	rec := w.get(refundPath(w.refund.ID), w.secret)
	body := readJSON(t, rec)
	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, refundFields) {
		t.Errorf("fields = %v, want %v", got, refundFields)
	}
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	if body["id"] != float64(w.refund.ID) || body["sale_id"] != float64(w.sale.ID) || body["note"] != "damaged" ||
		body["total"] != "40.00" {
		t.Errorf("refund = %v", body)
	}
	if got := costKeys(body); len(got) != 0 {
		t.Errorf("the refund shows %v, want no cost", got)
	}
}

func TestGetRefundAnswers404ForAnythingUnknown(t *testing.T) {
	w := newRefunded(t)

	for _, target := range []string{
		"/api/v1/refunds/99",
		"/api/v1/refunds/0",
		"/api/v1/refunds/01",
		"/api/v1/refunds/x",
		"/api/v1/sales/99/refunds",
		"/api/v1/refunds/99/versions",
		"/api/v1/refunds/99/versions/1",
		refundPath(w.refund.ID) + "/versions/2",
		refundPath(w.refund.ID) + "/versions/0",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, w.get(target, w.secret), http.StatusNotFound)
		})
	}
}

func TestGetVoidedRefundKeepsItsLinesAndTotal(t *testing.T) {
	w := newRefunded(t)
	rec := w.sendJSON(http.MethodPost, refundPath(w.refund.ID)+"/void", w.secret, "", `"1"`)
	body := readJSON(t, rec)
	read := readJSON(t, w.get(refundPath(w.refund.ID), w.secret))

	for _, got := range []map[string]any{body, read} {
		lines, _ := got["lines"].([]any)
		if len(lines) != 1 || lines[0].(map[string]any)["quantity"] != 2.0 {
			t.Errorf("lines = %v, want the line the void removed", got["lines"])
		}
		if got["total"] != "40.00" || got["version"] != 2.0 {
			t.Errorf("refund = %v, want the total it held and version 2", got)
		}
		if at, _ := got["voided_at"].(string); !utcSecond.MatchString(at) {
			t.Errorf("voided_at = %v, want an RFC 3339 UTC time", got["voided_at"])
		}
	}
}

func TestGetVoidedRefundShowsOnlyTheLinesItsVoidRemoved(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "10.00")
	s.buy(s.b, 10, "10.00")
	sale, _, err := s.sales.Create(t.Context(), s.actor(), "", ledger.NewSale{Lines: []ledger.NewSaleLine{
		{ItemID: s.a.ID, Quantity: 3, UnitPrice: "20.00"}, {ItemID: s.b.ID, Quantity: 3, UnitPrice: "20.00"},
	}})
	if err != nil {
		t.Fatalf("create sale: %v", err)
	}
	refund, _, err := s.refunds.Create(t.Context(), s.actor(), "", ledger.NewRefund{SaleID: sale.ID, Lines: []ledger.NewRefundLine{
		{SaleLineNo: 1, Quantity: 2}, {SaleLineNo: 2, Quantity: 1},
	}})
	if err != nil {
		t.Fatalf("create refund: %v", err)
	}
	// The edit removes line 2, then the void removes line 1.
	if _, err := s.refunds.Edit(t.Context(), s.actor(), refund.ID, 1, ledger.EditRefund{Lines: []ledger.NewRefundLine{{SaleLineNo: 1, Quantity: 2}}}); err != nil {
		t.Fatalf("edit refund: %v", err)
	}
	voided := readJSON(t, s.sendJSON(http.MethodPost, refundPath(refund.ID)+"/void", s.secret, "", `"2"`))
	// Both removals land in the same millisecond.
	for _, q := range []string{
		"DROP TRIGGER refund_lines_version_must_rise",
		"UPDATE refund_lines SET removed_at = (SELECT voided_at FROM refunds WHERE id = refund_id)",
	} {
		if _, err := s.db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	read := readJSON(t, s.get(refundPath(refund.ID), s.secret))

	for _, got := range []map[string]any{voided, read} {
		lines, _ := got["lines"].([]any)
		if len(lines) != 1 || lines[0].(map[string]any)["quantity"] != 2.0 {
			t.Errorf("lines = %v, want only the line the void removed", got["lines"])
		}
		if got["total"] != "40.00" || got["version"] != 3.0 {
			t.Errorf("refund = %v, want the total it held and version 3", got)
		}
	}
}

func TestListRefundsPagesNewestFirstThroughEveryRefund(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "1.00")
	sale := s.sell(s.a, 5, "5.00")
	var ids []int64
	for range 3 {
		ids = append(ids, s.refundUnits(sale, 1).ID)
	}

	first := readJSON(t, s.get("/api/v1/refunds?limit=2", s.secret))
	items, _ := first["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["id"] != float64(ids[2]) || items[1].(map[string]any)["id"] != float64(ids[1]) {
		t.Fatalf("first page = %v, want refunds %d and %d", items, ids[2], ids[1])
	}
	if got := slices.Sorted(maps.Keys(items[0].(map[string]any))); !slices.Equal(got, refundRowFields) {
		t.Errorf("row fields = %v, want %v", got, refundRowFields)
	}
	next, _ := first["next"].(string)
	if !strings.HasPrefix(next, "/api/v1/refunds?") {
		t.Fatalf("next = %q, want the path of the next page", next)
	}
	last := readJSON(t, s.get(next, s.secret))
	items, _ = last["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != float64(ids[0]) {
		t.Errorf("last page = %v, want refund %d", items, ids[0])
	}
	if _, ok := last["next"]; ok {
		t.Errorf("the last page has next = %v", last["next"])
	}
	row := items[0].(map[string]any)
	if row["line_count"] != 1.0 || row["units"] != 1.0 || row["total"] != "5.00" || row["note"] != "damaged" {
		t.Errorf("row = %v", row)
	}
}

func TestListRefundsFilters(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 10, "1.00")
	one := s.sell(s.a, 3, "5.00")
	two := s.sell(s.a, 3, "5.00")
	live := s.refundUnits(one, 1)
	voided := s.refundUnits(two, 1)
	if _, err := s.refunds.Void(t.Context(), s.actor(), voided.ID, 1); err != nil {
		t.Fatal(err)
	}
	other := s.refundUnits(two, 1)

	tests := []struct {
		name  string
		query string
		want  []int64
	}{
		{"voided ones are hidden", "", []int64{other.ID, live.ID}},
		{"a sale", "?sale_id=" + itoa(one.ID), []int64{live.ID}},
		{"a sale with its voided ones", "?sale_id=" + itoa(two.ID) + "&voided=include", []int64{other.ID, voided.ID}},
		{"every one", "?voided=include", []int64{other.ID, voided.ID, live.ID}},
		{"an unknown sale", "?sale_id=99", []int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, _ := readJSON(t, s.get("/api/v1/refunds"+tt.query, s.secret))["items"].([]any)
			got := []int64{}
			for _, row := range rows {
				got = append(got, int64(row.(map[string]any)["id"].(float64)))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("refunds = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestListRefundsRefusesWhatItCannotRead(t *testing.T) {
	s := newShop(t)

	for _, query := range []string{
		"?sale_id=x",
		"?sale_id=0",
		"?sale_id=01",
		"?sale_id=1&sale_id=2",
		"?voided=yes",
		"?voided=include&voided=include",
		"?limit=0",
		"?cursor=x",
		"?%zz",
	} {
		t.Run(query, func(t *testing.T) {
			readProblem(t, s.get("/api/v1/refunds"+query, s.secret), http.StatusBadRequest)
		})
	}
	t.Run("none is an empty list", func(t *testing.T) {
		body := readJSON(t, s.get("/api/v1/refunds", s.secret))
		if items, ok := body["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("items = %v, want []", body["items"])
		}
	})
}

func TestListSaleRefundsPagesNewestFirstWithVoidedOnes(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 12, "1.00")
	sale := s.sell(s.a, 8, "5.00")
	other := s.sell(s.a, 2, "5.00")
	var ids []int64
	for _, units := range []int64{1, 2, 1, 1, 1} {
		ids = append(ids, s.refundUnits(sale, units).ID)
	}
	if _, err := s.refunds.Void(t.Context(), s.actor(), ids[1], 1); err != nil {
		t.Fatal(err)
	}
	s.refundUnits(other, 1)
	path := salePath(sale.ID) + "/refunds"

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
		if got := slices.Sorted(maps.Keys(row)); !slices.Equal(got, refundRowFields) {
			t.Errorf("row fields = %v, want %v", got, refundRowFields)
		}
		if row["voided_at"] == nil || row["units"] != 2.0 || row["total"] != "10.00" || row["version"] != 2.0 {
			t.Errorf("voided row = %v, want what it held, voided", row)
		}
		if got := costKeys(body); len(got) != 0 {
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
	t.Run("an unknown sale is 404", func(t *testing.T) {
		readProblem(t, s.get(salePath(sale.ID+99)+"/refunds", s.secret), http.StatusNotFound)
	})
	t.Run("a sale with none is an empty list", func(t *testing.T) {
		empty := readJSON(t, s.get(salePath(s.sell(s.a, 1, "1.00").ID)+"/refunds", s.secret))
		if items, ok := empty["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("items = %v, want []", empty["items"])
		}
	})
}

func TestPutRefundAnswers200WithTheEditedRefund(t *testing.T) {
	w := newRefunded(t)

	rec := w.sendJSON(http.MethodPut, refundPath(w.refund.ID), w.secret, editRefundLine(1, 3), `"1"`)
	raw := rec.Body.String()
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"2"` {
		t.Errorf("ETag = %q, want %q", got, `"2"`)
	}
	if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, refundFields) {
		t.Errorf("fields = %v, want %v", got, refundFields)
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["quantity"] != 3.0 {
		t.Errorf("lines = %v, want the one line at 3", lines)
	}
	if body["total"] != "60.00" || body["version"] != 2.0 || body["note"] != nil {
		t.Errorf("refund = %v", body)
	}
	if strings.Contains(raw, "cost") {
		t.Errorf("the answer %s speaks of a cost", raw)
	}
	if read := readJSON(t, w.get(refundPath(w.refund.ID), w.secret)); fmt.Sprint(read) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the edit answered, %v", read, body)
	}
}

func TestPutRefundThatChangesNothingKeepsItsVersion(t *testing.T) {
	w := newRefunded(t)

	rec := w.sendJSON(http.MethodPut, refundPath(w.refund.ID), w.secret,
		`{"note":"damaged","lines":[{"sale_line_no":1,"quantity":2}]}`, `"1"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("ETag = %q, want %q", got, `"1"`)
	}
	if body["version"] != 1.0 || body["total"] != "40.00" {
		t.Errorf("refund = %v, want it as it was", body)
	}
}

func TestPutRefundAnswersTheFirstCheckThatFails(t *testing.T) {
	w := newRefunded(t)
	voided := w.refundUnits(w.sale, 1)
	if _, err := w.refunds.Void(t.Context(), w.actor(), voided.ID, 1); err != nil {
		t.Fatal(err)
	}
	good := editRefundLine(1, 1)

	tests := []struct {
		name    string
		target  string
		body    string
		ifMatch string
		want    int
	}{
		{"no If-Match", refundPath(w.refund.ID), good, "", http.StatusPreconditionRequired},
		{"a list of tags", refundPath(w.refund.ID), good, `"1", "2"`, http.StatusPreconditionRequired},
		{"If-Match first, before the body", refundPath(w.refund.ID), `[]`, "", http.StatusPreconditionRequired},
		{"a bad body", refundPath(w.refund.ID), `[]`, `"1"`, http.StatusBadRequest},
		{"a body with a sale", refundPath(w.refund.ID), fmt.Sprintf(`{"sale_id":%d,"lines":[]}`, w.sale.ID), `"1"`, http.StatusBadRequest},
		{"an unknown refund", refundPath(w.refund.ID + 99), good, `"1"`, http.StatusNotFound},
		{"a stale tag", refundPath(w.refund.ID), good, `"9"`, http.StatusPreconditionFailed},
		{"a voided refund", refundPath(voided.ID), good, `"2"`, http.StatusConflict},
		{"bad values", refundPath(w.refund.ID), editRefundLine(1, 0), `"1"`, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, w.sendJSON(http.MethodPut, tt.target, w.secret, tt.body, tt.ifMatch), tt.want)
		})
	}
	if got, err := w.refunds.Get(t.Context(), w.refund.ID); err != nil || got.Version != 1 {
		t.Errorf("refund = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestPutRefundReportsBadQuantities(t *testing.T) {
	w := newRefunded(t)

	// 3 sold and 2 refunded: the refund itself may take all 3, but not 4.
	got := readFieldErrors(t, w.sendJSON(http.MethodPut, refundPath(w.refund.ID), w.secret, editRefundLine(1, 4), `"1"`))
	if _, ok := got["/lines/0/quantity"]; !ok || len(got) != 1 {
		t.Errorf("errors = %v, want one at /lines/0/quantity", got)
	}
	got = readFieldErrors(t, w.sendJSON(http.MethodPut, refundPath(w.refund.ID), w.secret, `{"lines":[]}`, `"1"`))
	if _, ok := got["/lines"]; !ok || len(got) != 1 {
		t.Errorf("errors = %v, want one at /lines", got)
	}
}

func TestPutRefundNamesAShortfallByItemAndDate(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 5, "10.00")
	sale := s.sell(s.a, 3, "20.00")
	refund := s.refundUnits(sale, 2)
	// 5 bought, 3 sold, 2 back: 4 on hand, all sold again after the refund.
	again := s.sell(s.a, 4, "20.00")
	day := again.CreatedAt.UTC().Format(time.RFC3339)

	rec := s.sendJSON(http.MethodPut, refundPath(refund.ID), s.secret, editRefundLine(1, 1), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines: Item %d (A-1): stock would fall to -1 pcs on %s.", s.a.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if got, err := s.refunds.Get(t.Context(), refund.ID); err != nil || got.Version != 1 {
		t.Errorf("refund = version %d (%v), want it unchanged", got.Version, err)
	}

	t.Run("a void is refused the same way", func(t *testing.T) {
		rec := s.sendJSON(http.MethodPost, refundPath(refund.ID)+"/void", s.secret, "", `"1"`)
		got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
		want := []string{fmt.Sprintf("/lines: Item %d (A-1): stock would fall to -2 pcs on %s.", s.a.ID, day)}
		if !slices.Equal(got, want) {
			t.Errorf("errors = %q, want %q", got, want)
		}
	})
}

func TestVoidRefundAnswers200WithTheVoidedRefund(t *testing.T) {
	w := newRefunded(t)

	rec := w.sendJSON(http.MethodPost, refundPath(w.refund.ID)+"/void", w.secret, "", `"1"`)
	raw := rec.Body.String()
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
	if strings.Contains(raw, "cost") {
		t.Errorf("the answer %s speaks of a cost", raw)
	}
	if stock := readJSON(t, w.get(itemPath(w.a.ID)+"/stock", w.secret)); stock["quantity"] != 7.0 {
		t.Errorf("stock = %v, want the 2 units out again, 7 in all", stock)
	}
	sale := readJSON(t, w.get(salePath(w.sale.ID), w.secret))
	lines, _ := sale["lines"].([]any)
	if lines[0].(map[string]any)["refunded"] != 0.0 {
		t.Errorf("sale lines = %v, want nothing refunded", lines)
	}
}

func TestVoidRefundAnswersTheFirstCheckThatFails(t *testing.T) {
	w := newRefunded(t)
	id := refundPath(w.refund.ID) + "/void"

	readProblem(t, w.sendJSON(http.MethodPost, id, w.secret, "", ""), http.StatusPreconditionRequired)
	readProblem(t, w.sendJSON(http.MethodPost, refundPath(w.refund.ID+99)+"/void", w.secret, "", `"1"`), http.StatusNotFound)
	readProblem(t, w.sendJSON(http.MethodPost, id, w.secret, "", `"9"`), http.StatusPreconditionFailed)
	readJSON(t, w.sendJSON(http.MethodPost, id, w.secret, "", `"1"`))
	readProblem(t, w.sendJSON(http.MethodPost, id, w.secret, "", `"1"`), http.StatusPreconditionFailed)
	readProblem(t, w.sendJSON(http.MethodPost, id, w.secret, "", `"2"`), http.StatusConflict)
}

func TestGetSaleCarriesItsRefunds(t *testing.T) {
	w := newRefunded(t)
	voided := w.refundUnits(w.sale, 1)
	if _, err := w.refunds.Void(t.Context(), w.actor(), voided.ID, 1); err != nil {
		t.Fatal(err)
	}

	body := readJSON(t, w.get(salePath(w.sale.ID), w.secret))
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["refunded"] != 2.0 {
		t.Errorf("lines = %v, want 2 refunded", lines)
	}
	refunds, _ := body["refunds"].([]any)
	if len(refunds) != 2 {
		t.Fatalf("refunds = %v, want 2", body["refunds"])
	}
	live := refunds[0].(map[string]any)
	if got := slices.Sorted(maps.Keys(live)); !slices.Equal(got, []string{"id", "lines", "version", "voided_at"}) {
		t.Errorf("refund keys = %v", got)
	}
	wantLines := []any{map[string]any{"sale_line_no": 1.0, "quantity": 2.0}}
	if live["id"] != float64(w.refund.ID) || live["version"] != 1.0 || live["voided_at"] != nil ||
		fmt.Sprint(live["lines"]) != fmt.Sprint(wantLines) {
		t.Errorf("live refund = %v", live)
	}
	gone := refunds[1].(map[string]any)
	wantLines = []any{map[string]any{"sale_line_no": 1.0, "quantity": 1.0}}
	if gone["id"] != float64(voided.ID) || gone["version"] != 2.0 || gone["voided_at"] == nil ||
		fmt.Sprint(gone["lines"]) != fmt.Sprint(wantLines) {
		t.Errorf("voided refund = %v, want the line it held", gone)
	}
	if got := costKeys(body); len(got) != 0 {
		t.Errorf("the sale shows %v, want no cost", got)
	}

	t.Run("a sale with none has an empty list", func(t *testing.T) {
		bare := readJSON(t, w.get(salePath(w.sell(w.a, 1, "1.00").ID), w.secret))
		if refunds, ok := bare["refunds"].([]any); !ok || len(refunds) != 0 {
			t.Errorf("refunds = %v, want []", bare["refunds"])
		}
	})
}

func TestPutSaleNeverTakesRefundsAndStaysAboveWhatIsRefunded(t *testing.T) {
	w := newRefunded(t)
	sale := salePath(w.sale.ID)

	t.Run("refunds are refused as an unknown field", func(t *testing.T) {
		body := fmt.Sprintf(`{"refunds":[],"lines":[{"item_id":%d,"quantity":3,"unit_price":"20.00"}]}`, w.a.ID)
		readProblem(t, w.sendJSON(http.MethodPut, sale, w.secret, body, `"2"`), http.StatusBadRequest)
	})
	t.Run("a line's refunded is refused too", func(t *testing.T) {
		body := fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":3,"unit_price":"20.00","refunded":2}]}`, w.a.ID)
		readProblem(t, w.sendJSON(http.MethodPut, sale, w.secret, body, `"2"`), http.StatusBadRequest)
	})
	t.Run("a quantity below what is refunded", func(t *testing.T) {
		rec := w.sendJSON(http.MethodPut, sale, w.secret, oneSaleLine(w.a, 1, "20.00"), `"2"`)
		got := readFieldErrors(t, rec)
		if _, ok := got["/lines/0/quantity"]; !ok || len(got) != 1 {
			t.Errorf("errors = %v, want one at /lines/0/quantity", got)
		}
	})
	t.Run("a quantity at what is refunded", func(t *testing.T) {
		rec := w.sendJSON(http.MethodPut, sale, w.secret, oneSaleLine(w.a, 2, "20.00"), `"2"`)
		body := readJSON(t, rec)
		lines, _ := body["lines"].([]any)
		if len(lines) != 1 || lines[0].(map[string]any)["refunded"] != 2.0 {
			t.Errorf("lines = %v, want 2 refunded", lines)
		}
		if _, ok := body["refunds"]; ok {
			t.Errorf("the edit answered refunds, which it never reads")
		}
	})
}

func TestRefundBodiesNeverShowACost(t *testing.T) {
	w := newRefunded(t)
	voided := w.refundUnits(w.sale, 1)
	if _, err := w.refunds.Void(t.Context(), w.actor(), voided.ID, 1); err != nil {
		t.Fatal(err)
	}

	for _, target := range []string{
		"/api/v1/refunds?voided=include",
		refundPath(w.refund.ID),
		refundPath(voided.ID),
		salePath(w.sale.ID),
		salePath(w.sale.ID) + "/refunds",
	} {
		t.Run(target, func(t *testing.T) {
			rec := w.get(target, w.secret)
			var body any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("body %q: %v", rec.Body, err)
			}
			if got := costKeys(body); len(got) != 0 {
				t.Errorf("%s shows %v, want no cost", target, got)
			}
		})
	}
}
