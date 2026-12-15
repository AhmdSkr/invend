package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// wastedLamps stocks 10 lamps at 10.00 and 10 bulbs at 0.50, and writes off
// 3 lamps and 5 bulbs as the clerk, with a two-line note. It returns the waste
// and the sign-in token of root.
func (s *testSite) wastedLamps(t *testing.T) (ledger.Waste, string) {
	t.Helper()
	_, root := s.setUp(t)
	s.signInClerk(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP-1", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00"), line(bulb, 10, "0.50")}})
	made, _, err := s.site.wastes.Create(t.Context(), s.userActor(t, "clerk"), "", ledger.NewWaste{
		Note:  "Dropped\nfrom the shelf",
		Lines: []ledger.NewWasteLine{{ItemID: lamp.ID, Quantity: 3}, {ItemID: bulb.ID, Quantity: 5}},
	})
	if err != nil {
		t.Fatalf("create waste: %v", err)
	}
	return made, root
}

// printSheet is the markup of a page's paper print.
func printSheet(t *testing.T, body string) string {
	t.Helper()
	_, sheet, ok := strings.Cut(body, `<div class="hidden print:block">`)
	if !ok {
		t.Fatal("the page has no print sheet")
	}
	sheet, _, _ = strings.Cut(sheet, "</article>")
	return sheet
}

func TestTheWastePageShowsTheWasteWithItsCost(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	rec := s.do(t, http.MethodGet, wastePath(made.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET waste = %d", rec.Code)
	}
	tests := []struct {
		name string
		want string
	}{
		{"title", fmt.Sprintf("<title>Waste %s · Invend</title>", wasteNumber(made.ID))},
		{"heading in the bar", fmt.Sprintf(`<h1 class="text-xl font-bold truncate">Waste %s</h1>`, wasteNumber(made.ID))},
		{"breadcrumbs", fmt.Sprintf(`<li><a href="/waste">Waste</a></li><li>Waste %s</li>`, wasteNumber(made.ID))},
		{"live", `<span class="badge badge-success badge-soft">Live</span>`},
		{"who made it", "Made by clerk"},
		{"note line breaks", "Dropped\nfrom the shelf"},
		{"note keeps its breaks", `whitespace-pre-wrap`},
		{"first item", "LMP-1"},
		{"second item", "Bulb"},
		{"cost heading", "Cost (USD)"},
		{"lamp cost", "<bdi>$</bdi>&nbsp;30.00"},
		{"bulb cost", "<bdi>$</bdi>&nbsp;2.50"},
		{"total", "<bdi>$</bdi>&nbsp;32.50"},
		{"total heading", "Total cost (USD)"},
		{"history link", fmt.Sprintf(`href="/waste/%d/history"`, made.ID)},
		{"print button", `id="receipt-print" hidden`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(body, tt.want) {
				t.Errorf("the page is missing %q", tt.want)
			}
		})
	}
	cells := quantityCells(body)
	if len(cells) != 2 || !strings.HasPrefix(cells[0], "3&nbsp;<span") || !strings.Contains(cells[0], `<bdi dir="auto">pcs</bdi>`) ||
		!strings.HasPrefix(cells[1], "5") {
		t.Errorf("quantity cells = %q, want 3 pcs and 5", cells)
	}
	for _, absent := range []string{"Voided", ">Restore</button>", "confirm-restore"} {
		if strings.Contains(body, absent) {
			t.Errorf("a live waste page shows %q", absent)
		}
	}
}

func TestTheWastePageNeedsASessionAndKnowsItsWaste(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	if rec := s.do(t, http.MethodGet, wastePath(made.ID), nil, ""); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/sign-in" {
		t.Errorf("GET waste signed out = %d to %q, want 303 to /sign-in", rec.Code, rec.Header().Get("Location"))
	}
	for _, target := range []string{
		"/waste/999", "/waste/abc", "/waste/0" + fmt.Sprint(made.ID), "/waste/0", "/waste/-1", "/waste/99999999999999999999",
	} {
		t.Run(target, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, target, nil, root)
			if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), noSuchPage) {
				t.Errorf("GET %s = %d, want the not-found page", target, rec.Code)
			}
		})
	}
}

func TestAVoidedWastePageSaysWhenAndByWhomAndKeepsItsLines(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	voided, err := s.site.wastes.Void(t.Context(), s.userActor(t, "clerk"), made.ID, made.Version)
	if err != nil {
		t.Fatalf("void waste: %v", err)
	}
	body := s.do(t, http.MethodGet, wastePath(made.ID), nil, root).Body.String()
	tests := []struct {
		name string
		want string
	}{
		{"badge", `<span class="badge badge-error badge-soft">Voided</span>`},
		{"header date", fmt.Sprintf(`<time datetime="%s"`, voided.VoidedAt.UTC().Format("2006-01-02T15:04:05Z"))},
		{"notice", "This waste is voided."},
		{"who", " by clerk."},
		{"lines kept", "LMP-1"},
		{"cost kept", "<bdi>$</bdi>&nbsp;30.00"},
		{"total kept", "<bdi>$</bdi>&nbsp;32.50"},
		{"print says voided", `<p class="receipt-voided"><span class="font-semibold">Voided</span> <time datetime="`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(body, tt.want) {
				t.Errorf("the voided page is missing %q", tt.want)
			}
		})
	}
	if strings.Contains(body, "Live</span>") {
		t.Error("a voided waste is marked live")
	}
}

func TestTheWastePrintIsAnInternalSheet(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	body := s.do(t, http.MethodGet, wastePath(made.ID), nil, root).Body.String()
	sheet := printSheet(t, body)
	for _, want := range []string{
		`<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
		fmt.Sprintf(`<span class="sr-only print:not-sr-only">Waste </span>%s</p>`, wasteNumber(made.ID)),
		`<dt class="opacity-60">Date</dt>`, `<dt class="opacity-60">Note</dt>`, "Dropped\nfrom the shelf",
		"LMP-1", "Desk lamp", "BLB", "Bulb", "<bdi>$</bdi>&nbsp;30.00", "<bdi>$</bdi>&nbsp;2.50", "<bdi>$</bdi>&nbsp;32.50",
		`Cost (USD)</th>`, `<th role="rowheader" colspan="3" class="text-right">Total cost (USD)</th>`,
	} {
		if !strings.Contains(sheet, want) {
			t.Errorf("the print sheet is missing %q", want)
		}
	}
	for _, absent := range []string{"Client", "Supplier", "Reference", "Payment", "Voided", "<footer", "Made by", "Price"} {
		if strings.Contains(sheet, absent) {
			t.Errorf("the print sheet shows %q", absent)
		}
	}
	t.Run("a voided waste prints Voided with its date", func(t *testing.T) {
		if _, err := s.site.wastes.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
			t.Fatal(err)
		}
		sheet := printSheet(t, s.do(t, http.MethodGet, wastePath(made.ID), nil, root).Body.String())
		if !strings.Contains(sheet, `<p class="receipt-voided"><span class="font-semibold">Voided</span> <time datetime="`) {
			t.Error("the voided print does not say Voided with a date")
		}
	})
}

func TestThePaperPicksTheWastePrintStylesheet(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	tests := []struct {
		name   string
		target string
		is58   bool
	}{
		{"80 mm by default", wastePath(made.ID), false},
		{"58 mm", wastePath(made.ID) + "?paper=58", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, tt.target, nil, root).Body.String()
			if !strings.Contains(body, `media="print" href="/static/receipt-print.`) {
				t.Error("the page does not link the print stylesheet")
			}
			if got := strings.Contains(body, "/static/receipt-print-58."); got != tt.is58 {
				t.Errorf("58 mm stylesheet linked = %v, want %v", got, tt.is58)
			}
		})
	}
}

func TestTheWastePageEscapesWhatUsersWrote(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "HOS", Name: hostile, Unit: hostile})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 5, "1")}})
	made := s.writeOff(t, hostile, ledger.NewWasteLine{ItemID: item.ID, Quantity: 1})
	for _, target := range []string{wastePath(made.ID), wastePath(made.ID) + "/history", wastePath(made.ID) + "/history/1"} {
		t.Run(target, func(t *testing.T) {
			body := s.do(t, http.MethodGet, target, nil, root).Body.String()
			if strings.Contains(body, "<script>alert") || strings.Contains(body, "<style>") {
				t.Error("hostile text is not escaped")
			}
			if !strings.Contains(body, `&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;&lt;style&gt;`) {
				t.Error("hostile text is not shown escaped")
			}
		})
	}
}

func TestSaleAndPurchasePagesAreUnchangedByTheWasteMode(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
	tests := []struct {
		name   string
		target string
		want   []string
		absent []string
	}{
		{"sale", fmt.Sprintf("/sales/%d", sale.ID), []string{">Price (USD)</th>", ">Amount (USD)</th>", ">Total (USD)</dt>", "each</span>"}, []string{"Total cost", "Cost (USD)"}},
		{"purchase", fmt.Sprintf("/purchases/%d", p.ID), []string{">Unit cost (USD)</th>", ">Amount (USD)</th>", ">Total (USD)</dt>"}, []string{"Total cost"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, tt.target, nil, root).Body.String()
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("the page is missing %q", want)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(body, absent) {
					t.Errorf("the page shows %q", absent)
				}
			}
		})
	}
}

func TestTheItemLedgerRowsOfWasteAndStocktakesCarryNoCost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		kind string
	}{
		{"waste", "waste"},
		{"stocktake", "stocktake"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cost := int64(1000)
			row := ledger.LedgerRow{Kind: tt.kind, DocumentID: 7, Quantity: -3, UnitCost: &cost}
			if got := movementRows([]ledger.LedgerRow{row})[0]; got.PerUnit != nil {
				t.Errorf("the row carries the cost %d", *got.PerUnit)
			}
		})
	}
}

func TestTheItemPageLedgerShowsWasteWithoutACostInBothViews(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	for _, view := range []string{"", "?view=corrected"} {
		t.Run("view"+view, func(t *testing.T) {
			body := s.do(t, http.MethodGet, itemPath(1)+view, nil, root).Body.String()
			want := fmt.Sprintf(`<a href="/waste/%d" class="link link-primary font-semibold">Waste %s</a>`, made.ID, wasteNumber(made.ID))
			if !strings.Contains(body, want) {
				t.Errorf("the item page is missing %q", want)
			}
			if !strings.Contains(body, `<span class="font-medium text-success">-3</span>`) ||
				!strings.Contains(body, `>7&nbsp;<span`) {
				t.Error("the waste row does not show -3 and the balance 7")
			}
			_, after, _ := strings.Cut(body, want)
			row, _, _ := strings.Cut(after, "</tr>")
			if strings.Contains(row, "<bdi>$</bdi>") || strings.Contains(row, "30.00") {
				t.Errorf("the waste row shows a cost: %s", row)
			}
		})
	}
}
