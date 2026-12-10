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

// wasteFields are the keys every waste body has.
var wasteFields = []string{
	"created_at", "id", "lines", "made_by", "note", "total_cost", "updated_at", "version", "voided_at", "voided_by",
}

// wasteShop is a shop whose API also serves the waste routes.
type wasteShop struct {
	shop
	wastes *ledger.Wastes
}

func newWasteShop(t *testing.T) wasteShop {
	t.Helper()
	s := newShop(t)
	return wasteShop{shop: s, wastes: s.wastes}
}

// postWaste sends body to create a waste with key as its Idempotency-Key
// unless key is empty.
func (s wasteShop) postWaste(secret, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/waste", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	return s.serve(r)
}

// oneWasteLine is a waste of one line.
func oneWasteLine(item catalog.Item, quantity int, note string) string {
	return fmt.Sprintf(`{"note":%q,"lines":[{"item_id":%d,"quantity":%d}]}`, note, item.ID, quantity)
}

// waste stores a waste of one line straight through the store.
func (s wasteShop) waste(item catalog.Item, quantity int64, note string) ledger.Waste {
	s.t.Helper()
	waste, _, err := s.wastes.Create(s.t.Context(), s.actor(), "", ledger.NewWaste{
		Note:  note,
		Lines: []ledger.NewWasteLine{{ItemID: item.ID, Quantity: quantity}},
	})
	if err != nil {
		s.t.Fatalf("create waste: %v", err)
	}
	return waste
}

// voidWasteDirect voids waste straight through the store, at its version.
func (s wasteShop) voidWasteDirect(waste ledger.Waste) ledger.Waste {
	s.t.Helper()
	voided, err := s.wastes.Void(s.t.Context(), s.actor(), waste.ID, waste.Version)
	if err != nil {
		s.t.Fatalf("void waste: %v", err)
	}
	return voided
}

func wastePath(id int64) string {
	return "/api/v1/waste/" + itoa(id)
}

func TestWasteRoutesNeedAToken(t *testing.T) {
	s := newWasteShop(t)
	readOnly, _ := s.token(s.root(), auth.ScopeRead)
	s.buy(s.a, 10, "1.00")
	waste := s.waste(s.a, 1, "spoiled")

	for _, route := range []string{
		"GET /api/v1/waste",
		"POST /api/v1/waste",
		"GET " + wastePath(waste.ID),
		"PUT " + wastePath(waste.ID),
		"POST " + wastePath(waste.ID) + "/void",
		"POST " + wastePath(waste.ID) + "/restore",
		"GET " + wastePath(waste.ID) + "/versions",
		"GET " + wastePath(waste.ID) + "/versions/1",
	} {
		method, target, _ := strings.Cut(route, " ")
		t.Run("no token "+route, func(t *testing.T) {
			r := httptest.NewRequest(method, target, strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			readProblem(t, s.serve(r), http.StatusUnauthorized)
		})
	}

	t.Run("a read token cannot write", func(t *testing.T) {
		rec := s.postWaste(readOnly, oneWasteLine(s.a, 1, "spoiled"), "")
		readProblem(t, rec, http.StatusForbidden)
		if got := rec.Header().Get("WWW-Authenticate"); !strings.Contains(got, "insufficient_scope") {
			t.Errorf("WWW-Authenticate = %q, want insufficient_scope", got)
		}
		for _, rec := range []*httptest.ResponseRecorder{
			s.sendJSON(http.MethodPut, wastePath(waste.ID), readOnly, oneWasteLine(s.a, 2, "x"), `"1"`),
			s.sendJSON(http.MethodPost, wastePath(waste.ID)+"/void", readOnly, "", `"1"`),
			s.sendJSON(http.MethodPost, wastePath(waste.ID)+"/restore", readOnly, "", `"1"`),
		} {
			readProblem(t, rec, http.StatusForbidden)
		}
		if got, err := s.wastes.Get(t.Context(), waste.ID+1); err == nil {
			t.Errorf("waste %d was stored", got.ID)
		}
		if got, err := s.wastes.Get(t.Context(), waste.ID); err != nil || got.Version != 1 {
			t.Errorf("waste = version %d (%v), want it unchanged", got.Version, err)
		}
	})
	t.Run("a read token reads", func(t *testing.T) {
		for _, target := range []string{"/api/v1/waste", wastePath(waste.ID), wastePath(waste.ID) + "/versions"} {
			if rec := s.get(target, readOnly); rec.Code != http.StatusOK {
				t.Errorf("GET %s = %d, want 200", target, rec.Code)
			}
		}
	})
	t.Run("no route patches, removes or posts to a waste", func(t *testing.T) {
		for _, method := range []string{http.MethodPatch, http.MethodDelete, http.MethodPost} {
			rec := s.sendJSON(method, wastePath(waste.ID), s.secret, `{}`, `"1"`)
			readProblem(t, rec, http.StatusMethodNotAllowed)
		}
	})
}

func TestCreateWasteAnswers201WithTheWasteAndItsCost(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 10, "5.00")
	s.buy(s.b, 5, "1.50")

	t.Run("the worked example", func(t *testing.T) {
		rec := s.postWaste(s.secret, oneWasteLine(s.a, 2, "  dropped  "), "")
		body := readCreated(t, rec)
		if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, wasteFields) {
			t.Errorf("fields = %v, want %v", got, wasteFields)
		}
		id := int64(body["id"].(float64))
		if got := rec.Header().Get("Location"); got != wastePath(id) {
			t.Errorf("Location = %q, want %q", got, wastePath(id))
		}
		if got := rec.Header().Get("ETag"); got != `"1"` {
			t.Errorf("ETag = %q, want %q", got, `"1"`)
		}
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
		wantLines := []any{
			map[string]any{"line_no": 1.0, "item_id": float64(s.a.ID), "quantity": 2.0, "line_cost": "10.00"},
		}
		if lines, _ := body["lines"].([]any); fmt.Sprint(lines) != fmt.Sprint(wantLines) {
			t.Errorf("lines = %v, want %v", lines, wantLines)
		}
		if body["note"] != "dropped" || body["total_cost"] != "10.00" || body["version"] != 1.0 ||
			body["voided_at"] != nil || body["voided_by"] != nil || body["made_by"] != float64(s.root().ID) {
			t.Errorf("waste = %v", body)
		}
		for _, field := range []string{"created_at", "updated_at"} {
			if got, _ := body[field].(string); !utcSecond.MatchString(got) {
				t.Errorf("%s = %q, want an RFC 3339 UTC time", field, body[field])
			}
		}
		read := readJSON(t, s.get(wastePath(id), s.secret))
		if fmt.Sprint(read) != fmt.Sprint(body) {
			t.Errorf("GET = %v, want what the create answered, %v", read, body)
		}
		stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret))
		if stock["quantity"] != 8.0 || stock["value"] != "40.00" {
			t.Errorf("stock = %v, want 8 left at their cost", stock)
		}
	})
	t.Run("two lines add up", func(t *testing.T) {
		rec := s.postWaste(s.secret, fmt.Sprintf(
			`{"note":"flood","lines":[{"item_id":%d,"quantity":1},{"item_id":%d,"quantity":3}]}`, s.a.ID, s.b.ID), "")
		body := readCreated(t, rec)
		lines, _ := body["lines"].([]any)
		if len(lines) != 2 || lines[0].(map[string]any)["line_cost"] != "5.00" ||
			lines[1].(map[string]any)["line_cost"] != "4.50" || body["total_cost"] != "9.50" {
			t.Errorf("waste = %v, want lines costing 5.00 and 4.50 and a total of 9.50", body)
		}
	})
}

func TestCreateWasteRefusesBadBodies(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "1.00")
	good := oneWasteLine(s.a, 1, "x")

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
		{"a price", "application/json", `{"note":"x","lines":[{"item_id":1,"quantity":1,"unit_price":"1"}]}`, http.StatusBadRequest},
		{"a cost", "application/json", `{"note":"x","lines":[{"item_id":1,"quantity":1,"line_cost":"1"}]}`, http.StatusBadRequest},
		{"a quantity as a string", "application/json", `{"note":"x","lines":[{"item_id":1,"quantity":"1"}]}`, http.StatusBadRequest},
		{"a fractional quantity", "application/json", `{"note":"x","lines":[{"item_id":1,"quantity":1.5}]}`, http.StatusBadRequest},
		{"lines as an object", "application/json", `{"note":"x","lines":{}}`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/waste", strings.NewReader(tt.body))
			r.Header.Set("Authorization", "Bearer "+s.secret)
			if tt.contentType != "" {
				r.Header.Set("Content-Type", tt.contentType)
			}
			readProblem(t, s.serve(r), tt.want)
		})
	}
	if _, err := s.wastes.Get(t.Context(), 1); err == nil {
		t.Error("a refused request stored a waste")
	}
}

func TestCreateWasteReportsEveryBadField(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "1.00")

	tests := []struct {
		name string
		body string
		want []string
	}{
		{"no lines", `{"note":"x","lines":[]}`, []string{"/lines"}},
		{"no lines at all", `{"note":"x"}`, []string{"/lines"}},
		{"no note", fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":1}]}`, s.a.ID), []string{"/note"}},
		{"a blank note", oneWasteLine(s.a, 1, "   "), []string{"/note"}},
		{"a long note", oneWasteLine(s.a, 1, strings.Repeat("x", 501)), []string{"/note"}},
		{
			"a control character in the note",
			fmt.Sprintf(`{"note":"a\u0007","lines":[{"item_id":%d,"quantity":1}]}`, s.a.ID),
			[]string{"/note"},
		},
		{"a quantity of zero", oneWasteLine(s.a, 0, "x"), []string{"/lines/0/quantity"}},
		{"a quantity over its limit", oneWasteLine(s.a, 1000000001, "x"), []string{"/lines/0/quantity"}},
		{"an unknown item", `{"note":"x","lines":[{"item_id":99,"quantity":1}]}`, []string{"/lines/0/item_id"}},
		{"no item", `{"note":"x","lines":[{"quantity":1}]}`, []string{"/lines/0/item_id"}},
		{
			"an item twice",
			fmt.Sprintf(`{"note":"x","lines":[{"item_id":%[1]d,"quantity":1},{"item_id":%[1]d,"quantity":1}]}`, s.a.ID),
			[]string{"/lines/1/item_id"},
		},
		{
			"every bad line together",
			fmt.Sprintf(`{"note":"x","lines":[{"item_id":%d,"quantity":0},{"item_id":99,"quantity":1}]}`, s.a.ID),
			[]string{"/lines/0/quantity", "/lines/1/item_id"},
		},
		{
			"a bad note beside a bad line",
			fmt.Sprintf(`{"note":"","lines":[{"item_id":%d,"quantity":0}]}`, s.a.ID),
			[]string{"/note", "/lines/0/quantity"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readFieldErrors(t, s.postWaste(s.secret, tt.body, ""))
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
	if _, err := s.wastes.Get(t.Context(), 1); err == nil {
		t.Error("a refused request stored a waste")
	}
}

func TestCreateWasteBeforeACurrencyIsSetIsRefusedOnTheLines(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	a := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})
	s := wasteShop{shop: shop{fixture: f, secret: secret, a: a}, wastes: f.wastes}

	got := readFieldErrors(t, s.postWaste(secret, oneWasteLine(a, 1, "x"), ""))
	if len(got) != 1 || got["/lines"] == "" {
		t.Errorf("errors = %v, want one at /lines", got)
	}
}

func TestCreateWasteRefusesArchivedItemsAndLinesOverTheirStock(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 2, "1.00")
	s.buy(s.b, 5, "1.00")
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
		{"an archived item", oneWasteLine(old, 1, "x"), []string{"/lines/0/item_id: " + archivedReason}},
		{"more than is in stock", oneWasteLine(s.a, 3, "x"), []string{"/lines/0/quantity: Only 2 pcs in stock"}},
		{
			"every line that refuses the waste",
			fmt.Sprintf(`{"note":"x","lines":[{"item_id":%d,"quantity":3},{"item_id":%d,"quantity":1},{"item_id":%d,"quantity":1}]}`,
				s.a.ID, s.b.ID, old.ID),
			[]string{
				"/lines/0/quantity: Only 2 pcs in stock",
				"/lines/2/item_id: " + archivedReason,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.postWaste(s.secret, tt.body, "")
			got := readLineErrors(t, rec, "Some lines can't be wasted; errors says which and why.")
			if !slices.Equal(got, tt.want) {
				t.Errorf("errors = %q, want %q", got, tt.want)
			}
		})
	}
	if stock := readJSON(t, s.get(itemPath(s.b.ID)+"/stock", s.secret)); stock["quantity"] != 5.0 {
		t.Errorf("stock = %v, want 5 units, none wasted", stock)
	}
}

func TestCreateWasteRepliesToARepeatedIdempotencyKey(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 10, "1.00")
	body := oneWasteLine(s.a, 2, "x")

	first := s.postWaste(s.secret, body, "key-1")
	created := readCreated(t, first)
	if got := first.Header().Get("Idempotent-Replayed"); got != "" {
		t.Errorf("Idempotent-Replayed = %q on the first, want none", got)
	}
	again := s.postWaste(s.secret, body, "key-1")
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
		t.Errorf("stock = %v, want 8 units, wasted once", stock)
	}
	if rows := readJSON(t, s.get("/api/v1/waste", s.secret))["items"].([]any); len(rows) != 1 {
		t.Errorf("%d wastes, want 1", len(rows))
	}

	t.Run("the same key for another request", func(t *testing.T) {
		readProblem(t, s.postWaste(s.secret, oneWasteLine(s.a, 3, "x"), "key-1"), http.StatusUnprocessableEntity)
	})
	t.Run("a refused request keeps no key", func(t *testing.T) {
		readFieldErrors(t, s.postWaste(s.secret, oneWasteLine(s.a, 0, "x"), "key-2"))
		rec := s.postWaste(s.secret, oneWasteLine(s.a, 1, "x"), "key-2")
		readCreated(t, rec)
		if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
			t.Errorf("Idempotent-Replayed = %q, want none", got)
		}
	})
	t.Run("a bad key", func(t *testing.T) {
		for _, key := range []string{"a b", strings.Repeat("k", 65)} {
			readProblem(t, s.postWaste(s.secret, body, key), http.StatusBadRequest)
		}
	})
}

func TestGetWasteAnswers404ForAnythingUnknown(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 1, "1.00")
	s.waste(s.a, 1, "x")

	for _, target := range []string{
		"/api/v1/waste/99",
		"/api/v1/waste/0",
		"/api/v1/waste/01",
		"/api/v1/waste/abc",
		"/api/v1/waste/1/",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		})
	}
}

func TestListWastePagesNewestFirstThroughEveryWaste(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 10, "2.00")
	ids := []int64{}
	for range 5 {
		ids = append(ids, s.waste(s.a, 1, "x").ID)
	}
	slices.Reverse(ids)

	target := "/api/v1/waste?limit=2"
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

	row := readJSON(t, s.get("/api/v1/waste?limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	wantFields := []string{"created_at", "id", "line_count", "made_by", "note", "total_cost", "voided_at"}
	if keys := slices.Sorted(maps.Keys(row)); !slices.Equal(keys, wantFields) {
		t.Errorf("row fields = %v, want %v", keys, wantFields)
	}
	if row["line_count"] != 1.0 || row["total_cost"] != "2.00" || row["note"] != "x" || row["made_by"] != float64(s.root().ID) {
		t.Errorf("row = %v", row)
	}
}

func TestListWasteRowOfAVoidedWasteKeepsItsLinesAndCost(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "1.00")
	waste := s.waste(s.a, 3, "x")
	s.voidWasteDirect(waste)

	if rows := readJSON(t, s.get("/api/v1/waste", s.secret))["items"].([]any); len(rows) != 0 {
		t.Errorf("rows = %v, want the voided waste left out", rows)
	}
	row := readJSON(t, s.get("/api/v1/waste?voided=include&limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	if row["id"] != float64(waste.ID) || row["voided_at"] == nil || row["line_count"] != 1.0 || row["total_cost"] != "3.00" {
		t.Errorf("row = %v, want the voided waste with the 1 line and 3.00 it held", row)
	}
}

func TestListWasteFiltersOverTheAPI(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "1.00")
	s.buy(s.b, 5, "1.00")
	ann := s.user("ann")
	annSecret, _ := s.token(ann, auth.ScopeReadWrite)
	first := readCreated(t, s.postWaste(s.secret, oneWasteLine(s.a, 1, "Cracked_jar"), ""))
	second := readCreated(t, s.postWaste(annSecret, oneWasteLine(s.b, 1, "Fruit 100%"), ""))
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
			rows := readJSON(t, s.get("/api/v1/waste?"+tt.query, s.secret))["items"].([]any)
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
		body := readJSON(t, s.get("/api/v1/waste?limit=1&from="+today, s.secret))
		next, _ := body["next"].(string)
		if !strings.Contains(next, "from="+today) || !strings.Contains(next, "limit=1") || !strings.Contains(next, "cursor=") {
			t.Errorf("next = %q, want the filter, the limit and a cursor", next)
		}
	})
}

func TestListWasteRefusesWhatItCannotRead(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 1, "1.00")
	s.waste(s.a, 1, "x")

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
			readProblem(t, s.get("/api/v1/waste?"+query, s.secret), http.StatusBadRequest)
		})
	}
}

func TestListWasteWithNoneIsAnEmptyList(t *testing.T) {
	s := newWasteShop(t)
	body := readJSON(t, s.get("/api/v1/waste", s.secret))
	items, ok := body["items"].([]any)
	if !ok || len(items) != 0 {
		t.Errorf("items = %v, want []", body["items"])
	}
	if _, ok := body["next"]; ok {
		t.Error("an empty list has a next page")
	}
}

func TestWasteCursor(t *testing.T) {
	row := ledger.WasteRow{ID: 17, CreatedAt: time.UnixMilli(1_700_000_123_456)}
	got, ok := decodeDocumentCursor(wasteCursor(row))
	if !ok || got.ID != 17 || got.CreatedAt.UnixMilli() != 1_700_000_123_456 {
		t.Errorf("decode = %+v, %v; want the row's position", got, ok)
	}
}

func TestPutWasteAnswers200WithTheEditedWaste(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 10, "5.00")
	s.buy(s.b, 10, "2.00")
	waste := s.waste(s.a, 2, "x")

	t.Run("an edit", func(t *testing.T) {
		rec := s.sendJSON(http.MethodPut, wastePath(waste.ID), s.secret, oneWasteLine(s.a, 3, "changed"), `"1"`)
		body := readJSON(t, rec)
		if got := rec.Header().Get("ETag"); got != `"2"` {
			t.Errorf("ETag = %q, want %q", got, `"2"`)
		}
		if got := slices.Sorted(maps.Keys(body)); !slices.Equal(got, wasteFields) {
			t.Errorf("fields = %v, want %v", got, wasteFields)
		}
		if body["total_cost"] != "15.00" || body["version"] != 2.0 || body["note"] != "changed" {
			t.Errorf("waste = %v", body)
		}
		if read := readJSON(t, s.get(wastePath(waste.ID), s.secret)); fmt.Sprint(read) != fmt.Sprint(body) {
			t.Errorf("GET = %v, want what the edit answered, %v", read, body)
		}
	})
	t.Run("a line the edit removed is left out", func(t *testing.T) {
		rec := s.sendJSON(http.MethodPut, wastePath(waste.ID), s.secret, oneWasteLine(s.b, 1, "changed"), `"2"`)
		body := readJSON(t, rec)
		lines, _ := body["lines"].([]any)
		if len(lines) != 1 || body["total_cost"] != "2.00" || lines[0].(map[string]any)["item_id"] != float64(s.b.ID) {
			t.Errorf("waste = %v, want only the new line and its cost", body)
		}
	})
	t.Run("an edit that changes nothing keeps its version", func(t *testing.T) {
		rec := s.sendJSON(http.MethodPut, wastePath(waste.ID), s.secret, oneWasteLine(s.b, 1, "changed"), `"3"`)
		body := readJSON(t, rec)
		if got := rec.Header().Get("ETag"); got != `"3"` || body["version"] != 3.0 {
			t.Errorf("ETag = %q, waste = %v, want version 3", got, body)
		}
	})
}

func TestPutWasteAnswersTheFirstCheckThatFails(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 10, "5.00")
	waste := s.waste(s.a, 2, "x")
	voided := s.voidWasteDirect(s.waste(s.a, 1, "y"))
	good := oneWasteLine(s.a, 3, "x")
	bad := oneWasteLine(s.a, 0, "x")

	tests := []struct {
		name    string
		target  string
		body    string
		ifMatch string
		want    int
	}{
		{"no If-Match before a bad body", wastePath(99), "{", "", http.StatusPreconditionRequired},
		{"If-Match * is no If-Match", wastePath(waste.ID), good, "*", http.StatusPreconditionRequired},
		{"a bad body before an unknown waste", wastePath(99), "{", `"1"`, http.StatusBadRequest},
		{"an unknown field", wastePath(waste.ID), `{"note":"x","lines":[],"x":1}`, `"1"`, http.StatusBadRequest},
		{"an unknown waste before a stale ETag", wastePath(99), bad, `"9"`, http.StatusNotFound},
		{"a malformed ID", "/api/v1/waste/01", good, `"1"`, http.StatusNotFound},
		{"a stale ETag before a voided waste", wastePath(voided.ID), bad, `"1"`, http.StatusPreconditionFailed},
		{"a stale ETag", wastePath(waste.ID), good, `"9"`, http.StatusPreconditionFailed},
		{"a weak ETag", wastePath(waste.ID), good, `W/"1"`, http.StatusPreconditionFailed},
		{"a voided waste before bad values", wastePath(voided.ID), bad, `"2"`, http.StatusConflict},
		{"bad values", wastePath(waste.ID), bad, `"1"`, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, s.sendJSON(http.MethodPut, tt.target, s.secret, tt.body, tt.ifMatch), tt.want)
		})
	}
	if got, err := s.wastes.Get(t.Context(), waste.ID); err != nil || got.Version != 1 {
		t.Errorf("waste = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestPutWasteNamesEveryRefusedLine(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "1.00")
	s.buy(s.b, 5, "1.00")
	waste, _, err := s.wastes.Create(t.Context(), s.actor(), "", ledger.NewWaste{
		Note: "x",
		Lines: []ledger.NewWasteLine{
			{ItemID: s.a.ID, Quantity: 1},
			{ItemID: s.b.ID, Quantity: 1},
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
	rec := s.sendJSON(http.MethodPut, wastePath(waste.ID), s.secret, oneWasteLine(s.a, 2, "x"), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{
		fmt.Sprintf("/lines/0/item_id: Item %d (A-1) is archived; unarchive it first.", s.a.ID),
		fmt.Sprintf("/lines: Item %d (B-2) is archived; unarchive it first.", s.b.ID),
	}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestPutWasteNamesAShortfallAtItsLineAndDate(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "10.00")
	first := s.waste(s.a, 2, "x")
	second := s.waste(s.a, 3, "y")
	day := second.CreatedAt.UTC().Format(time.RFC3339)

	// Taking 3 in the first waste leaves the second short by 1.
	rec := s.sendJSON(http.MethodPut, wastePath(first.ID), s.secret, oneWasteLine(s.a, 3, "x"), `"1"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	want := []string{fmt.Sprintf("/lines/0/quantity: Item %d (A-1): stock would fall to -1 pcs on %s.", s.a.ID, day)}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	if got, err := s.wastes.Get(t.Context(), first.ID); err != nil || got.Version != 1 {
		t.Errorf("waste = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestVoidAndRestoreWasteAnswer200(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "10.00")
	waste := s.waste(s.a, 3, "x")

	rec := s.sendJSON(http.MethodPost, wastePath(waste.ID)+"/void", s.secret, "", `"1"`)
	body := readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"2"` {
		t.Errorf("void ETag = %q, want %q", got, `"2"`)
	}
	if got, _ := body["voided_at"].(string); !utcSecond.MatchString(got) {
		t.Errorf("voided_at = %v, want an RFC 3339 UTC time", body["voided_at"])
	}
	lines, _ := body["lines"].([]any)
	if body["voided_by"] != float64(s.root().ID) || body["total_cost"] != "30.00" || len(lines) != 1 {
		t.Errorf("voided waste = %v, want the voider, the cost and the line it held", body)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 5.0 {
		t.Errorf("stock = %v, want the 5 bought, the goods back", stock)
	}

	rec = s.sendJSON(http.MethodPost, wastePath(waste.ID)+"/restore", s.secret, "", `"2"`)
	body = readJSON(t, rec)
	if got := rec.Header().Get("ETag"); got != `"3"` {
		t.Errorf("restore ETag = %q, want %q", got, `"3"`)
	}
	if body["voided_at"] != nil || body["total_cost"] != "30.00" || body["version"] != 3.0 {
		t.Errorf("restored waste = %v, want it live with its cost at version 3", body)
	}
	if stock := readJSON(t, s.get(itemPath(s.a.ID)+"/stock", s.secret)); stock["quantity"] != 2.0 {
		t.Errorf("stock = %v, want the 2 left, the goods out again", stock)
	}
	if got := readJSON(t, s.get(wastePath(waste.ID), s.secret)); fmt.Sprint(got) != fmt.Sprint(body) {
		t.Errorf("GET = %v, want what the restore answered, %v", got, body)
	}
}

func TestVoidAndRestoreWasteAnswerTheFirstCheckThatFails(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "10.00")
	live := s.waste(s.a, 1, "x")
	voided := s.voidWasteDirect(s.waste(s.a, 1, "y"))

	tests := []struct {
		name    string
		target  string
		ifMatch string
		want    int
	}{
		{"void: no If-Match before an unknown waste", wastePath(99) + "/void", "", http.StatusPreconditionRequired},
		{"void: an unknown waste", wastePath(99) + "/void", `"1"`, http.StatusNotFound},
		{"void: a stale ETag", wastePath(voided.ID) + "/void", `"1"`, http.StatusPreconditionFailed},
		{"void: a voided waste", wastePath(voided.ID) + "/void", `"2"`, http.StatusConflict},
		{"restore: no If-Match", wastePath(99) + "/restore", "", http.StatusPreconditionRequired},
		{"restore: an unknown waste", wastePath(99) + "/restore", `"1"`, http.StatusNotFound},
		{"restore: a stale ETag", wastePath(voided.ID) + "/restore", `"1"`, http.StatusPreconditionFailed},
		{"restore: a waste that is not voided", wastePath(live.ID) + "/restore", `"1"`, http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, s.sendJSON(http.MethodPost, tt.target, s.secret, "", tt.ifMatch), tt.want)
		})
	}
	if got, err := s.wastes.Get(t.Context(), live.ID); err != nil || got.Version != 1 {
		t.Errorf("waste = version %d (%v), want it unchanged", got.Version, err)
	}
}

func TestVoidAndRestoreWasteNameAnArchivedItem(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "10.00")
	live := s.waste(s.a, 1, "x")
	voided := s.voidWasteDirect(s.waste(s.a, 1, "y"))
	if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
		t.Fatal(err)
	}
	want := []string{fmt.Sprintf("/lines: Item %d (A-1) is archived; unarchive it first.", s.a.ID)}

	tests := []struct {
		name    string
		target  string
		ifMatch string
	}{
		{"void", wastePath(live.ID) + "/void", `"1"`},
		{"restore", wastePath(voided.ID) + "/restore", `"2"`},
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

func TestRestoreWasteNamesAShortfallByItemAndDate(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 5, "10.00")
	voided := s.voidWasteDirect(s.waste(s.a, 3, "x"))
	s.waste(s.a, 4, "y")
	rec := s.sendJSON(http.MethodPost, wastePath(voided.ID)+"/restore", s.secret, "", `"2"`)
	got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
	// The shortfall is found at the first moment the item's stock goes below
	// zero, so it names the item and a time in UTC and not a figure fixed here.
	want := fmt.Sprintf("/lines: Item %d (A-1): stock would fall to ", s.a.ID)
	if len(got) != 1 || !strings.HasPrefix(got[0], want) || !strings.HasSuffix(got[0], "Z.") {
		t.Errorf("errors = %q, want one shortfall starting %q and naming a time in UTC", got, want)
	}
	if got, err := s.wastes.Get(t.Context(), voided.ID); err != nil || got.Version != 2 || got.VoidedAt.IsZero() {
		t.Errorf("waste = %+v (%v), want it still voided and unchanged", got, err)
	}
}
