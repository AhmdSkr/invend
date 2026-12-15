package web

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/report"
	"github.com/AhmdSkr/invend/internal/tabular"
)

// getAs sends a GET as the session token, with a zone cookie when zone is not
// empty.
func (s *testSite) getAs(t *testing.T, target, token, zone string) *httptest.ResponseRecorder {
	t.Helper()
	cookies := []*http.Cookie{session(token)}
	if zone != "" {
		cookies = append(cookies, &http.Cookie{Name: zoneCookie, Value: zone})
	}
	return s.doWith(t, http.MethodGet, target, nil, cookies...)
}

// footRow is the cells of the totals row of the page's table.
func footRow(t *testing.T, body string) []string {
	t.Helper()
	_, foot, ok := strings.Cut(body, "<tfoot")
	if !ok {
		t.Fatal("the table has no foot")
	}
	foot, _, _ = strings.Cut(foot, "</tfoot>")
	tags := regexp.MustCompile(`<[^>]*>`)
	var cells []string
	for _, m := range regexp.MustCompile(`(?s)<td[^>]*>(.*?)</td>`).FindAllStringSubmatch(foot, -1) {
		cells = append(cells, strings.ReplaceAll(tags.ReplaceAllString(m[1], ""), "&nbsp;", " "))
	}
	return cells
}

// colaAndChips is a worked example: 10 colas bought at 1.00, 4 sold at 2.50,
// and 10 chips bought at 2.00, 2 sold at 3.00, in two sales.
func (s *testSite) colaAndChips(t *testing.T) (cola, chips catalog.Item) {
	t.Helper()
	cola = s.addItem(t, catalog.NewItem{SKU: "COLA", Name: "Cola", Category: "Drinks"})
	chips = s.addItem(t, catalog.NewItem{SKU: "CHIP", Name: "Chips", Category: "Snacks"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(cola, 10, "1.00"), line(chips, 10, "2.00")}})
	s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(cola, 4, "2.50")}})
	s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(chips, 2, "3.00")}})
	return cola, chips
}

func rowFor(t *testing.T, body, first string) []string {
	t.Helper()
	for _, row := range tableRows(body) {
		if len(row) > 0 && row[0] == first {
			return row
		}
	}
	t.Fatalf("no row starts with %q in %v", first, tableRows(body))
	return nil
}

func TestTheReportsIndexListsTheFiveReportsAndTheDownloads(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	rec := s.getAs(t, "/reports", root, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /reports = %d", rec.Code)
	}
	body := rec.Body.String()
	defs := report.Defs()
	if len(defs) != 5 {
		t.Fatalf("%d reports", len(defs))
	}
	for _, d := range defs {
		for _, want := range []string{`href="/reports/` + string(d.Name) + `"`, d.Title, d.Blurb} {
			if !strings.Contains(body, want) {
				t.Errorf("the index is missing %q", want)
			}
		}
	}
	for _, want := range []string{`href="/reports/download/items.csv"`, `action="/reports/download/lines.csv"`, `name="from"`, `name="to"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the index is missing %q", want)
		}
	}
	if !strings.Contains(body, `href="/reports"`) || !strings.Contains(body, " menu-active") {
		t.Error("the sidebar does not offer Reports as the current section")
	}
}

func TestEveryReportPageRendersForAnEmptyShopAndSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	for _, d := range report.Defs() {
		t.Run(string(d.Name), func(t *testing.T) {
			rec := s.getAs(t, "/reports/"+string(d.Name), root, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d", rec.Code)
			}
			body := rec.Body.String()
			want := "There are no documents in this period."
			if !d.HasPeriod {
				want = "There is no stock to show."
			}
			if !strings.Contains(body, want) {
				t.Errorf("the page does not say %q", want)
			}
			foot := footRow(t, body)
			if len(foot) == 0 || foot[0] != "Total, all rows" {
				t.Fatalf("totals row = %q", foot)
			}
			for _, c := range foot[1:] {
				if c != "0" && c != "0.00" && c != "–" && c != "+0" && c != "0.0%" {
					t.Errorf("a total is %q, want zero", c)
				}
			}
		})
	}
}

func TestTheProfitReportListsItemsByProfit(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	cola, _ := s.colaAndChips(t)

	t.Run("by item", func(t *testing.T) {
		body := s.getAs(t, "/reports/profit?group=item", root, "").Body.String()
		for first, want := range map[string]string{
			"Cola":  "Cola|COLA|1|4|10.00|4.00|6.00|60.0%",
			"Chips": "Chips|CHIP|1|2|6.00|4.00|2.00|33.3%",
		} {
			if got := strings.Join(rowFor(t, body, first), "|"); got != want {
				t.Errorf("row = %q, want %q", got, want)
			}
		}
		if got := strings.Join(footRow(t, body), "|"); got != "Total, all rows|–|2|6|16.00|8.00|8.00|50.0%" {
			t.Errorf("totals = %q", got)
		}
		if !strings.Contains(body, `href="`+itemPath(cola.ID)+`"`) {
			t.Error("an item row does not lead to the item")
		}
		if !strings.Contains(body, "Net sales (USD)") {
			t.Error("a money column does not name the currency")
		}
	})
	t.Run("by category", func(t *testing.T) {
		body := s.getAs(t, "/reports/profit?group=category", root, "").Body.String()
		if got := strings.Join(rowFor(t, body, "Drinks"), "|"); got != "Drinks|1|4|10.00|4.00|6.00|60.0%" {
			t.Errorf("row = %q", got)
		}
		if got := strings.Join(rowFor(t, body, "Snacks"), "|"); got != "Snacks|1|2|6.00|4.00|2.00|33.3%" {
			t.Errorf("row = %q", got)
		}
	})
	t.Run("by day", func(t *testing.T) {
		body := s.getAs(t, "/reports/profit?group=day&from="+time.Now().UTC().Format("2006-01-02"), root, "").Body.String()
		today := time.Now().UTC().Format("2 Jan 2006")
		if got := strings.Join(rowFor(t, body, today), "|"); got != today+"|2|6|16.00|8.00|8.00|50.0%" {
			t.Errorf("row = %q", got)
		}
	})
	t.Run("a clerk sees the cost", func(t *testing.T) {
		body := s.getAs(t, "/reports/profit?group=item", s.signInClerk(t), "").Body.String()
		if got := strings.Join(rowFor(t, body, "Cola"), "|"); got != "Cola|COLA|1|4|10.00|4.00|6.00|60.0%" {
			t.Errorf("a clerk's row = %q", got)
		}
	})
}

// manyItems stocks 3 of each of n items of a category, named "Item 01" on.
func (s *testSite) manyItems(t *testing.T, n int, category string) {
	t.Helper()
	var lines []ledger.NewLine
	for i := 1; i <= n; i++ {
		item := s.addItem(t, catalog.NewItem{SKU: fmt.Sprintf("SKU%02d", i), Name: fmt.Sprintf("Item %02d", i), Category: category})
		lines = append(lines, line(item, 3, "2.00"))
	}
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: lines})
}

func TestALongTableKeepsItsFilterInThePagerAndItsTotalsOnEveryPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.manyItems(t, 25, "Toys")

	first := s.getAs(t, "/reports/stock-value?group=item&category=Toys", root, "").Body.String()
	if got := len(tableRows(first)); got != 20 {
		t.Errorf("page 1 has %d rows, want 20", got)
	}
	for _, want := range []string{`report.page=2`, `category=Toys`, `group=item`, `hx-target="#table-report"`} {
		if !strings.Contains(first, want) {
			t.Errorf("the pager is missing %q", want)
		}
	}
	if !strings.Contains(first, "Showing 1–20 of 25") {
		t.Error("the pager does not say what it shows")
	}

	second := s.getAs(t, "/reports/stock-value?group=item&category=Toys&report.page=2", root, "").Body.String()
	if got := len(tableRows(second)); got != 5 {
		t.Errorf("page 2 has %d rows, want 5", got)
	}
	for _, body := range []string{first, second} {
		if got := strings.Join(footRow(t, body), "|"); got != "Total, all rows|–|75|150.00|–" {
			t.Errorf("totals = %q", got)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/reports/stock-value?group=item&category=Toys&report.page=2", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-report")
	req.AddCookie(session(root))
	frag := httptest.NewRecorder()
	s.h.ServeHTTP(frag, req)
	if strings.Contains(frag.Body.String(), "<html") || !strings.Contains(frag.Body.String(), "<tfoot") {
		t.Error("htmx did not get the table alone")
	}
}

func TestABadDateShowsAnErrorAndNoTable(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.getAs(t, "/reports/profit?from=yesterday", root, "").Body.String()
	if !strings.Contains(body, "a day is written YYYY-MM-DD") || !strings.Contains(body, `role="alert"`) {
		t.Error("the page does not say what is wrong")
	}
	if strings.Contains(body, "<table") || strings.Contains(body, "<tfoot") {
		t.Error("the page shows a table")
	}
	if strings.Contains(body, `value="yesterday"`) {
		t.Error("the bad date is put back in the date input")
	}
	if !strings.Contains(body, `id="report-from" name="from" value=""`) {
		t.Error("the from input is not left empty")
	}
}

func TestAReportThatDoesNotExistIsNotFound(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	for _, target := range []string{"/reports/nope", "/reports/nope.csv", "/reports/profit.pdf", "/reports/nope/print"} {
		if got := s.getAs(t, target, root, "").Code; got != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, got)
		}
	}
}

func TestReportPagesNeedASignIn(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	for _, target := range []string{"/reports", "/reports/profit", "/reports/profit.csv", "/reports/profit/print",
		"/reports/download/items.csv", "/reports/download/lines.csv"} {
		wantRedirect(t, s.do(t, http.MethodGet, target, nil, ""), "/sign-in")
	}
}

func TestAReportDownloadHoldsTheWholeTableNotThePage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.manyItems(t, 25, "Toys")
	evil := s.addItem(t, catalog.NewItem{SKU: "EVIL", Name: "=1+1", Category: "Toys"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(evil, 1, "1.00")}})

	rec := s.getAs(t, "/reports/stock-value.csv?group=item&category=Toys", root, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != tabular.CSV.ContentType {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="stock-value.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "\ufeff") {
		t.Error("the file has no byte order mark")
	}
	if got := strings.Count(body, "\r\nItem "); got != 25 {
		t.Errorf("%d item rows besides the formula one, want all 25", got)
	}
	for _, want := range []string{"Item,SKU,Quantity,Value,Last movement", "'=1+1,EVIL,1,1.00"} {
		if !strings.Contains(body, want) {
			t.Errorf("the file is missing %q", want)
		}
	}

	x := s.getAs(t, "/reports/stock-value.xlsx?group=item&category=Toys", root, "")
	if got := x.Header().Get("Content-Type"); got != tabular.XLSX.ContentType {
		t.Errorf("xlsx Content-Type = %q", got)
	}
	if got := x.Header().Get("Content-Disposition"); got != `attachment; filename="stock-value.xlsx"` {
		t.Errorf("xlsx Content-Disposition = %q", got)
	}
	zr, err := zip.NewReader(bytes.NewReader(x.Body.Bytes()), int64(x.Body.Len()))
	if err != nil {
		t.Fatalf("not a workbook: %v", err)
	}
	var all strings.Builder
	for _, f := range zr.File {
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		r.Close()
		all.Write(b)
	}
	if !strings.Contains(all.String(), "&#39;=1+1") && !strings.Contains(all.String(), "'=1+1") {
		t.Error("the workbook does not protect the formula-looking name")
	}
	if !strings.Contains(all.String(), "Item 25") || !strings.Contains(all.String(), "Item 21") {
		t.Error("the workbook does not hold every row")
	}
}

func TestAPeriodReportDownloadIsNamedForItsDays(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.colaAndChips(t)
	today := time.Now().UTC().Format("2006-01-02")
	rec := s.getAs(t, "/reports/profit.csv?group=item&from=2026-01-01&to="+today, root, "")
	if got, want := rec.Header().Get("Content-Disposition"), `attachment; filename="profit-2026-01-01-`+today+`.csv"`; got != want {
		t.Errorf("Content-Disposition = %q, want %q", got, want)
	}
	for _, want := range []string{"Item,SKU,Sales,Net quantity,Net sales,Cost of what was sold,Gross profit,Margin", "Cola,COLA,1,4,10.00,4.00,6.00,60.0"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("the file is missing %q", want)
		}
	}
	if got := s.getAs(t, "/reports/profit.csv?from=nope", root, "").Code; got != http.StatusBadRequest {
		t.Errorf("a bad date = %d, want 400", got)
	}
}

func TestADocumentTooBigForAFileIsRefusedAsTooManyRows(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rows := make([][]any, tabular.MaxRows+1)
	for i := range rows {
		rows[i] = []any{int64(i)}
	}
	doc := tabular.Document{Sheet: tabular.Sheet{Name: "Big", Columns: []tabular.Column{{Key: "n", Label: "N"}}, Rows: rows}}
	req := httptest.NewRequest(http.MethodGet, "/reports/profit.csv", nil)
	rec := httptest.NewRecorder()
	s.site.sendFile(rec, req, tabular.CSV, "big.csv", doc)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Narrow the period") {
		t.Errorf("got %d %q, want 422 asking to narrow the period", rec.Code, rec.Body)
	}
	if rec.Header().Get("Content-Disposition") != "" {
		t.Error("an error page is sent as a file")
	}
}

func TestTheItemsAndLinesDownloads(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.colaAndChips(t)

	items := s.getAs(t, "/reports/download/items.csv", root, "")
	if items.Code != http.StatusOK || items.Header().Get("Content-Disposition") != `attachment; filename="items.csv"` {
		t.Fatalf("items.csv = %d %q", items.Code, items.Header().Get("Content-Disposition"))
	}
	for _, want := range []string{
		"ID,SKU,Name,Description,Unit,Category,Tags,Selling price,Currency,Low-stock threshold,Archived,Created,Updated,Stock,Stock value",
		"COLA,Cola,,pcs,Drinks,,,USD,", ",6,6.00", ",8,16.00",
	} {
		if !strings.Contains(items.Body.String(), want) {
			t.Errorf("items.csv is missing %q", want)
		}
	}

	today := time.Now().UTC().Format("2006-01-02")
	lines := s.getAs(t, "/reports/download/lines.csv?from=2026-01-01&to="+today, root, "")
	if got, want := lines.Header().Get("Content-Disposition"), `attachment; filename="lines-2026-01-01-`+today+`.csv"`; got != want {
		t.Errorf("Content-Disposition = %q, want %q", got, want)
	}
	for _, want := range []string{"Kind,Document,Line,Date,SKU,Item,Quantity,Expected,Unit amount,Line total,Voided", ",COLA,Cola,4,,2.50,10.00,no", "purchase,"} {
		if !strings.Contains(lines.Body.String(), want) {
			t.Errorf("lines.csv is missing %q", want)
		}
	}
	if got := s.getAs(t, "/reports/download/lines.csv?from=2026-02-01&to=2026-01-01", root, "").Code; got != http.StatusBadRequest {
		t.Errorf("a backwards period = %d, want 400", got)
	}
}

func TestThePrintViewHasNoSidebarAndSaysWhenItIsCut(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	s.manyItems(t, 5, "Toys")

	body := s.getAs(t, "/reports/stock-value/print?group=item", root, "").Body.String()
	for _, bad := range []string{"nav-drawer", "drawer-side", "<footer", "Sign out"} {
		if strings.Contains(body, bad) {
			t.Errorf("the print view has %q", bad)
		}
	}
	for _, want := range []string{`id="report-print"`, "report-print.", "<tfoot", "Stock value", "Item 01"} {
		if !strings.Contains(body, want) {
			t.Errorf("the print view is missing %q", want)
		}
	}
	if len(tableRows(body)) != 5 || strings.Contains(body, "are printed") {
		t.Errorf("%d rows, or it says it is cut", len(tableRows(body)))
	}

	old := printRowLimit
	printRowLimit = 3
	defer func() { printRowLimit = old }()
	cut := s.getAs(t, "/reports/stock-value/print?group=item", root, "").Body.String()
	if len(tableRows(cut)) != 3 || !strings.Contains(cut, "Only the first 3 of 5 rows are printed") {
		t.Errorf("cut view has %d rows and says %q", len(tableRows(cut)), cut)
	}
	if got := strings.Join(footRow(t, cut), "|"); got != "Total, all rows|–|15|30.00|–" {
		t.Errorf("a cut view's totals = %q", got)
	}
}

func TestADayBoundarySaleFallsOnTheDayOfTheReadersZone(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.datedLamps(t)
	target := "/reports/profit?group=day&from=2025-03-29&to=2025-04-03"

	utc := s.getAs(t, target, root, "").Body.String()
	if got := rowFor(t, utc, "31 Mar 2025"); got[3] != "16.00" {
		t.Errorf("UTC row = %v", got)
	}
	tokyo := s.getAs(t, target, root, "Asia/Tokyo").Body.String()
	if got := rowFor(t, tokyo, "1 Apr 2025"); got[3] != "16.00" {
		t.Errorf("Tokyo row = %v", got)
	}
	if !strings.Contains(tokyo, "Days are counted in Asia/Tokyo") {
		t.Error("the page does not say which zone the days are in")
	}
}

func TestAFilterThatMatchesNothingSaysSoInsteadOfNoDocuments(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.colaAndChips(t)
	for _, target := range []string{
		"/reports/sales-and-purchases?category=drinks",
		"/reports/stock-movement?search=nothing-like-this",
		"/reports/sales-and-purchases/print?category=drinks",
		"/reports/stock-value?category=drinks",
	} {
		body := s.getAs(t, target, root, "").Body.String()
		if !strings.Contains(body, "Nothing matches these filters.") || strings.Contains(body, "There are no documents in this period.") || strings.Contains(body, "There is no stock to show.") {
			t.Errorf("%s: wrong empty words", target)
		}
	}
	plain := s.getAs(t, "/reports/profit?from=2001-01-01&to=2001-01-02&category=", root, "").Body.String()
	if !strings.Contains(plain, "There are no documents in this period.") || strings.Contains(plain, "Nothing matches") {
		t.Error("with no filter set the old wording must stay")
	}
	page := s.getAs(t, "/reports/sales-and-purchases", root, "").Body.String()
	if !strings.Contains(page, "matched exactly") {
		t.Error("the category input does not say it is matched exactly")
	}
}

func TestTheProfitReportNotesThatSalesAreCountedOnceOnlyByItemOrCategory(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	note := "Sales counts each sale once, so it can be less than the sum of the rows."
	for target, want := range map[string]bool{
		"/reports/profit?group=item":          true,
		"/reports/profit?group=category":      true,
		"/reports/profit/print?group=item":    true,
		"/reports/profit?group=day":           false,
		"/reports/sales?group=item":           false,
		"/reports/stock-value?group=category": false,
	} {
		if got := strings.Contains(s.getAs(t, target, root, "").Body.String(), note); got != want {
			t.Errorf("%s: note shown = %v, want %v", target, got, want)
		}
	}
}

func TestTheFiltersAndLinksLeaveOutEmptyParameters(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.getAs(t, "/reports/profit?from=2026-01-01&to=2026-01-31&category=&search=&group=item", root, "").Body.String()
	for _, link := range regexp.MustCompile(`href="(/reports/profit[^"]*)"`).FindAllStringSubmatch(body, -1) {
		if strings.Contains(link[1], "category=") || strings.Contains(link[1], "search=") {
			t.Errorf("link %s carries an empty parameter", link[1])
		}
	}
	if !strings.Contains(body, "/reports/profit.csv?") {
		t.Error("the download link is missing")
	}
}

func TestTheLongTablePagerDropsEmptyParameters(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.manyItems(t, 25, "Toys")
	body := s.getAs(t, "/reports/stock-value?group=item&search=", root, "").Body.String()
	if !strings.Contains(body, "report.page=2") || strings.Contains(body, "search=") {
		t.Error("the pager keeps an empty search")
	}
}

func TestAnErrorOnADownloadLeadsBackToReportsOrTheReport(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lines := s.getAs(t, "/reports/download/lines.csv?from=nope", root, "")
	if lines.Code != http.StatusBadRequest || !strings.Contains(lines.Body.String(), `href="/reports"`) || !strings.Contains(lines.Body.String(), "Back to reports") {
		t.Errorf("lines error: %d, no way back to /reports", lines.Code)
	}
	file := s.getAs(t, "/reports/profit.csv?from=nope&category=Toys", root, "")
	body := file.Body.String()
	if file.Code != http.StatusBadRequest || !strings.Contains(body, `href="/reports/profit?category=Toys&amp;from=nope"`) || !strings.Contains(body, "Back to the report") {
		t.Errorf("report error: %d, no way back to the report page", file.Code)
	}
	if strings.Contains(body, "Back to home") {
		t.Error("the error page still leads home")
	}
	missing := s.getAs(t, "/reports/nothing", root, "")
	if !strings.Contains(missing.Body.String(), "Back to home") {
		t.Error("another error page lost its link home")
	}
}

func TestThePrintPageFitsPaperAndScreenWithItsOwnScrollingTable(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.manyItems(t, 3, "Toys")
	body := s.getAs(t, "/reports/stock-value/print?group=item", root, "").Body.String()
	for _, want := range []string{`class="report-scroll overflow-x-auto"`, `class="report-table table table-xs w-full"`, `<th scope="col" class="whitespace-normal break-words`, `media="print"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the print page lacks %q", want)
		}
	}
	css, err := os.ReadFile("static/report-print.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"size: A4", ".report-scroll", "overflow: visible", "width: 100%", "table-layout: auto", "white-space: normal", "page-break-inside: avoid", "break-inside: avoid", "display: table-header-group", "font-size: 8pt"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("report-print.css lacks %q", want)
		}
	}
}

func TestAReportWithRowsThatNetToZeroDoesNotSayItIsEmpty(t *testing.T) {
	t.Parallel()
	zero := report.Cell{Kind: report.Quantity}
	row := []report.Cell{{Kind: report.Text, Text: "Cola"}, zero}
	for _, c := range []struct {
		name  string
		group string
		rows  [][]report.Cell
		want  string
	}{
		{"movement rows that net to zero", "", [][]report.Cell{row}, ""},
		{"movement with no rows", "", nil, "There are no documents in this period."},
		{"a day report of zeros", "day", [][]report.Cell{row}, "There are no documents in this period."},
	} {
		run := reportRun{def: report.Def{HasPeriod: true}, result: report.Result{
			Params: report.Params{Group: c.group}, Rows: c.rows, Totals: []report.Cell{{Kind: report.Text, Absent: true}, zero},
		}}
		if got := run.emptyWords(); got != c.want {
			t.Errorf("%s: says %q, want %q", c.name, got, c.want)
		}
	}
}

func TestReportPagesLoadTheTimeZoneScriptAndNameTheZoneTheirDaysAreCountedIn(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	// Straight after sign-in or set-up there is no zone cookie yet: the page is
	// in UTC and carries the zone, so the script can load it once more.
	for _, target := range []string{"/reports", "/reports/profit", "/reports/stock-value"} {
		body := s.getAs(t, target, root, "").Body.String()
		if !strings.Contains(body, `<script src="/static/time-zone.`) {
			t.Errorf("%s does not load time-zone.js", target)
		}
		if !strings.Contains(body, `data-time-zone="UTC"`) {
			t.Errorf("%s does not say its days are counted in UTC", target)
		}
	}
	body := s.getAs(t, "/reports/profit", root, "Asia/Tokyo").Body.String()
	if !strings.Contains(body, `data-time-zone="Asia/Tokyo"`) {
		t.Error("a report with the cookie does not say its days are counted in Asia/Tokyo")
	}
}

func TestANegativeFigureShowsInRedWithATrueMinusOnThePageAndThePrintViewButPlainInFiles(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	loss := s.addItem(t, catalog.NewItem{SKU: "LOSS", Name: "Loss maker"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(loss, 10, "5.00")}})
	s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(loss, 2, "3.00")}})

	for _, target := range []string{"/reports/profit?group=item", "/reports/profit/print?group=item"} {
		body := s.getAs(t, target, root, "").Body.String()
		row := strings.Join(rowFor(t, body, "Loss maker"), "|")
		if row != "Loss maker|LOSS|1|2|6.00|10.00|−4.00|−66.7%" {
			t.Errorf("%s: row = %q", target, row)
		}
		for _, want := range []string{`text-error">−4.00<`, `text-error">−66.7%<`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: no cell %q in red", target, want)
			}
		}
		if strings.Contains(body, `text-error">6.00<`) || strings.Contains(body, `text-error">2<`) {
			t.Errorf("%s: a positive figure is in red", target)
		}
		if foot := strings.Join(footRow(t, body), "|"); !strings.Contains(foot, "−4.00") {
			t.Errorf("%s: totals = %q, want the true minus", target, foot)
		}
	}
	move := s.getAs(t, "/reports/stock-movement", root, "").Body.String()
	if row := strings.Join(rowFor(t, move, "Loss maker"), "|"); row != "Loss maker|LOSS|0|+10|−2|0|8" {
		t.Errorf("stock movement row = %q", row)
	}
	if !strings.Contains(move, `href="`+itemPath(loss.ID)+`" class="link link-primary max-md:inline-block max-md:py-2">Loss maker`) {
		t.Error("the item name in stock movement does not lead to the item")
	}

	csv := s.getAs(t, "/reports/profit.csv?group=item", root, "").Body.String()
	if !strings.Contains(csv, ",-4.00,-66.7") || strings.Contains(csv, "−") {
		t.Errorf("the CSV does not keep plain hyphens: %q", csv)
	}
}

func TestTheProfitReportTakesACategoryAndShowsItInTheSettings(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.colaAndChips(t)

	body := s.getAs(t, "/reports/profit?group=item&category=Drinks", root, "").Body.String()
	if got := tableRows(body); len(got) != 1 || got[0][0] != "Cola" {
		t.Errorf("rows = %v, want Cola only", got)
	}
	if got := strings.Join(footRow(t, body), "|"); got != "Total, all rows|–|1|4|10.00|4.00|6.00|60.0%" {
		t.Errorf("totals = %q", got)
	}
	if !strings.Contains(body, "Category: <span") || !strings.Contains(body, `id="report-category"`) {
		t.Error("the page lacks the category filter or its settings line")
	}
	if csv := s.getAs(t, "/reports/profit.csv?group=item&category=Drinks", root, "").Body.String(); strings.Contains(csv, "Chips") || !strings.Contains(csv, "Category,Drinks") {
		t.Errorf("the file ignores the category: %q", csv)
	}
}
