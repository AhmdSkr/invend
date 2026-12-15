package api

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // so time zone names resolve on a system without the database

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

const reportsPath = "/api/v1/reports/"

// colaAndChips is a shop that bought 10 colas at 5.00 and sold 6 at 8.00, and
// bought 10 chips at 2.00 and sold 4 at 3.00.
func colaAndChips(t *testing.T, colaName string) (shop, catalog.Item, catalog.Item) {
	t.Helper()
	s := newShop(t)
	cola := s.item(catalog.NewItem{SKU: "COLA", Name: colaName, Category: "Drinks"})
	chips := s.item(catalog.NewItem{SKU: "CHIPS", Name: "Chips", Category: "Snacks"})
	s.buy(cola, 10, "5.00")
	s.sell(cola, 6, "8.00")
	s.buy(chips, 10, "2.00")
	s.sell(chips, 4, "3.00")
	return s, cola, chips
}

// reportItems is the rows of body keyed by the value of key.
func reportItems(t *testing.T, body map[string]any, key string) map[string]map[string]any {
	t.Helper()
	rows := map[string]map[string]any{}
	items, _ := body["items"].([]any)
	for _, raw := range items {
		row := raw.(map[string]any)
		name, _ := row[key].(string)
		rows[name] = row
	}
	return rows
}

// pick is the named members of row.
func pick(row map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		out[k] = row[k]
	}
	return out
}

func TestGetReportNeedsATokenAndEitherScopeReads(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.setCurrency("USD")
	for _, path := range []string{reportsPath + "profit", "/api/v1/export/items", "/api/v1/export/lines"} {
		rec := f.get(path, "")
		readProblem(t, rec, http.StatusUnauthorized)
	}
	for _, scope := range []auth.Scope{auth.ScopeRead, auth.ScopeReadWrite} {
		secret, _ := f.token(f.root(), scope)
		for _, path := range []string{reportsPath + "profit", reportsPath + "stock-value", "/api/v1/export/items", "/api/v1/export/lines"} {
			if rec := f.get(path, secret); rec.Code != http.StatusOK {
				t.Errorf("%s with %v: status = %d, want 200", path, scope, rec.Code)
			}
		}
	}
}

func TestGetReportProfitByItemCategoryAndDay(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")
	money := []string{"net_sales", "cost_of_sold", "gross_profit", "margin"}

	body := readJSON(t, s.get(reportsPath+"profit?group=item", s.secret))
	settings, _ := body["settings"].(map[string]any)
	if settings["report"] != "profit" || settings["group"] != "item" || settings["from"] == nil || settings["to"] == nil {
		t.Errorf("settings = %v, want the report, grouping and period", settings)
	}
	rows := reportItems(t, body, "item")
	if got := pick(rows["Cola"], append([]string{"sku", "sales", "net_quantity"}, money...)...); !reflect.DeepEqual(got, map[string]any{
		"sku": "COLA", "sales": 1.0, "net_quantity": 6.0, "net_sales": "48.00", "cost_of_sold": "30.00", "gross_profit": "18.00", "margin": "37.5",
	}) {
		t.Errorf("Cola = %v", got)
	}
	if got := pick(rows["Chips"], money...); !reflect.DeepEqual(got, map[string]any{
		"net_sales": "12.00", "cost_of_sold": "8.00", "gross_profit": "4.00", "margin": "33.3",
	}) {
		t.Errorf("Chips = %v", got)
	}
	wantTotals := map[string]any{
		"item": nil, "sku": nil, "sales": 2.0, "net_quantity": 10.0, "net_sales": "60.00",
		"cost_of_sold": "38.00", "gross_profit": "22.00", "margin": "36.7",
	}
	if !reflect.DeepEqual(body["totals"], wantTotals) {
		t.Errorf("totals = %v, want %v", body["totals"], wantTotals)
	}

	body = readJSON(t, s.get(reportsPath+"profit?group=category", s.secret))
	rows = reportItems(t, body, "category")
	if rows["Drinks"]["gross_profit"] != "18.00" || rows["Snacks"]["gross_profit"] != "4.00" {
		t.Errorf("categories = %v, want Drinks 18.00 and Snacks 4.00", rows)
	}

	body = readJSON(t, s.get(reportsPath+"profit", s.secret))
	days, _ := body["items"].([]any)
	if len(days) != 30 {
		t.Fatalf("days = %d, want the 30 of the default period", len(days))
	}
	if body["totals"].(map[string]any)["gross_profit"] != "22.00" {
		t.Errorf("totals = %v, want 22.00 profit", body["totals"])
	}
	if first := days[0].(map[string]any); first["day"] == nil || first["margin"] != nil {
		t.Errorf("first day = %v, want a day and no margin", first)
	}
}

func TestGetReportProfitTakesACategory(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")

	body := readJSON(t, s.get(reportsPath+"profit?group=item&category=Drinks", s.secret))
	if settings, _ := body["settings"].(map[string]any); settings["category"] != "Drinks" {
		t.Errorf("settings = %v, want the category", settings)
	}
	rows := reportItems(t, body, "item")
	if len(rows) != 1 || rows["Cola"]["gross_profit"] != "18.00" {
		t.Errorf("rows = %v, want Cola only", rows)
	}
	if got := body["totals"].(map[string]any)["gross_profit"]; got != "18.00" {
		t.Errorf("totals profit = %v, want 18.00", got)
	}
}

func TestGetReportStockMovementRowsAddUp(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")
	body := readJSON(t, s.get(reportsPath+"stock-movement?search=co", s.secret))
	rows := reportItems(t, body, "item")
	if len(rows) != 1 {
		t.Fatalf("rows = %v, want only Cola for search=co", rows)
	}
	body = readJSON(t, s.get(reportsPath+"stock-movement", s.secret))
	rows = reportItems(t, body, "item")
	for name, row := range rows {
		sum := row["opening"].(float64) + row["bought"].(float64) + row["sold"].(float64) + row["other"].(float64)
		if sum != row["closing"].(float64) {
			t.Errorf("%s: opening, bought, sold and other add to %v, closing is %v", name, sum, row["closing"])
		}
	}
	if rows["Cola"]["bought"] != 10.0 || rows["Cola"]["sold"] != -6.0 || rows["Cola"]["closing"] != 4.0 {
		t.Errorf("Cola = %v, want 10 bought, -6 sold, 4 closing", rows["Cola"])
	}
	if rows["Chips"]["closing"] != 6.0 {
		t.Errorf("Chips = %v, want 6 closing", rows["Chips"])
	}
	totals := body["totals"].(map[string]any)
	if totals["bought"] != 20.0 || totals["closing"] != 10.0 || totals["sku"] != nil {
		t.Errorf("totals = %v, want 20 bought and 10 closing", totals)
	}
	only := readJSON(t, s.get(reportsPath+"stock-movement?category=Snacks", s.secret))
	if got := reportItems(t, only, "item"); len(got) != 1 || got["Chips"] == nil {
		t.Errorf("Snacks rows = %v, want only Chips", got)
	}
}

func TestGetReportStockValueHasNoPeriod(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")
	body := readJSON(t, s.get(reportsPath+"stock-value?group=item", s.secret))
	settings, _ := body["settings"].(map[string]any)
	if _, has := settings["from"]; has {
		t.Errorf("settings = %v, want no period", settings)
	}
	if _, has := settings["to"]; has {
		t.Errorf("settings = %v, want no period", settings)
	}
	rows := reportItems(t, body, "item")
	if rows["Cola"]["value"] != "20.00" || rows["Cola"]["quantity"] != 4.0 || rows["Chips"]["value"] != "12.00" {
		t.Errorf("rows = %v, want Cola 4 worth 20.00 and Chips worth 12.00", rows)
	}
	if rows["Cola"]["last_movement"] == nil {
		t.Errorf("Cola = %v, want a last movement day", rows["Cola"])
	}
	if totals := body["totals"].(map[string]any); totals["value"] != "32.00" || totals["quantity"] != 10.0 || totals["last_movement"] != nil {
		t.Errorf("totals = %v, want 32.00 and 10 with no last movement", totals)
	}
	byCategory := reportItems(t, readJSON(t, s.get(reportsPath+"stock-value?group=category", s.secret)), "category")
	if byCategory["Drinks"]["value"] != "20.00" {
		t.Errorf("categories = %v, want Drinks 20.00", byCategory)
	}
}

func TestGetReportLossesCountsWaste(t *testing.T) {
	t.Parallel()
	s, cola, _ := colaAndChips(t, "Cola")
	if _, _, err := s.wastes.Create(t.Context(), s.actor(), "", ledger.NewWaste{
		Note: "dropped", Lines: []ledger.NewWasteLine{{ItemID: cola.ID, Quantity: 2}},
	}); err != nil {
		t.Fatal(err)
	}
	body := readJSON(t, s.get(reportsPath+"losses?group=item", s.secret))
	row := reportItems(t, body, "item")["Cola"]
	if row["units_wasted"] != 2.0 || row["cost_wasted"] != "10.00" || row["stock_lost"] != "10.00" {
		t.Errorf("Cola = %v, want 2 units wasted costing 10.00", row)
	}
	if body["totals"].(map[string]any)["stock_lost"] != "10.00" {
		t.Errorf("totals = %v, want 10.00 lost", body["totals"])
	}
}

func TestGetReportSalesAndPurchasesAddsUpUnitsAndMoney(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")
	body := readJSON(t, s.get(reportsPath+"sales-and-purchases?group=item", s.secret))
	rows := reportItems(t, body, "item")
	want := map[string]any{"units_sold": 6.0, "net_sales": "48.00", "units_bought": 10.0, "net_purchases": "50.00"}
	if got := pick(rows["Cola"], "units_sold", "net_sales", "units_bought", "net_purchases"); !reflect.DeepEqual(got, want) {
		t.Errorf("Cola = %v, want %v", got, want)
	}
	if got := pick(body["totals"].(map[string]any), "units_sold", "net_sales", "units_bought", "net_purchases"); !reflect.DeepEqual(got, map[string]any{
		"units_sold": 10.0, "net_sales": "60.00", "units_bought": 20.0, "net_purchases": "70.00",
	}) {
		t.Errorf("totals = %v", got)
	}
	filtered := readJSON(t, s.get(reportsPath+"sales-and-purchases?group=item&category=Snacks", s.secret))
	if got := reportItems(t, filtered, "item"); len(got) != 1 || got["Chips"] == nil {
		t.Errorf("Snacks rows = %v, want only Chips", got)
	}
}

func TestGetReportPagesWalkEveryRowOnce(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")
	for _, path := range []string{reportsPath + "profit", reportsPath + "stock-movement", reportsPath + "profit?group=item"} {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		whole := readJSON(t, s.get(path, s.secret))["items"].([]any)
		var walked []any
		next := path + sep + "limit=1"
		for pages := 0; next != ""; pages++ {
			if pages > len(whole)+1 {
				t.Fatalf("%s: more pages than rows", path)
			}
			body := readJSON(t, s.get(next, s.secret))
			items := body["items"].([]any)
			if len(items) != 1 {
				t.Fatalf("%s: a page holds %d rows, want 1", path, len(items))
			}
			if body["totals"] == nil || body["settings"] == nil {
				t.Errorf("%s: a page lacks its settings or totals", path)
			}
			walked = append(walked, items...)
			next, _ = body["next"].(string)
		}
		if !reflect.DeepEqual(walked, whole) {
			t.Errorf("%s: walking with limit=1 gave %d rows that differ from the %d unpaged", path, len(walked), len(whole))
		}
	}
	last := readJSON(t, s.get(reportsPath+"profit?limit=100", s.secret))
	if _, has := last["next"]; has {
		t.Errorf("the only page has next %v", last["next"])
	}
}

func TestGetReportOfAnEmptyShopHasZeroTotals(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.setCurrency("USD")
	secret, _ := f.token(f.root(), auth.ScopeRead)
	body := readJSON(t, f.get(reportsPath+"profit?group=item", secret))
	if items, _ := body["items"].([]any); len(items) != 0 {
		t.Errorf("items = %v, want none", items)
	}
	totals := body["totals"].(map[string]any)
	if totals["net_sales"] != "0.00" || totals["sales"] != 0.0 || totals["margin"] != nil {
		t.Errorf("totals = %v, want zeros and no margin", totals)
	}
	if !strings.Contains(f.get(reportsPath+"profit?group=item", secret).Body.String(), `"items":[]`) {
		t.Error("an empty page is not []")
	}
}

func TestGetReportUnknownNameIsNotFound(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	readProblem(t, f.get(reportsPath+"nonsense", secret), http.StatusNotFound)
}

func TestGetReportNamesTheBadParameterByPointer(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.setCurrency("USD")
	secret, _ := f.token(f.root(), auth.ScopeRead)
	tests := []struct{ query, pointer string }{
		{"from=yesterday", "/from"},
		{"to=2026-02-30", "/to"},
		{"from=2026-02-01&to=2026-01-01", "/from"},
		{"from=2010-01-01&to=2026-01-01", "/to"},
		{"group=hour", "/group"},
		{"tz=Mars/Olympus", "/tz"},
		{"tz=UTC&tz=UTC", "/tz"},
		{"limit=0", "/limit"},
		{"limit=101", "/limit"},
		{"limit=many", "/limit"},
		{"cursor=1", "/cursor"},
		{"cursor=!!", "/cursor"},
		{"format=pdf", "/format"},
		{"format=", "/format"},
		{"format=csv&format=csv", "/format"},
	}
	for _, tt := range tests {
		p := readProblem(t, f.get(reportsPath+"profit?"+tt.query, secret), http.StatusBadRequest)
		if len(p.Errors) == 0 || p.Errors[0].Pointer != tt.pointer || p.Errors[0].Detail == "" {
			t.Errorf("%s: errors = %+v, want one at %s", tt.query, p.Errors, tt.pointer)
		}
	}
	p := readProblem(t, f.get(reportsPath+"profit?from=x&to=y&group=hour", secret), http.StatusBadRequest)
	if len(p.Errors) != 3 {
		t.Errorf("errors = %+v, want each of the three faults", p.Errors)
	}
	long := strings.Repeat("a", 201)
	p = readProblem(t, f.get(reportsPath+"stock-movement?search="+long, secret), http.StatusBadRequest)
	if len(p.Errors) != 1 || p.Errors[0].Pointer != "/search" {
		t.Errorf("errors = %+v, want one at /search", p.Errors)
	}
	// A file ignores the paging, so a bad limit does not stop it.
	if rec := f.get(reportsPath+"profit?format=csv&limit=0&cursor=zz", secret); rec.Code != http.StatusOK {
		t.Errorf("csv with a bad limit: status = %d, want 200", rec.Code)
	}
}

func TestGetReportDownloadsTheWholeReportAsCSVOrXLSX(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "=1+1")

	rec := s.get(reportsPath+"profit?group=item&format=csv&limit=1", s.secret)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/csv", ct)
	}
	disposition := rec.Header().Get("Content-Disposition")
	if !strings.HasPrefix(disposition, `attachment; filename="profit-`) || !strings.HasSuffix(disposition, `.csv"`) {
		t.Errorf("Content-Disposition = %q, want an attachment named for the report and period", disposition)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "'=1+1,COLA") || strings.Contains(body, "\n=1+1") {
		t.Errorf("body = %q, want the formula-looking name written as '=1+1", body)
	}
	if !strings.Contains(body, "Chips,CHIPS") {
		t.Errorf("body = %q, want every row although limit is 1", body)
	}

	rec = s.get(reportsPath+"stock-value?format=xlsx", s.secret)
	if rec.Code != http.StatusOK {
		t.Fatalf("xlsx status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Errorf("xlsx Content-Type = %q", ct)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="stock-value.xlsx"` {
		t.Errorf("xlsx Content-Disposition = %q, want a name with no dates", got)
	}
	if _, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len())); err != nil {
		t.Errorf("the xlsx is not a zip: %v", err)
	}
}

func TestGetReportRefusesAFileOfMoreRowsThanASheetHolds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.setCurrency("USD")
	secret, _ := f.token(f.root(), auth.ScopeRead)
	if _, err := f.db.ExecContext(t.Context(), `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 100001)
		INSERT INTO items (sku, name, created_at, updated_at) SELECT 'S' || i, 'Item ' || i, 0, 0 FROM n; INSERT INTO item_stock (item_id, quantity, value) SELECT id, 1, 100 FROM items`); err != nil {
		t.Fatal(err)
	}
	p := readProblem(t, f.get(reportsPath+"stock-value?group=item&format=csv", secret), http.StatusUnprocessableEntity)
	if !strings.Contains(p.Detail, "narrow the period") {
		t.Errorf("detail = %q, want it to say to narrow the period", p.Detail)
	}
}

func TestGetReportCountsDaysInTheTimeZone(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.buy(s.a, 1, "5.00")
	sale := s.sell(s.a, 1, "8.00")
	// 20:00 UTC is 05:00 the next day in Tokyo.
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -3)
	if _, err := s.db.ExecContext(t.Context(), "UPDATE sales SET created_at = ?, version = version + 1 WHERE id = ?",
		day.Add(20*time.Hour).UnixMilli(), sale.ID); err != nil {
		t.Fatal(err)
	}
	netSales := func(query string) any {
		body := readJSON(t, s.get(reportsPath+"profit?"+query, s.secret))
		return body["totals"].(map[string]any)["net_sales"]
	}
	d0, d1 := day.Format("2006-01-02"), day.AddDate(0, 0, 1).Format("2006-01-02")
	if got := netSales("from=" + d0 + "&to=" + d0); got != "8.00" {
		t.Errorf("UTC day of the sale = %v, want 8.00", got)
	}
	if got := netSales("tz=Asia/Tokyo&from=" + d0 + "&to=" + d0); got != "0.00" {
		t.Errorf("Tokyo day of the UTC date = %v, want nothing", got)
	}
	if got := netSales("tz=Asia/Tokyo&from=" + d1 + "&to=" + d1); got != "8.00" {
		t.Errorf("next Tokyo day = %v, want the sale", got)
	}
}

func TestExportItemsDownloadsEveryItemIncludingArchived(t *testing.T) {
	t.Parallel()
	s, _, chips := colaAndChips(t, "=1+1")
	if _, err := s.items.Archive(t.Context(), s.actor(), chips.ID); err != nil {
		t.Fatal(err)
	}
	rec := s.get("/api/v1/export/items", s.secret)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q, want CSV by default", ct)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="items.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	body := rec.Body.String()
	for _, want := range []string{"Low-stock threshold", "'=1+1", "Chips", "Apple", "20.00", "12.00"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q: %q", want, body)
		}
	}
	rec = s.get("/api/v1/export/items?format=xlsx", s.secret)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Disposition") != `attachment; filename="items.xlsx"` {
		t.Errorf("xlsx: status %d, disposition %q", rec.Code, rec.Header().Get("Content-Disposition"))
	}
	readProblem(t, s.get("/api/v1/export/items?format=pdf", s.secret), http.StatusBadRequest)
}

func TestExportLinesDownloadsTheLinesOfThePeriod(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")
	rec := s.get("/api/v1/export/lines", s.secret)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body)
	}
	disposition := rec.Header().Get("Content-Disposition")
	if !strings.HasPrefix(disposition, `attachment; filename="lines-`) || !strings.HasSuffix(disposition, `.csv"`) {
		t.Errorf("Content-Disposition = %q", disposition)
	}
	body := rec.Body.String()
	for _, want := range []string{"Kind,Document,Line,Date", "purchase,", "sale,", "COLA", "48.00", ",no"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q: %q", want, body)
		}
	}

	old := time.Now().UTC().AddDate(0, 0, -400).Format("2006-01-02")
	older := time.Now().UTC().AddDate(0, 0, -399).Format("2006-01-02")
	empty := s.get("/api/v1/export/lines?from="+old+"&to="+older+"&format=xlsx", s.secret)
	if empty.Code != http.StatusOK || empty.Header().Get("Content-Disposition") != `attachment; filename="lines-`+old+"-"+older+`.xlsx"` {
		t.Errorf("xlsx: status %d, disposition %q", empty.Code, empty.Header().Get("Content-Disposition"))
	}
	for query, pointer := range map[string]string{
		"from=2010-01-01&to=2026-01-01": "/to",
		"from=x":                        "/from",
		"tz=Mars/Olympus":               "/tz",
		"format=pdf":                    "/format",
	} {
		p := readProblem(t, s.get("/api/v1/export/lines?"+query, s.secret), http.StatusBadRequest)
		if len(p.Errors) == 0 || p.Errors[0].Pointer != pointer {
			t.Errorf("%s: errors = %+v, want one at %s", query, p.Errors, pointer)
		}
	}
}

func TestReportRoutesTakeOnlyGet(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	for _, path := range []string{reportsPath + "profit", "/api/v1/export/items", "/api/v1/export/lines"} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.Header.Set("Authorization", "Bearer "+s.secret)
		s.api.ServeHTTP(rec, r)
		readProblem(t, rec, http.StatusMethodNotAllowed)
	}
}

func TestReportRoutesRefuseARepeatedParameterNamingIt(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")
	for _, route := range []string{reportsPath + "stock-movement?", "/api/v1/export/lines?"} {
		for _, param := range []string{"from", "to", "group", "category", "search", "tz", "format"} {
			value := map[string]string{"from": "2026-01-01", "to": "2026-01-02", "group": "item", "tz": "UTC", "format": "csv"}[param]
			if value == "" {
				value = "x"
			}
			p := readProblem(t, s.get(route+param+"="+value+"&"+param+"="+value, s.secret), http.StatusBadRequest)
			if len(p.Errors) != 1 || p.Errors[0].Pointer != "/"+param {
				t.Errorf("%s%s repeated: errors = %+v, want one at /%s", route, param, p.Errors, param)
			}
		}
	}
	p := readProblem(t, s.get("/api/v1/export/items?format=csv&format=csv", s.secret), http.StatusBadRequest)
	if len(p.Errors) != 1 || p.Errors[0].Pointer != "/format" {
		t.Errorf("items export: errors = %+v, want one at /format", p.Errors)
	}
}

func TestReportGroupAndCategoryAreReadExactly(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")

	p := readProblem(t, s.get(reportsPath+"profit?group=%20day", s.secret), http.StatusBadRequest)
	if len(p.Errors) != 1 || p.Errors[0].Pointer != "/group" {
		t.Errorf("a group with a space: errors = %+v, want one at /group", p.Errors)
	}
	if rec := s.get(reportsPath+"profit?group=", s.secret); rec.Code != http.StatusOK {
		t.Errorf("an empty group: status = %d, want the default", rec.Code)
	}
	if rec := s.get(reportsPath+"profit?group=item&category=Drinks", s.secret); rec.Code != http.StatusOK {
		t.Fatalf("category: status = %d", rec.Code)
	}
	body := readJSON(t, s.get(reportsPath+"profit?group=item&category=%20Drinks%20", s.secret))
	if rows := reportItems(t, body, "item"); len(rows) != 0 {
		t.Errorf("a category with spaces matched %v, want nothing", rows)
	}
}

func TestReportFormatIsExactlyCSVOrXLSX(t *testing.T) {
	t.Parallel()
	s, _, _ := colaAndChips(t, "Cola")
	for _, route := range []string{reportsPath + "profit", "/api/v1/export/items", "/api/v1/export/lines"} {
		for _, format := range []string{"XLSX", "Csv", ".csv", "%20csv", "csv%20", "", "pdf"} {
			p := readProblem(t, s.get(route+"?format="+format, s.secret), http.StatusBadRequest)
			if len(p.Errors) != 1 || p.Errors[0].Pointer != "/format" {
				t.Errorf("%s format=%q: errors = %+v, want one at /format", route, format, p.Errors)
			}
		}
		for _, format := range []string{"csv", "xlsx"} {
			if rec := s.get(route+"?format="+format, s.secret); rec.Code != http.StatusOK {
				t.Errorf("%s format=%s: status = %d, want 200", route, format, rec.Code)
			}
		}
	}
}
