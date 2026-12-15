package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// pagePart is the section of an item's page labelled label.
func pagePart(t *testing.T, body, label string) string {
	t.Helper()
	_, after, ok := strings.Cut(body, `aria-label="`+label+`"`)
	if !ok {
		t.Fatalf("the page has no %q", label)
	}
	part, _, _ := strings.Cut(after, "</section>")
	return part
}

// tableRows is the cells of each row in the body of the table in part, with
// their tags removed.
func tableRows(part string) [][]string {
	_, body, _ := strings.Cut(part, "<tbody>")
	body, _, _ = strings.Cut(body, "</tbody>")
	cells := regexp.MustCompile(`(?s)<t[hd][^>]*>(.*?)</t[hd]>`)
	tags := regexp.MustCompile(`<[^>]*>`)
	var rows [][]string
	for _, row := range strings.Split(body, "</tr>") {
		var texts []string
		for _, m := range cells.FindAllStringSubmatch(row, -1) {
			text := strings.ReplaceAll(tags.ReplaceAllString(m[1], ""), "&nbsp;", " ")
			texts = append(texts, strings.ReplaceAll(text, "&#43;", "+"))
		}
		if texts != nil {
			rows = append(rows, texts)
		}
	}
	return rows
}

// joinRows writes rows one to a line, their cells divided by bars.
func joinRows(rows [][]string) string {
	lines := make([]string, len(rows))
	for i, row := range rows {
		lines[i] = strings.Join(row, "|")
	}
	return strings.Join(lines, "\n")
}

// itemInZone is the item page at target as a browser in zone reads it.
func (s *testSite) itemInZone(t *testing.T, target, token, zone string) string {
	t.Helper()
	rec := s.doWith(t, http.MethodGet, target, nil, session(token), &http.Cookie{Name: zoneCookie, Value: zone})
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", target, rec.Code)
	}
	return rec.Body.String()
}

// datedLamps is an item bought and sold on two days long past: 10 at 5.00 and
// 2 sold at 8.00 late on 31 March 2025 UTC, then 10 at 7.00 on 2 April 2025.
func (s *testSite) datedLamps(t *testing.T) catalog.Item {
	t.Helper()
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "box"})
	first := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 10, "5.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 2, "8.00")}})
	second := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 10, "7.00")}})
	s.moveTo(t, first.ID, time.Date(2025, time.March, 31, 22, 0, 0, 0, time.UTC))
	if _, err := s.db.ExecContext(t.Context(), "UPDATE sales SET created_at = ?, version = version + 1 WHERE id = ?",
		time.Date(2025, time.March, 31, 23, 0, 0, 0, time.UTC).UnixMilli(), sale.ID); err != nil {
		t.Fatal(err)
	}
	s.moveTo(t, second.ID, time.Date(2025, time.April, 2, 12, 0, 0, 0, time.UTC))
	return item
}

func TestTheItemPageShowsLifetimeTotals(t *testing.T) {
	t.Parallel()
	s := newSite(t).withWastes()
	_, root := s.setUp(t)
	item := s.datedLamps(t)
	s.writeOff(t, "Broken", ledger.NewWasteLine{ItemID: item.ID, Quantity: 1})
	s.countStock(t, item, 17, 19)
	want := strings.Join([]string{
		"Bought|20 box|$ 120.00",
		"Returned to supplier|0 box|$ 0.00",
		"Sold|2 box|$ 16.00",
		"Refunded|0 box|$ 0.00",
		"Cost of goods sold||$ 10.00",
		"Wasted|1 box|$ 6.11",
		"Stocktake changes|+2 box|$ 12.22",
		"Gross profit||$ 6.00",
	}, "\n")
	for _, target := range []string{itemPath(item.ID), itemPath(item.ID) + "?view=recorded&range=7d&group=year"} {
		body := s.do(t, http.MethodGet, target, nil, root).Body.String()
		if !strings.Contains(body, `tabindex="0" role="region" aria-label="Total figures"`) {
			t.Errorf("%s: the totals' scroll box cannot be reached by keyboard", target)
		}
		got := joinRows(tableRows(strings.ReplaceAll(pagePart(t, body, "Lifetime totals"), "<bdi>$</bdi>", "$")))
		if got != want {
			t.Errorf("%s: totals are\n%s\nwant\n%s", target, got, want)
		}
	}
}

func TestTheItemPageTablesItsFigures(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	path := itemPath(s.datedLamps(t).ID)
	figures := func(t *testing.T, target, zone string) (stock, prices, whole string) {
		t.Helper()
		body := s.itemInZone(t, target, root, zone)
		whole = strings.ReplaceAll(pagePart(t, body, "Figures over time"), "<bdi>$</bdi>", "$")
		_, after, ok := strings.Cut(whole, `aria-label="Price figures"`)
		if !ok {
			t.Fatalf("%s has no price figures", target)
		}
		before, _, _ := strings.Cut(whole, `aria-label="Price figures"`)
		return joinRows(tableRows(before)), joinRows(tableRows(after)), whole
	}

	t.Run("each change, newest first", func(t *testing.T) {
		stock, prices, whole := figures(t, path+"?range=all", "UTC")
		if want := "2 Apr 2025, 12:00 UTC|18 box|$ 110.00\n31 Mar 2025, 23:00 UTC|8 box|$ 40.00\n31 Mar 2025, 22:00 UTC|10 box|$ 50.00"; stock != want {
			t.Errorf("stock figures are\n%s\nwant\n%s", stock, want)
		}
		if want := "2 Apr 2025, 12:00 UTC|—|$ 7.00|$ 6.11\n31 Mar 2025, 23:00 UTC|$ 8.00|—|$ 5.00\n31 Mar 2025, 22:00 UTC|—|$ 5.00|$ 5.00"; prices != want {
			t.Errorf("price figures are\n%s\nwant\n%s", prices, want)
		}
		if !strings.Contains(whole, `<time datetime="2025-04-02T12:00:00Z">`) || strings.Contains(whole, "Changes") || strings.Contains(whole, "Grouped by") {
			t.Error("the moments are not times, or the figures say they are grouped")
		}
	})
	t.Run("by month, in the reader's zone", func(t *testing.T) {
		stock, prices, whole := figures(t, path+"?range=all&group=month", "Asia/Tokyo")
		if !strings.HasSuffix(stock, "Apr 2025|18 box|$ 110.00|3") || strings.Contains(stock, "Mar 2025") {
			t.Errorf("stock figures in Tokyo end\n%s\nwant April alone to hold all three documents", stock)
		}
		if now := time.Now().In(time.FixedZone("JST", 9*60*60)).Format("Jan 2006"); !strings.Contains(prices, now+" so far|") || strings.Count(prices, "so far") != 1 {
			t.Errorf("the unfinished month's prices are not marked:\n%s", prices)
		}
		if !strings.HasSuffix(prices, "Apr 2025|$ 8.00|$ 6.00|$ 6.11") {
			t.Errorf("price figures end\n%s", prices)
		}
		if !strings.Contains(stock, "so far|18 box|$ 110.00|0") {
			t.Errorf("the unfinished month is not marked:\n%s", stock)
		}
		if strings.Contains(whole, "<time") || !strings.Contains(whole, "Periods are counted in Asia/Tokyo.") || !strings.Contains(whole, `data-time-zone="Asia/Tokyo"`) {
			t.Error("the periods are not plain dates of the reader's zone")
		}
	})
	t.Run("by week, each row names its week", func(t *testing.T) {
		stock, prices, _ := figures(t, path+"?range=all&group=week", "UTC")
		want := "Week of 31 Mar 2025"
		if !strings.Contains(stock, want+"|18 box|$ 110.00|3") || !strings.Contains(prices, want+"|$ 8.00|$ 6.00|$ 6.11") {
			t.Errorf("the weeks are not named:\n%s\n%s", stock, prices)
		}
	})
	t.Run("too many days are grouped coarser", func(t *testing.T) {
		_, _, whole := figures(t, path+"?range=all&group=day", "UTC")
		if !strings.Contains(whole, "Grouped by week, as grouping by day would give more than 500 points.") {
			t.Error("the page does not say the grouping changed")
		}
	})
	t.Run("in the recorded view", func(t *testing.T) {
		_, _, whole := figures(t, path+"?range=all&view=recorded", "UTC")
		if !strings.Contains(whole, "Quantity and value are shown as recorded;") {
			t.Error("the figures do not say their view")
		}
	})
}

func TestTheItemPageGivesItsChartsTheTablesFigures(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	path := itemPath(s.datedLamps(t).ID)
	figures := func(t *testing.T, query string) string {
		t.Helper()
		return pagePart(t, s.do(t, http.MethodGet, path+query, nil, root).Body.String(), "Figures over time")
	}

	t.Run("each row carries its moment and its numbers", func(t *testing.T) {
		part := figures(t, "?range=all")
		for _, want := range []string{
			`<table data-figures="stock" `,
			`<tr class="row-hover" data-at="2025-04-02T12:00:00Z" data-quantity="18" data-value="110.00">`,
			`<table data-figures="prices" `,
			`<tr class="row-hover" data-at="2025-04-02T12:00:00Z" data-purchase="7.00" data-average="6.11">`,
			`<tr class="row-hover" data-at="2025-03-31T23:00:00Z" data-sale="8.00" data-average="5.00">`,
		} {
			if !strings.Contains(part, want) {
				t.Errorf("the figures are missing %q", want)
			}
		}
	})
	t.Run("a period's row carries where it starts and ends", func(t *testing.T) {
		part := figures(t, "?range=all&group=month")
		for _, want := range []string{
			`data-at="2025-04-01T00:00:00Z" data-until="2025-05-01T00:00:00Z" data-quantity="18" data-value="110.00">`,
			`data-at="2025-04-01T00:00:00Z" data-until="2025-05-01T00:00:00Z" data-purchase="7.00" data-average="6.11">`,
		} {
			if !strings.Contains(part, want) {
				t.Errorf("the figures are missing %q", want)
			}
		}
		// The running month ends now, in the stock table and the price table.
		running := regexp.MustCompile(`data-until="([^"]+)" data-unfinished `)
		found := running.FindAllStringSubmatch(part, -1)
		if len(found) != 2 {
			t.Fatalf("%d rows are unfinished, want 2", len(found))
		}
		for _, m := range found {
			if until, err := time.Parse(time.RFC3339, m[1]); err != nil || time.Since(until).Abs() > time.Minute {
				t.Errorf("the unfinished month ends %q, want now", m[1])
			}
		}
	})
	t.Run("Chart.js is loaded ahead of the script that draws with it", func(t *testing.T) {
		body := s.do(t, http.MethodGet, path+"?range=all", nil, root).Body.String()
		library := strings.Index(body, `<script src="`+mustURL(t, "chart.umd.min.js")+`" defer></script>`)
		if library < 0 || strings.Index(body, `<script src="`+mustURL(t, "charts.js")+`" defer></script>`) < library {
			t.Error("the page does not load chart.umd.min.js and then charts.js")
		}
	})
	t.Run("the charts wait for their script, above the tables", func(t *testing.T) {
		part := figures(t, "?range=all")
		frame := regexp.MustCompile(`<div data-charts data-decimals="2" data-end="[0-9T:-]+Z" hidden `)
		at := frame.FindStringIndex(part)
		tables := strings.Index(part, `<details data-figure-tables open>`)
		if at == nil || tables < at[0] {
			t.Fatal("the page has no hidden charts above its tables")
		}
		for _, want := range []string{
			`data-chart="quantity"`, `data-chart="value"`, `data-chart="price"`, "Stock quantity", "Stock value (USD)",
			`data-toggles`, `btn btn-xs btn-ghost max-md:min-h-10 gap-1.5`, `data-hint`, "<summary hidden ", "Show figures</summary>",
		} {
			if !strings.Contains(part, want) {
				t.Errorf("the figures are missing %q", want)
			}
		}
		if strings.Contains(part, "style=") {
			t.Error("the charts have a style attribute, which the content security policy refuses")
		}
	})
}

func TestTheItemPageKeepsItsFigureChoicesInTheAddress(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	for range 22 {
		s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "2.00")}})
	}
	path := itemPath(item.ID)
	link := func(query, label string, current bool) string {
		a := `<a href="` + path + query + `#figures" class="btn btn-sm max-md:btn-md join-item`
		if current {
			return a + ` btn-primary" aria-current="page">` + label + "</a>"
		}
		return a + `">` + label + "</a>"
	}
	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{"the defaults", "", []string{
			link("", "90d", true), link("?range=7d", "7d", false), link("", "Each change", true), link("?group=week", "Week", false),
			ledgerSwitch(item.ID, "recorded", false),
		}},
		{"chosen", "?group=week&ledger.page=2&range=1y&view=recorded", []string{
			link("?group=week&amp;ledger.page=2&amp;range=1y&amp;view=recorded", "1y", true),
			link("?group=week&amp;ledger.page=2&amp;view=recorded", "90d", false),
			link("?ledger.page=2&amp;range=1y&amp;view=recorded", "Each change", false),
			// A view link starts the movements over.
			`<a href="` + path + `?group=week&amp;range=1y#ledger" class="btn btn-sm max-md:btn-md join-item">Corrected</a>`,
		}},
		{"unreadable", "?range=2w&group=hour", []string{
			link("?group=hour", "90d", true), link("?range=2w", "Each change", true),
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, path+tt.query, nil, root).Body.String()
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("the page is missing %q", want)
				}
			}
		})
	}
	t.Run("the figures carry the view switch too", func(t *testing.T) {
		body := s.do(t, http.MethodGet, path+"?group=week&ledger.page=2", nil, root).Body.String()
		figures := pagePart(t, body, "Figures over time")
		for _, want := range []string{
			link("?group=week&amp;view=recorded", "Recorded", false),
			`<a href="` + path + `?group=week#figures" class="btn btn-sm max-md:btn-md join-item btn-primary" aria-current="page">Corrected</a>`,
		} {
			if !strings.Contains(figures, want) {
				t.Errorf("the figures are missing %q", want)
			}
		}
	})
	t.Run("the pager keeps them", func(t *testing.T) {
		body := s.do(t, http.MethodGet, path+"?group=week&range=1y", nil, root).Body.String()
		if want := `href="` + path + `?group=week&amp;ledger.page=2&amp;range=1y"`; !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	})
	t.Run("a page turn updates the switches and reads no figures", func(t *testing.T) {
		fragment := s.getLedgerHTMX(t, path+"?ledger.page=2&range=1y", root).Body.String()
		for _, want := range []string{`id="figure-controls"`, `hx-swap-oob="true"`, link("?ledger.page=2&amp;range=1y", "1y", true)} {
			if !strings.Contains(fragment, want) {
				t.Errorf("the fragment is missing %q", want)
			}
		}
		if strings.Contains(fragment, "Lifetime totals") || strings.Contains(fragment, "Figures over time") {
			t.Error("the fragment carries the figures")
		}
	})
}

func TestAnItemWithNoMovementsHasNothingToChart(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	body := s.do(t, http.MethodGet, itemPath(item.ID), nil, root).Body.String()
	if !strings.Contains(pagePart(t, body, "Figures over time"), "Nothing to chart yet.") {
		t.Error("the page does not say there is nothing to chart")
	}
	if strings.Contains(body, "data-charts") || strings.Contains(body, "<details data-figure-tables") {
		t.Error("the page has charts with nothing to draw")
	}
	if strings.Contains(body, "/static/chart.umd.min.") {
		t.Error("the page loads Chart.js with nothing to chart")
	}
	got := joinRows(tableRows(strings.ReplaceAll(pagePart(t, body, "Lifetime totals"), "<bdi>$</bdi>", "$")))
	for _, want := range []string{"Bought|0 pcs|$ 0.00", "Stocktake changes|0 pcs|$ 0.00", "Gross profit||$ 0.00"} {
		if !strings.Contains(got, want) {
			t.Errorf("totals are\n%s\nwant %q", got, want)
		}
	}
}

func TestAnUnknownTimeZoneIsReadAsUTC(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	path := itemPath(s.datedLamps(t).ID)
	for _, zone := range []string{"Local", "Nowhere/Town", "../etc", ""} {
		body := s.itemInZone(t, path+"?range=all", root, zone)
		if !strings.Contains(body, `data-time-zone="UTC"`) || !strings.Contains(body, "2 Apr 2025, 12:00 UTC</time>") {
			t.Errorf("the zone %q is not read as UTC", zone)
		}
	}
	body := s.itemInZone(t, path+"?range=all", root, "Asia/Tokyo")
	if !strings.Contains(body, "2 Apr 2025, 21:00 JST</time>") {
		t.Error("the moments are not in the reader's zone")
	}
	if !strings.Contains(body, `<script src="/static/time-zone.`) {
		t.Error("the page does not load time-zone.js")
	}
}

func TestASalesPageShowsNoCostThoughItsItemsPageDoes(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 7, "10.57")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 2, "25.00")}})
	if body := s.do(t, http.MethodGet, itemPath(item.ID), nil, root).Body.String(); !strings.Contains(body, "21.14") {
		t.Error("the item page does not show the cost of goods sold")
	}
	body := s.do(t, http.MethodGet, salePath(sale.ID), nil, root).Body.String()
	if !strings.Contains(body, "25.00") || strings.Contains(body, "21.14") || strings.Contains(body, "10.57") {
		t.Error("the sale's page is missing its price or shows a cost")
	}
}
