package web

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// homeAs is the home page as a browser in zone reads it.
func (s *testSite) homeAs(t *testing.T, token, zone string) string {
	t.Helper()
	return strings.ReplaceAll(s.itemInZone(t, "/", token, zone), "<bdi>$</bdi>", "$")
}

// homePart is the section of the home page whose heading has the ID heading.
func homePart(t *testing.T, body, heading string) string {
	t.Helper()
	_, after, ok := strings.Cut(body, `aria-labelledby="`+heading+`"`)
	if !ok {
		t.Fatalf("the page has no section %q", heading)
	}
	part, _, _ := strings.Cut(after, "</section>")
	return part
}

// lowListed is the entries of the home page's low stock list, their tags
// removed and their spaces run together.
func lowListed(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	tags := regexp.MustCompile(`<[^>]*>`)
	for _, m := range regexp.MustCompile(`(?s)<li[^>]*>(.*?)</li>`).FindAllStringSubmatch(homePart(t, body, "home-low-stock"), -1) {
		out = append(out, strings.Join(strings.Fields(tags.ReplaceAllString(m[1], "")), " "))
	}
	return out
}

// dayRows is the home page's daily figures, keyed by date, without the days
// where nothing happened.
func dayRows(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	for _, row := range tableRows(homePart(t, body, "home-days")) {
		if line := strings.Join(row, "|"); !strings.HasSuffix(line, "|$ 0.00|$ 0.00") {
			out = append(out, line)
		}
	}
	return out
}

func TestTheHomePageShowsTheShopsFigures(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	price, threshold := "8", int64(5)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", SellingPrice: &price, LowStockThreshold: &threshold})
	bought := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "5")}})
	sold := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 6, "8")}})
	body := s.homeAs(t, root, "UTC")

	t.Run("the low items", func(t *testing.T) {
		if got, want := lowListed(t, body), []string{"Desk lamp 4 left &middot; threshold 5"}; !slices.Equal(got, want) {
			t.Errorf("low items = %q, want %q", got, want)
		}
		part := homePart(t, body, "home-low-stock")
		for _, want := range []string{"Low stock (1)", `href="/items?low_stock=true"`, `href="` + itemPath(lamp.ID) + `"`} {
			if !strings.Contains(part, want) {
				t.Errorf("the low stock card is missing %q", want)
			}
		}
	})
	t.Run("the figures of each period", func(t *testing.T) {
		want := strings.Join([]string{
			"Sales|1|1|1",
			"Net sales|48.00|48.00|48.00",
			"Gross profit|18.00|18.00|18.00",
			"Net purchases|50.00|50.00|50.00",
			"Stock lost|0.00|0.00|0.00",
		}, "\n")
		part := homePart(t, body, "home-figures")
		if got := joinRows(tableRows(part)); got != want {
			t.Errorf("figures are\n%s\nwant\n%s", got, want)
		}
		if !strings.Contains(part, `<div class="stat-title">Stock value now</div><div class="stat-value text-2xl tabular-nums">$&nbsp;20.00</div>`) {
			t.Error("the stock value is not 20.00")
		}
	})
	t.Run("the days, newest first, for the chart to draw", func(t *testing.T) {
		part := homePart(t, body, "home-days")
		if !strings.Contains(part, "<p class=\"text-sm opacity-60\">Days are counted in ") || strings.Contains(part, "By day, newest first") || !strings.Contains(part, `aria-label="Daily figures, newest first"`) {
			t.Error("the chart is described as newest first, or the table does not say its order")
		}
		rows := tableRows(part)
		today := time.Now().UTC().Format("2 Jan 2006")
		if len(rows) != 30 || strings.Join(rows[0], "|") != today+"|$ 48.00|$ 18.00" {
			t.Errorf("%d days, the first %q", len(rows), rows[0])
		}
		for _, want := range []string{`data-net="48.00" data-gross="18.00"`, `<tr data-average data-net="1.60"`, "Average a day", `<div data-charts data-decimals="2" hidden `, `<details data-figure-tables open>`} {
			if !strings.Contains(part, want) {
				t.Errorf("the days are missing %q", want)
			}
		}
		library := strings.Index(body, `<script src="`+mustURL(t, "chart.umd.min.js")+`" defer></script>`)
		if library < 0 || strings.Index(body, `<script src="`+mustURL(t, "charts.js")+`" defer></script>`) < library {
			t.Error("the page does not load chart.umd.min.js and then charts.js")
		}
	})
	t.Run("the latest documents", func(t *testing.T) {
		part := homePart(t, body, "home-latest")
		for _, want := range []string{
			`href="` + purchasePath(bought.ID) + `"`, "Purchase&nbsp;" + purchaseNumber(bought.ID), "$&nbsp;50.00",
			`href="` + salePath(sold.ID) + `"`, "Sale&nbsp;" + saleNumber(sold.ID), "$&nbsp;48.00",
		} {
			if !strings.Contains(part, want) {
				t.Errorf("the documents are missing %q", want)
			}
		}
		if strings.Contains(part, "Voided") {
			t.Error("a live document is marked voided")
		}
	})
	t.Run("a clerk sees the same", func(t *testing.T) {
		content := func(body string) string {
			_, after, _ := strings.Cut(body, "<main")
			before, _, _ := strings.Cut(after, "</main>")
			return before
		}
		if got := content(s.homeAs(t, s.signInClerk(t), "UTC")); got != content(body) {
			t.Errorf("a clerk's page differs:\n%s", got)
		}
	})
}

func TestTheHomePageCountsDaysInTheReadersZone(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	bought := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "5")}})
	sold := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "8")}})
	// Half an hour before midnight in UTC, a few days back, is the next day an
	// hour to the east.
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -5)
	s.moveTo(t, bought.ID, day.Add(12*time.Hour))
	s.moveSaleTo(t, sold.ID, day.Add(23*time.Hour+30*time.Minute))

	for zone, date := range map[string]time.Time{"UTC": day, "Etc/GMT-1": day.AddDate(0, 0, 1)} {
		body := s.homeAs(t, root, zone)
		if got, want := dayRows(t, body), []string{date.Format("2 Jan 2006") + "|$ 16.00|$ 6.00"}; !slices.Equal(got, want) {
			t.Errorf("%s: days with figures = %q, want %q", zone, got, want)
		}
		if !strings.Contains(body, `data-time-zone="`+zone+`"`) {
			t.Errorf("%s: the page does not say its days are counted there", zone)
		}
	}
}

func TestTheHomePageOfAnEmptyShop(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.homeAs(t, root, "UTC")

	want := strings.Join([]string{
		"Sales|0|0|0",
		"Net sales|0.00|0.00|0.00",
		"Gross profit|0.00|0.00|0.00",
		"Net purchases|0.00|0.00|0.00",
		"Stock lost|0.00|0.00|0.00",
	}, "\n")
	if got := joinRows(tableRows(homePart(t, body, "home-figures"))); got != want {
		t.Errorf("figures are\n%s\nwant\n%s", got, want)
	}
	for _, want := range []string{
		"Low stock (0)", "No items are low on stock.", "No documents yet.",
		`<div class="stat-title">Stock value now</div><div class="stat-value text-2xl tabular-nums">$&nbsp;0.00</div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
}

func TestTheHomePageListsEightLowItemsAndCountsAll(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	threshold := int64(5)
	for i := 1; i <= 9; i++ {
		s.addItem(t, catalog.NewItem{SKU: fmt.Sprintf("I%d", i), Name: fmt.Sprintf("Item %d", i), LowStockThreshold: &threshold})
	}
	body := s.homeAs(t, root, "UTC")

	got := lowListed(t, body)
	if len(got) != 8 || got[0] != "Item 1 0 left &middot; threshold 5" || got[7] != "Item 8 0 left &middot; threshold 5" {
		t.Errorf("low items = %q, want Item 1 to Item 8", got)
	}
	if !strings.Contains(body, "Low stock (9)") {
		t.Error("the card does not count all nine")
	}
}

func TestTheHomePageListsEveryKindOfDocument(t *testing.T) {
	t.Parallel()
	s := newSite(t).withWastes()
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	bought := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "5")}})
	sold := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "8")}})
	refunded := s.refund(t, sold.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	returned := s.returnGoods(t, bought.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	wasted := s.writeOff(t, "Broken", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1})
	counted := s.countStock(t, lamp, 5, 4)
	voided := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "9")}})
	s.mustVoidSale(t, voided.ID, voided.Version)
	part := homePart(t, s.homeAs(t, root, "UTC"), "home-latest")

	// Each row is its document's cell and total, after a date.
	got := map[string]string{}
	for _, row := range tableRows(part) {
		got[strings.ReplaceAll(row[1], "&nbsp;", " ")] = row[2]
	}
	want := map[string]string{
		"Purchase " + purchaseNumber(bought.ID):     "$ 50.00",
		"Sale " + saleNumber(sold.ID):               "$ 24.00",
		"Refund " + refundNumber(refunded.ID):       "$ 8.00",
		"Return " + returnNumber(returned.ID):       "$ 10.00",
		"Waste " + wasteNumber(wasted.ID):           "$ 5.00",
		"Stocktake " + stocktakeNumber(counted.ID):  "",
		"Sale " + saleNumber(voided.ID) + " Voided": "$ 18.00",
	}
	if !maps.Equal(got, want) {
		t.Errorf("documents = %q, want %q", got, want)
	}
	for _, href := range []string{
		purchasePath(bought.ID), salePath(sold.ID), refundPath(sold.ID, refunded.ID),
		purchaseReturnPath(bought.ID, returned.ID), wastePath(wasted.ID), stocktakePath(counted.ID), salePath(voided.ID),
	} {
		if !strings.Contains(part, `<a href="`+href+`"`) {
			t.Errorf("no link to %s", href)
		}
	}
	if !strings.Contains(part, `<a href="`+salePath(voided.ID)+`" class="link link-primary font-semibold whitespace-nowrap line-through">`) || strings.Count(part, "Voided</span>") != 1 || strings.Contains(part, "opacity-60") {
		t.Error("the voided sale alone is not struck through and marked, or its row is faded")
	}
}
