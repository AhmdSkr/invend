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

// stocktakeFields are the keys every stocktake body has.
var stocktakeFields = []string{
	"created_at", "id", "lines", "made_by", "note", "updated_at", "version", "voided_at", "voided_by",
}

// stocktakeShop is a shop whose API also serves the stocktake routes.
type stocktakeShop struct {
	shop
	stocktakes *ledger.Stocktakes
}

func newStocktakeShop(t *testing.T) stocktakeShop {
	t.Helper()
	s := newShop(t)
	return stocktakeShop{shop: s, stocktakes: s.stocktakes}
}

// postStocktake sends body to create a stocktake with key as its
// Idempotency-Key unless key is empty.
func (s stocktakeShop) postStocktake(secret, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/stocktakes", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return s.serve(r)
}

// oneStocktakeLine is a stocktake of one line; cost is left out when empty.
func oneStocktakeLine(item catalog.Item, expected, counted int, cost, note string) string {
	unitCost := ""
	if cost != "" {
		unitCost = fmt.Sprintf(`,"unit_cost":%q`, cost)
	}
	return fmt.Sprintf(`{"note":%q,"lines":[{"item_id":%d,"expected":%d,"counted":%d%s}]}`,
		note, item.ID, expected, counted, unitCost)
}

// stocktake stores a stocktake of one line straight through the store.
func (s stocktakeShop) stocktake(item catalog.Item, expected, counted int64, cost, note string) ledger.Stocktake {
	s.t.Helper()
	stocktake, _, err := s.stocktakes.Create(s.t.Context(), s.actor(), "", ledger.NewStocktake{
		Note:  note,
		Lines: []ledger.NewStocktakeLine{{ItemID: item.ID, Expected: expected, Counted: counted, UnitCost: cost}},
	})
	if err != nil {
		s.t.Fatalf("create stocktake: %v", err)
	}
	return stocktake
}

// voidStocktakeDirect voids stocktake straight through the store, at its version.
func (s stocktakeShop) voidStocktakeDirect(stocktake ledger.Stocktake) ledger.Stocktake {
	s.t.Helper()
	voided, err := s.stocktakes.Void(s.t.Context(), s.actor(), stocktake.ID, stocktake.Version)
	if err != nil {
		s.t.Fatalf("void stocktake: %v", err)
	}
	return voided
}

func stocktakePath(id int64) string {
	return "/api/v1/stocktakes/" + itoa(id)
}

func TestStocktakeRoutesNeedAToken(t *testing.T) {
	s := newStocktakeShop(t)
	readOnly, _ := s.token(s.root(), auth.ScopeRead)
	stocktake := s.stocktake(s.a, 0, 3, "1.00", "found")
	path := stocktakePath(stocktake.ID)

	for _, route := range []string{
		"GET /api/v1/stocktakes",
		"POST /api/v1/stocktakes",
		"GET " + path,
		"PUT " + path,
		"POST " + path + "/void",
		"POST " + path + "/restore",
		"GET " + path + "/versions",
		"GET " + path + "/versions/1",
	} {
		method, target, _ := strings.Cut(route, " ")
		t.Run("no token "+route, func(t *testing.T) {
			r := httptest.NewRequest(method, target, strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			readProblem(t, s.serve(r), http.StatusUnauthorized)
		})
	}

	t.Run("a read token cannot write", func(t *testing.T) {
		rec := s.postStocktake(readOnly, oneStocktakeLine(s.a, 3, 4, "", "x"), "")
		readProblem(t, rec, http.StatusForbidden)
		if got := rec.Header().Get("WWW-Authenticate"); !strings.Contains(got, "insufficient_scope") {
			t.Errorf("WWW-Authenticate = %q, want insufficient_scope", got)
		}
		for _, rec := range []*httptest.ResponseRecorder{
			s.sendJSON(http.MethodPut, path, readOnly, oneStocktakeLine(s.a, 0, 4, "", "x"), `"1"`),
			s.sendJSON(http.MethodPost, path+"/void", readOnly, "", `"1"`),
			s.sendJSON(http.MethodPost, path+"/restore", readOnly, "", `"1"`),
		} {
			readProblem(t, rec, http.StatusForbidden)
		}
		if got, err := s.stocktakes.Get(t.Context(), stocktake.ID+1); err == nil {
			t.Errorf("stocktake %d was stored", got.ID)
		}
		if got, err := s.stocktakes.Get(t.Context(), stocktake.ID); err != nil || got.Version != 1 {
			t.Errorf("stocktake = version %d (%v), want it unchanged", got.Version, err)
		}
	})
	t.Run("a read token reads", func(t *testing.T) {
		for _, target := range []string{"/api/v1/stocktakes", path, path + "/versions"} {
			if rec := s.get(target, readOnly); rec.Code != http.StatusOK {
				t.Errorf("GET %s = %d, want 200", target, rec.Code)
			}
		}
	})
	t.Run("no route patches, removes or posts to a stocktake", func(t *testing.T) {
		for _, method := range []string{http.MethodPatch, http.MethodDelete, http.MethodPost} {
			readProblem(t, s.sendJSON(method, path, s.secret, `{}`, `"1"`), http.StatusMethodNotAllowed)
		}
	})
}

func TestCreateStocktakeAnswers201WithTheStocktakeAndNoCost(t *testing.T) {
	s := newStocktakeShop(t)

	t.Run("the worked example", func(t *testing.T) {
		rec := s.postStocktake(s.secret, oneStocktakeLine(s.a, 0, 10, "5.00", "  first count  "), "")
		body := readCreated(t, rec)
		if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, stocktakeFields) {
			t.Errorf("fields = %v, want %v", got, stocktakeFields)
		}
		id := int64(body["id"].(float64))
		if got := rec.Header().Get("Location"); got != stocktakePath(id) {
			t.Errorf("Location = %q, want %q", got, stocktakePath(id))
		}
		if got := rec.Header().Get("ETag"); got != `"1"` {
			t.Errorf("ETag = %q, want %q", got, `"1"`)
		}
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
		wantLines := []any{map[string]any{
			"line_no": 1.0, "item_id": float64(s.a.ID), "expected": 0.0, "counted": 10.0, "change": 10.0,
			"unit_cost": "5.00",
		}}
		if lines, _ := body["lines"].([]any); fmt.Sprint(lines) != fmt.Sprint(wantLines) {
			t.Errorf("lines = %v, want %v", lines, wantLines)
		}
		if body["note"] != "first count" || body["version"] != 1.0 ||
			body["voided_at"] != nil || body["voided_by"] != nil || body["made_by"] != float64(s.root().ID) {
			t.Errorf("stocktake = %v", body)
		}
		for _, field := range []string{"created_at", "updated_at"} {
			if got, _ := body[field].(string); !utcSecond.MatchString(got) {
				t.Errorf("%s = %q, want an RFC 3339 UTC time", field, body[field])
			}
		}
		if got := strings.Count(rec.Body.String(), "cost"); got != 1 {
			t.Errorf("body = %s, want no cost but the one unit_cost", rec.Body)
		}
		read := readJSON(t, s.get(stocktakePath(id), s.secret))
		if fmt.Sprint(read) != fmt.Sprint(body) {
			t.Errorf("GET = %v, want what the create answered, %v", read, body)
		}
		stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret))
		if stock["quantity"] != 10.0 || stock["value"] != "50.00" {
			t.Errorf("stock = %v, want 10 at the typed cost", stock)
		}
	})
	t.Run("a waste, then a count without a cost", func(t *testing.T) {
		rec := s.sendJSON(http.MethodPost, "/api/v1/waste", s.secret, oneWasteLine(s.a, 2, "dropped"), "")
		readCreated(t, rec)
		rec = s.postStocktake(s.secret, oneStocktakeLine(s.a, 8, 9, "", "recount"), "")
		body := readCreated(t, rec)
		lines, _ := body["lines"].([]any)
		line, _ := lines[0].(map[string]any)
		if len(lines) != 1 || line["change"] != 1.0 || line["unit_cost"] != nil {
			t.Errorf("lines = %v, want a change of 1 and no unit cost", lines)
		}
	})
	t.Run("a null unit cost and a count of zero", func(t *testing.T) {
		body := fmt.Sprintf(`{"note":"x","lines":[{"item_id":%d,"expected":9,"counted":0,"unit_cost":null}]}`, s.a.ID)
		got := readCreated(t, s.postStocktake(s.secret, body, ""))
		line := got["lines"].([]any)[0].(map[string]any)
		if line["counted"] != 0.0 || line["change"] != -9.0 || line["unit_cost"] != nil {
			t.Errorf("line = %v, want everything counted away and no unit cost", line)
		}
	})
}

func TestCreateStocktakeRefusesBadBodies(t *testing.T) {
	s := newStocktakeShop(t)
	good := oneStocktakeLine(s.a, 0, 1, "", "x")
	line := func(rest string) string {
		return `{"note":"x","lines":[{"item_id":1,"expected":0,"counted":1,` + rest + `}]}`
	}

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
		{"two values", "application/json", good + good, http.StatusBadRequest},
		{"an unknown field", "application/json", `{"note":"x","lines":[],"total_cost":"1.00"}`, http.StatusBadRequest},
		{"a line cost", "application/json", line(`"line_cost":"1"`), http.StatusBadRequest},
		{"a change", "application/json", line(`"change":1`), http.StatusBadRequest},
		{"a count as a string", "application/json",
			`{"note":"x","lines":[{"item_id":1,"expected":0,"counted":"1"}]}`, http.StatusBadRequest},
		{"a fractional count", "application/json",
			`{"note":"x","lines":[{"item_id":1,"expected":0,"counted":1.5}]}`, http.StatusBadRequest},
		{"a unit cost as a number", "application/json", line(`"unit_cost":1`), http.StatusBadRequest},
		{"lines as an object", "application/json", `{"note":"x","lines":{}}`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/stocktakes", strings.NewReader(tt.body))
			r.Header.Set("Authorization", "Bearer "+s.secret)
			if tt.contentType != "" {
				r.Header.Set("Content-Type", tt.contentType)
			}
			readProblem(t, s.serve(r), tt.want)
		})
	}
	if _, err := s.stocktakes.Get(t.Context(), 1); err == nil {
		t.Error("a refused request stored a stocktake")
	}
}

func TestCreateStocktakeReportsEveryBadField(t *testing.T) {
	s := newStocktakeShop(t)
	line := func(rest string) string {
		return fmt.Sprintf(`{"note":"x","lines":[{"item_id":%d,%s}]}`, s.a.ID, rest)
	}

	tests := []struct {
		name string
		body string
		want []string
	}{
		{"no lines", `{"note":"x","lines":[]}`, []string{"/lines"}},
		{"no lines at all", `{"note":"x"}`, []string{"/lines"}},
		{"no note", fmt.Sprintf(`{"lines":[{"item_id":%d,"expected":0,"counted":1}]}`, s.a.ID), []string{"/note"}},
		{"a blank note", oneStocktakeLine(s.a, 0, 1, "", "   "), []string{"/note"}},
		{"a long note", oneStocktakeLine(s.a, 0, 1, "", strings.Repeat("x", 501)), []string{"/note"}},
		{
			"a control character in the note",
			fmt.Sprintf(`{"note":"a\u0007","lines":[{"item_id":%d,"expected":0,"counted":1}]}`, s.a.ID),
			[]string{"/note"},
		},
		{"no expected number", line(`"counted":1`), []string{"/lines/0/expected"}},
		{"no counted number", line(`"expected":0`), []string{"/lines/0/counted"}},
		{"neither number", line(`"unit_cost":"1.00"`), []string{"/lines/0/expected", "/lines/0/counted"}},
		{"a negative expected number", line(`"expected":-1,"counted":1`), []string{"/lines/0/expected"}},
		{"a negative counted number", line(`"expected":0,"counted":-1`), []string{"/lines/0/counted"}},
		{"a counted number over its limit", line(`"expected":0,"counted":1000000001`), []string{"/lines/0/counted"}},
		{"an unknown item", `{"note":"x","lines":[{"item_id":99,"expected":0,"counted":1}]}`, []string{"/lines/0/item_id"}},
		{"no item", `{"note":"x","lines":[{"expected":0,"counted":1}]}`, []string{"/lines/0/item_id"}},
		{
			"an item twice",
			fmt.Sprintf(`{"note":"x","lines":[{"item_id":%[1]d,"expected":0,"counted":0},`+
				`{"item_id":%[1]d,"expected":0,"counted":0}]}`, s.a.ID),
			[]string{"/lines/1/item_id"},
		},
		{
			"every bad line together",
			fmt.Sprintf(`{"note":"x","lines":[{"item_id":%d,"expected":0,"counted":-1},`+
				`{"item_id":99,"expected":0,"counted":1}]}`, s.a.ID),
			[]string{"/lines/0/counted", "/lines/1/item_id"},
		},
		{"a bad note beside a bad line", oneStocktakeLine(s.a, 0, -1, "", ""), []string{"/note", "/lines/0/counted"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readFieldErrors(t, s.postStocktake(s.secret, tt.body, ""))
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
	if _, err := s.stocktakes.Get(t.Context(), 1); err == nil {
		t.Error("a refused request stored a stocktake")
	}
}

func TestCreateStocktakeRefusesCostsThatBreakTheRules(t *testing.T) {
	s := newStocktakeShop(t)
	s.buy(s.b, 5, "1.00")

	tests := []struct {
		name string
		body string
		want string
	}{
		{"a cost on a line that found nothing", oneStocktakeLine(s.b, 5, 5, "1.00", "x"), "/lines/0/unit_cost"},
		{"a cost on a line that lost units", oneStocktakeLine(s.b, 5, 3, "1.00", "x"), "/lines/0/unit_cost"},
		{"no cost on units found of an item with no stock", oneStocktakeLine(s.a, 0, 3, "", "x"), "/lines/0/unit_cost"},
		{"a cost that is not a price", oneStocktakeLine(s.b, 5, 6, "-1", "x"), "/lines/0/unit_cost"},
		{"a cost with too many decimals", oneStocktakeLine(s.b, 5, 6, "1.001", "x"), "/lines/0/unit_cost"},
		{"a cost over its limit", oneStocktakeLine(s.b, 5, 6, "10000000000.01", "x"), "/lines/0/unit_cost"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readFieldErrors(t, s.postStocktake(s.secret, tt.body, ""))
			if _, ok := got[tt.want]; !ok || len(got) != 1 {
				t.Errorf("errors = %v, want exactly one at %s", got, tt.want)
			}
		})
	}
}

func TestCreateStocktakeBeforeACurrencyIsSetIsRefusedOnTheLines(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	a := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	s := stocktakeShop{shop: shop{fixture: f, secret: secret, a: a}, stocktakes: f.stocktakes}

	got := readFieldErrors(t, s.postStocktake(secret, oneStocktakeLine(a, 0, 1, "1.00", "x"), ""))
	if len(got) != 1 || got["/lines"] == "" {
		t.Errorf("errors = %v, want one at /lines", got)
	}
}

func TestCreateStocktakeRefusesStaleCountsAndArchivedItems(t *testing.T) {
	s := newStocktakeShop(t)
	s.buy(s.a, 5, "1.00")
	s.buy(s.b, 7, "1.00")
	old := s.item(catalog.NewItem{SKU: "Z-9", Name: "Old"})
	s.buy(old, 4, "1.00")
	if _, err := s.items.Archive(t.Context(), s.actor(), old.ID); err != nil {
		t.Fatal(err)
	}
	two := func(a, b string) string {
		return fmt.Sprintf(`{"note":"x","lines":[%s,%s]}`, a, b)
	}
	lineOf := func(item catalog.Item, expected, counted int) string {
		return fmt.Sprintf(`{"item_id":%d,"expected":%d,"counted":%d}`, item.ID, expected, counted)
	}
	stale := func(index int, item catalog.Item, expected, stock int) string {
		return fmt.Sprintf("/lines/%d/expected: Item %d: you expected %d but the stock now is %d; "+
			"count against the stock now.", index, item.ID, expected, stock)
	}
	archived := fmt.Sprintf("/lines/1/item_id: Item %d (Z-9) is archived; unarchive it first.", old.ID)

	tests := []struct {
		name string
		body string
		want []string
	}{
		{"a stale count", oneStocktakeLine(s.a, 4, 6, "", "x"), []string{stale(0, s.a, 4, 5)}},
		{
			"every stale line, by its place in the request",
			two(lineOf(s.a, 5, 5), lineOf(s.b, 9, 7)),
			[]string{stale(1, s.b, 9, 7)},
		},
		{"an archived item", two(lineOf(s.a, 5, 5), lineOf(old, 4, 3)), []string{archived}},
		{
			"an archived item and a stale count together",
			two(lineOf(s.a, 1, 5), lineOf(old, 4, 3)),
			[]string{archived, stale(0, s.a, 1, 5)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.postStocktake(s.secret, tt.body, "")
			got := readLineErrors(t, rec, "Some lines can't be counted; errors says which and why.")
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("errors = %q, want %q", got, want)
			}
		})
	}
	if stock := readJSON(t, s.get(itemPath(s.b.ID)+"/stock", s.secret)); stock["quantity"] != 7.0 {
		t.Errorf("stock = %v, want 7 units, none counted", stock)
	}
}

func TestCreateStocktakeRepliesToARepeatedIdempotencyKey(t *testing.T) {
	s := newStocktakeShop(t)
	body := oneStocktakeLine(s.a, 0, 4, "2.00", "x")

	first := s.postStocktake(s.secret, body, "key-1")
	created := readCreated(t, first)
	if got := first.Header().Get("Idempotent-Replayed"); got != "" {
		t.Errorf("Idempotent-Replayed = %q on the first, want none", got)
	}
	again := s.postStocktake(s.secret, body, "key-1")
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
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 4.0 {
		t.Errorf("stock = %v, want 4 units, counted once", stock)
	}
	if rows := readJSON(t, s.get("/api/v1/stocktakes", s.secret))["items"].([]any); len(rows) != 1 {
		t.Errorf("%d stocktakes, want 1", len(rows))
	}

	t.Run("the same key for another request", func(t *testing.T) {
		other := oneStocktakeLine(s.a, 4, 5, "", "x")
		readProblem(t, s.postStocktake(s.secret, other, "key-1"), http.StatusUnprocessableEntity)
	})
	t.Run("a refused request keeps no key", func(t *testing.T) {
		readFieldErrors(t, s.postStocktake(s.secret, oneStocktakeLine(s.a, 4, -1, "", "x"), "key-2"))
		rec := s.postStocktake(s.secret, oneStocktakeLine(s.a, 4, 5, "", "x"), "key-2")
		readCreated(t, rec)
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
	})
	t.Run("a bad key", func(t *testing.T) {
		for _, key := range []string{"a b", strings.Repeat("k", 65)} {
			readProblem(t, s.postStocktake(s.secret, body, key), http.StatusBadRequest)
		}
	})
	t.Run("a bad key before a missing number", func(t *testing.T) {
		missing := fmt.Sprintf(`{"note":"x","lines":[{"item_id":%d,"counted":1}]}`, s.a.ID)
		readProblem(t, s.postStocktake(s.secret, missing, "a b"), http.StatusBadRequest)
	})
}

func TestGetStocktakeAnswers404ForAnythingUnknown(t *testing.T) {
	s := newStocktakeShop(t)
	s.stocktake(s.a, 0, 1, "1.00", "x")

	for _, target := range []string{
		"/api/v1/stocktakes/99",
		"/api/v1/stocktakes/0",
		"/api/v1/stocktakes/01",
		"/api/v1/stocktakes/abc",
		"/api/v1/stocktakes/1/",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		})
	}
}

func TestListStocktakesPagesNewestFirstThroughEveryStocktake(t *testing.T) {
	s := newStocktakeShop(t)
	ids := []int64{}
	for i := range 5 {
		ids = append(ids, s.stocktake(s.a, int64(i), int64(i)+1, "2.00", "x").ID)
	}
	slices.Reverse(ids)

	target := "/api/v1/stocktakes?limit=2"
	got := []int64{}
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

	row := readJSON(t, s.get("/api/v1/stocktakes?limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	wantFields := []string{"created_at", "id", "line_count", "made_by", "note", "voided_at"}
	if keys := slices.Sorted(maps.Keys(row)); !slices.Equal(keys, wantFields) {
		t.Errorf("row fields = %v, want %v", keys, wantFields)
	}
	if row["line_count"] != 1.0 || row["note"] != "x" || row["made_by"] != float64(s.root().ID) {
		t.Errorf("row = %v", row)
	}
}

func TestListStocktakesRowOfAVoidedStocktakeKeepsItsLines(t *testing.T) {
	s := newStocktakeShop(t)
	stocktake := s.stocktake(s.a, 0, 3, "1.00", "x")
	s.voidStocktakeDirect(stocktake)

	if rows := readJSON(t, s.get("/api/v1/stocktakes", s.secret))["items"].([]any); len(rows) != 0 {
		t.Errorf("rows = %v, want the voided stocktake left out", rows)
	}
	rows := readJSON(t, s.get("/api/v1/stocktakes?voided=include&limit=1", s.secret))["items"].([]any)
	row := rows[0].(map[string]any)
	if row["id"] != float64(stocktake.ID) || row["voided_at"] == nil || row["line_count"] != 1.0 {
		t.Errorf("row = %v, want the voided stocktake with the 1 line it held", row)
	}
}

func TestListStocktakesFiltersOverTheAPI(t *testing.T) {
	s := newStocktakeShop(t)
	ann := s.user("ann")
	annSecret, _ := s.token(ann, auth.ScopeReadWrite)
	first := readCreated(t, s.postStocktake(s.secret, oneStocktakeLine(s.a, 0, 1, "1.00", "Cracked_jar"), ""))
	second := readCreated(t, s.postStocktake(annSecret, oneStocktakeLine(s.b, 0, 1, "1.00", "Fruit 100%"), ""))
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
		{"a search in the note", "q=cracked_", []int64{firstID}},
		{"a search where _ is not a wildcard", "q=cracked-jar", []int64{}},
		{"a search in the note, with %", "q=100%25", []int64{secondID}},
		{"a search in an item's name", "q=banana", []int64{secondID}},
		{"an item", "item=" + itoa(s.b.ID), []int64{secondID}},
		{"an unknown item", "item=99", []int64{}},
		{"a maker", "made_by=" + itoa(ann.ID), []int64{secondID}},
		{"from today", "from=" + today, []int64{secondID, firstID}},
		{"from tomorrow", "from=" + tomorrow, []int64{}},
		{"to yesterday", "to=" + yesterday, []int64{}},
		{"from after to", "from=" + tomorrow + "&to=" + yesterday, []int64{}},
		{"voided included", "voided=include", []int64{secondID, firstID}},
		{"filters together", "q=a&made_by=" + itoa(s.root().ID) + "&item=" + itoa(s.a.ID), []int64{firstID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows := readJSON(t, s.get("/api/v1/stocktakes?"+tt.query, s.secret))["items"].([]any)
			got := []int64{}
			for _, row := range rows {
				got = append(got, int64(row.(map[string]any)["id"].(float64)))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ids = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("a filter is carried to the next page", func(t *testing.T) {
		body := readJSON(t, s.get("/api/v1/stocktakes?limit=1&from="+today, s.secret))
		next, _ := body["next"].(string)
		if !strings.Contains(next, "from="+today) || !strings.Contains(next, "limit=1") ||
			!strings.Contains(next, "cursor=") {
			t.Errorf("next = %q, want the filter, the limit and a cursor", next)
		}
	})
}

func TestListStocktakesRefusesWhatItCannotRead(t *testing.T) {
	s := newStocktakeShop(t)
	s.stocktake(s.a, 0, 1, "1.00", "x")

	for _, query := range []string{
		"q=" + strings.Repeat("x", 201),
		"q=a&q=b",
		"item=abc",
		"item=0",
		"made_by=x",
		"from=2024-1-1",
		"to=yesterday",
		"voided=true",
		"voided=include&voided=include",
		"limit=0",
		"limit=101",
		"cursor=nope",
		"cursor=" + encodeCursor(1),
		"cursor=" + encodeParts("0", "1"),
	} {
		t.Run(query[:min(len(query), 30)], func(t *testing.T) {
			readProblem(t, s.get("/api/v1/stocktakes?"+query, s.secret), http.StatusBadRequest)
		})
	}
}

func TestListStocktakesWithNoneIsAnEmptyList(t *testing.T) {
	s := newStocktakeShop(t)
	body := readJSON(t, s.get("/api/v1/stocktakes", s.secret))
	items, ok := body["items"].([]any)
	if !ok || len(items) != 0 {
		t.Errorf("items = %v, want []", body["items"])
	}
	if _, ok := body["next"]; ok {
		t.Error("an empty list has a next page")
	}
}

func TestStocktakeCursor(t *testing.T) {
	row := ledger.StocktakeRow{ID: 17, CreatedAt: time.UnixMilli(1_700_000_123_456)}
	got, ok := decodeDocumentCursor(stocktakeCursor(row))
	if !ok || got.ID != 17 || got.CreatedAt.UnixMilli() != 1_700_000_123_456 {
		t.Errorf("decode = %+v, %v; want the row's position", got, ok)
	}
}

func TestPutStocktakeAnswers200WithTheEditedStocktake(t *testing.T) {
	s := newStocktakeShop(t)
	s.buy(s.b, 6, "2.00")
	stocktake := s.stocktake(s.a, 0, 3, "5.00", "x")
	path := stocktakePath(stocktake.ID)

	t.Run("an edit", func(t *testing.T) {
		rec := s.sendJSON(http.MethodPut, path, s.secret, oneStocktakeLine(s.a, 0, 4, "5.00", "changed"), `"1"`)
		body := readJSON(t, rec)
		if got := rec.Header().Get("ETag"); got != `"2"` {
			t.Errorf("ETag = %q, want %q", got, `"2"`)
		}
		if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, stocktakeFields) {
			t.Errorf("fields = %v, want %v", got, stocktakeFields)
		}
		line := body["lines"].([]any)[0].(map[string]any)
		if line["counted"] != 4.0 || line["change"] != 4.0 || body["version"] != 2.0 || body["note"] != "changed" {
			t.Errorf("stocktake = %v", body)
		}
		if read := readJSON(t, s.get(path, s.secret)); fmt.Sprint(read) != fmt.Sprint(body) {
			t.Errorf("GET = %v, want what the edit answered, %v", read, body)
		}
	})
	t.Run("a line the edit removed is left out and one added carries the books", func(t *testing.T) {
		rec := s.sendJSON(http.MethodPut, path, s.secret, oneStocktakeLine(s.b, 6, 5, "", "changed"), `"2"`)
		body := readJSON(t, rec)
		lines, _ := body["lines"].([]any)
		if len(lines) != 1 || lines[0].(map[string]any)["item_id"] != float64(s.b.ID) ||
			lines[0].(map[string]any)["change"] != -1.0 {
			t.Errorf("stocktake = %v, want only the new line", body)
		}
	})
	t.Run("an edit that changes nothing keeps its version", func(t *testing.T) {
		rec := s.sendJSON(http.MethodPut, path, s.secret, oneStocktakeLine(s.b, 6, 5, "", "changed"), `"3"`)
		body := readJSON(t, rec)
		if got := rec.Header().Get("ETag"); got != `"3"` || body["version"] != 3.0 {
			t.Errorf("ETag = %q, stocktake = %v, want version 3", got, body)
		}
	})
}

func TestPutStocktakeAnswersTheFirstCheckThatFails(t *testing.T) {
	s := newStocktakeShop(t)
	stocktake := s.stocktake(s.a, 0, 3, "5.00", "x")
	voided := s.voidStocktakeDirect(s.stocktake(s.a, 3, 4, "", "y"))
	good := oneStocktakeLine(s.a, 0, 4, "5.00", "x")
	bad := oneStocktakeLine(s.a, 0, -1, "", "x")
	live := stocktakePath(stocktake.ID)
	missing := fmt.Sprintf(`{"note":"x","lines":[{"item_id":%d,"counted":1}]}`, s.a.ID)

	tests := []struct {
		name    string
		target  string
		body    string
		ifMatch string
		want    int
	}{
		{"an unknown stocktake before a missing number", stocktakePath(99), missing, `"1"`, http.StatusNotFound},
		{"a stale ETag before a missing number", live, missing, `"9"`, http.StatusPreconditionFailed},
		{"a voided stocktake before a missing number", stocktakePath(voided.ID), missing, `"2"`, http.StatusConflict},
		{"no If-Match before a bad body", stocktakePath(99), "{", "", http.StatusPreconditionRequired},
		{"If-Match * is no If-Match", live, good, "*", http.StatusPreconditionRequired},
		{"a bad body before an unknown stocktake", stocktakePath(99), "{", `"1"`, http.StatusBadRequest},
		{"an unknown field", live, `{"note":"x","lines":[],"x":1}`, `"1"`, http.StatusBadRequest},
		{"an unknown stocktake before a stale ETag", stocktakePath(99), bad, `"9"`, http.StatusNotFound},
		{"a malformed ID", "/api/v1/stocktakes/01", good, `"1"`, http.StatusNotFound},
		{"a stale ETag before a voided stocktake", stocktakePath(voided.ID), bad, `"1"`, http.StatusPreconditionFailed},
		{"a stale ETag", live, good, `"9"`, http.StatusPreconditionFailed},
		{"a weak ETag", live, good, `W/"1"`, http.StatusPreconditionFailed},
		{"a voided stocktake before bad values", stocktakePath(voided.ID), bad, `"2"`, http.StatusConflict},
		{"bad values", live, bad, `"1"`, http.StatusUnprocessableEntity},
		{"a missing number", live, fmt.Sprintf(`{"note":"x","lines":[{"item_id":%d,"counted":1}]}`, s.a.ID),
			`"1"`, http.StatusUnprocessableEntity},
		{"a changed expected number", live, oneStocktakeLine(s.a, 1, 4, "5.00", "x"),
			`"1"`, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, s.sendJSON(http.MethodPut, tt.target, s.secret, tt.body, tt.ifMatch), tt.want)
		})
	}
	if got, err := s.stocktakes.Get(t.Context(), stocktake.ID); err != nil || got.Version != 1 {
		t.Errorf("stocktake = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestPutStocktakeRefusesAChangedExpectedNumberAtItsLine(t *testing.T) {
	s := newStocktakeShop(t)
	stocktake := s.stocktake(s.a, 0, 3, "5.00", "x")

	rec := s.sendJSON(http.MethodPut, stocktakePath(stocktake.ID), s.secret,
		oneStocktakeLine(s.a, 2, 4, "5.00", "x"), `"1"`)
	if got := readFieldErrors(t, rec); len(got) != 1 || got["/lines/0/expected"] == "" {
		t.Errorf("errors = %v, want one at /lines/0/expected", got)
	}
}

func TestPutStocktakeNamesAStaleCountOfAnAddedLine(t *testing.T) {
	s := newStocktakeShop(t)
	s.buy(s.b, 5, "1.00")
	stocktake := s.stocktake(s.a, 0, 3, "5.00", "x")
	body := fmt.Sprintf(`{"note":"x","lines":[{"item_id":%d,"expected":0,"counted":3,"unit_cost":"5.00"},`+
		`{"item_id":%d,"expected":9,"counted":4}]}`, s.a.ID, s.b.ID)

	rec := s.sendJSON(http.MethodPut, stocktakePath(stocktake.ID), s.secret, body, `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf(
		"/lines/1/expected: Item %d: you expected 9 but the stock now is 5; count against the stock now.", s.b.ID)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestPutStocktakeNamesEveryRefusedLine(t *testing.T) {
	s := newStocktakeShop(t)
	s.buy(s.a, 5, "1.00")
	s.buy(s.b, 5, "1.00")
	stocktake, _, err := s.stocktakes.Create(t.Context(), s.actor(), "", ledger.NewStocktake{
		Note: "x",
		Lines: []ledger.NewStocktakeLine{
			{ItemID: s.a.ID, Expected: 5, Counted: 4},
			{ItemID: s.b.ID, Expected: 5, Counted: 4},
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
	rec := s.sendJSON(http.MethodPut, stocktakePath(stocktake.ID), s.secret,
		oneStocktakeLine(s.a, 5, 3, "", "x"), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{
		fmt.Sprintf("/lines/0/item_id: Item %d (A-1) is archived; unarchive it first.", s.a.ID),
		fmt.Sprintf("/lines: Item %d (B-2) is archived; unarchive it first.", s.b.ID),
	}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestPutStocktakeNamesAShortfallAtItsCountedNumberAndDate(t *testing.T) {
	s := newStocktakeShop(t)
	s.buy(s.a, 5, "10.00")
	first := s.stocktake(s.a, 5, 5, "", "x")
	second := wasteShop{shop: s.shop, wastes: s.wastes}.waste(s.a, 5, "y")
	day := second.CreatedAt.UTC().Format(time.RFC3339)

	// Counting 3 in the stocktake leaves the waste after it short by 2.
	rec := s.sendJSON(http.MethodPut, stocktakePath(first.ID), s.secret, oneStocktakeLine(s.a, 5, 3, "", "x"), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines/0/counted: Item %d (A-1): stock would fall to -2 pcs on %s.", s.a.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if got, err := s.stocktakes.Get(t.Context(), first.ID); err != nil || got.Version != 1 {
		t.Errorf("stocktake = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestPutStocktakeNamesUnitsWithNothingToValueThemAt(t *testing.T) {
	s := newStocktakeShop(t)
	first := s.stocktake(s.a, 0, 10, "5.00", "first")
	second := s.stocktake(s.a, 10, 12, "", "second")
	day := second.CreatedAt.UTC().Format(time.RFC3339)

	// Counting nothing in the first leaves the 2 the second found with no stock
	// before them to be valued at.
	rec := s.sendJSON(http.MethodPut, stocktakePath(first.ID), s.secret, oneStocktakeLine(s.a, 0, 0, "", "first"), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf(
		"/lines: Item %d (A-1) has no stock to value the units found at stocktake %d line 1 on %s; "+
			"give that stocktake a unit cost, or leave stock before it.", s.a.ID, second.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestVoidAndRestoreStocktakeAnswer200(t *testing.T) {
	s := newStocktakeShop(t)
	s.buy(s.a, 5, "10.00")
	stocktake := s.stocktake(s.a, 5, 3, "", "x")
	path := stocktakePath(stocktake.ID)

	rec := s.sendJSON(http.MethodPost, path+"/void", s.secret, "", `"1"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"2"` {
		t.Errorf("void ETag = %q, want %q", got, `"2"`)
	}
	if got, _ := body["voided_at"].(string); !utcSecond.MatchString(got) {
		t.Errorf("voided_at = %v, want an RFC 3339 UTC time", body["voided_at"])
	}
	lines, _ := body["lines"].([]any)
	if body["voided_by"] != float64(s.root().ID) || len(lines) != 1 {
		t.Errorf("voided stocktake = %v, want the voider and the line it held", body)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 5.0 {
		t.Errorf("stock = %v, want the 5 bought, the count undone", stock)
	}

	rec = s.sendJSON(http.MethodPost, path+"/restore", s.secret, "", `"2"`)
	body = readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"3"` {
		t.Errorf("restore ETag = %q, want %q", got, `"3"`)
	}
	if body["voided_at"] != nil || body["version"] != 3.0 {
		t.Errorf("restored stocktake = %v, want it live at version 3", body)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 3.0 {
		t.Errorf("stock = %v, want the 3 counted", stock)
	}
	if got := readJSON(t, s.get(path, s.secret)); fmt.Sprint(got) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the restore answered, %v", got, body)
	}
}

func TestVoidAndRestoreStocktakeAnswerTheFirstCheckThatFails(t *testing.T) {
	s := newStocktakeShop(t)
	live := s.stocktake(s.a, 0, 3, "1.00", "x")
	voided := s.voidStocktakeDirect(s.stocktake(s.a, 3, 4, "", "y"))
	unknown, liveOne, voidedOne := stocktakePath(99), stocktakePath(live.ID), stocktakePath(voided.ID)

	tests := []struct {
		name    string
		target  string
		ifMatch string
		want    int
	}{
		{"void: no If-Match before an unknown stocktake", unknown + "/void", "", http.StatusPreconditionRequired},
		{"void: an unknown stocktake", unknown + "/void", `"1"`, http.StatusNotFound},
		{"void: a stale ETag", voidedOne + "/void", `"1"`, http.StatusPreconditionFailed},
		{"void: a voided stocktake", voidedOne + "/void", `"2"`, http.StatusConflict},
		{"restore: no If-Match", unknown + "/restore", "", http.StatusPreconditionRequired},
		{"restore: an unknown stocktake", unknown + "/restore", `"1"`, http.StatusNotFound},
		{"restore: a stale ETag", voidedOne + "/restore", `"1"`, http.StatusPreconditionFailed},
		{"restore: a stocktake that is not voided", liveOne + "/restore", `"1"`, http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, s.sendJSON(http.MethodPost, tt.target, s.secret, "", tt.ifMatch), tt.want)
		})
	}
	if got, err := s.stocktakes.Get(t.Context(), live.ID); err != nil || got.Version != 1 {
		t.Errorf("stocktake = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestVoidAndRestoreStocktakeNameAnArchivedItem(t *testing.T) {
	s := newStocktakeShop(t)
	s.buy(s.a, 5, "10.00")
	live := s.stocktake(s.a, 5, 4, "", "x")
	voided := s.voidStocktakeDirect(s.stocktake(s.a, 4, 3, "", "y"))
	if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
		t.Fatal(err)
	}
	want := []string{fmt.Sprintf("/lines: Item %d (A-1) is archived; unarchive it first.", s.a.ID)}

	tests := []struct {
		name    string
		target  string
		ifMatch string
	}{
		{"void", stocktakePath(live.ID) + "/void", `"1"`},
		{"restore", stocktakePath(voided.ID) + "/restore", `"2"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.sendJSON(http.MethodPost, tt.target, s.secret, "", tt.ifMatch)
			got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
			if !slices.Equal(got, want) {
				t.Errorf("errors = %q, want %q", got, want)
			}
		})
	}
}

func TestNoStocktakeRouteShowsACost(t *testing.T) {
	s := newStocktakeShop(t)
	p := s.buy(s.a, 10, "5.00")
	stocktake := s.stocktake(s.a, 10, 12, "", "found")
	path := stocktakePath(stocktake.ID)
	// A re-cost makes a version of the stocktake that no action of its own made.
	readJSON(t, s.sendJSON(http.MethodPut, purchasePath(p.ID), s.secret, oneLine(s.a, 10, "6.00"), `"1"`))
	readJSON(t, s.sendJSON(http.MethodPut, path, s.secret, oneStocktakeLine(s.a, 10, 13, "", "found"), `"2"`))
	voided := s.voidStocktakeDirect(s.stocktake(s.a, 13, 14, "", "again"))

	bodies := map[string]string{
		"create":   s.postStocktake(s.secret, oneStocktakeLine(s.a, 14, 15, "", "more"), "").Body.String(),
		"get":      s.get(path, s.secret).Body.String(),
		"list":     s.get("/api/v1/stocktakes?voided=include", s.secret).Body.String(),
		"put":      s.sendJSON(http.MethodPut, path, s.secret, oneStocktakeLine(s.a, 10, 14, "", "found"), `"3"`).Body.String(),
		"void":     s.sendJSON(http.MethodPost, path+"/void", s.secret, "", `"4"`).Body.String(),
		"restore":  s.sendJSON(http.MethodPost, stocktakePath(voided.ID)+"/restore", s.secret, "", `"2"`).Body.String(),
		"versions": s.get(path+"/versions", s.secret).Body.String(),
		"version":  s.get(path+"/versions/2", s.secret).Body.String(),
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			if body == "" {
				t.Fatal("no body")
			}
			for _, key := range []string{"line_cost", "total_cost", "line_total", "total"} {
				if strings.Contains(body, `"`+key+`"`) {
					t.Errorf("body = %s, want no %s", body, key)
				}
			}
		})
	}
}

func TestStocktakeRoutesAreInTheOpenAPIDocument(t *testing.T) {
	doc := readOpenAPI(t)
	want := map[string][]string{
		"/stocktakes":                   {"get", "post"},
		"/stocktakes/{id}":              {"get", "put"},
		"/stocktakes/{id}/void":         {"post"},
		"/stocktakes/{id}/restore":      {"post"},
		"/stocktakes/{id}/versions":     {"get"},
		"/stocktakes/{id}/versions/{n}": {"get"},
	}
	for path, methods := range want {
		t.Run(path, func(t *testing.T) {
			for _, method := range methods {
				if _, ok := doc.Paths[path][method]; !ok {
					t.Errorf("the document has no %s %s", method, path)
				}
			}
		})
	}
}
