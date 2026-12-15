package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// typedFigure is the unit cost typed on the lamp line of the stocktake the
// tests count: it must never be shown.
const typedFigure = "7.77"

// countedLamps stocks 10 lamps at 10.00 and 10 bulbs at 0.50, and counts them
// as the clerk: 12 lamps with the cost typed, 8 bulbs, with a two-line note.
// It returns the stocktake and the sign-in token of root.
func (s *testSite) countedLamps(t *testing.T) (ledger.Stocktake, string) {
	t.Helper()
	_, root := s.setUp(t)
	s.signInClerk(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP-1", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00"), line(bulb, 10, "0.50")}})
	made, _, err := s.site.stocktakes.Create(t.Context(), s.userActor(t, "clerk"), "", ledger.NewStocktake{
		Note: "Shelf check\nsecond line",
		Lines: []ledger.NewStocktakeLine{
			{ItemID: lamp.ID, Expected: 10, Counted: 12, UnitCost: typedFigure},
			{ItemID: bulb.ID, Expected: 10, Counted: 8},
		},
	})
	if err != nil {
		t.Fatalf("create stocktake: %v", err)
	}
	return made, root
}

// noCostText are the words and marks that would show a cost.
var noCostText = []string{typedFigure, "<bdi>$</bdi>", "Unit cost", "Total", "Cost", "Value", "USD"}

func TestTheStocktakePageShowsTheCountsAndNoCost(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	rec := s.do(t, http.MethodGet, stocktakePath(made.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET stocktake = %d", rec.Code)
	}
	tests := []struct {
		name string
		want string
	}{
		{"title", fmt.Sprintf("<title>Stocktake %s · Invend</title>", stocktakeNumber(made.ID))},
		{"heading in the bar", fmt.Sprintf(`<h1 class="text-xl font-bold truncate">Stocktake %s</h1>`, stocktakeNumber(made.ID))},
		{"breadcrumbs", fmt.Sprintf(`<li><a href="/stocktakes">Stocktakes</a></li><li>Stocktake %s</li>`, stocktakeNumber(made.ID))},
		{"live", `<span class="badge badge-success badge-soft">Live</span>`},
		{"who made it", "Made by clerk"},
		{"note line breaks", "Shelf check\nsecond line"},
		{"note keeps its breaks", `whitespace-pre-wrap`},
		{"first item", "LMP-1"},
		{"second item", "Bulb"},
		{"expected heading", ">Expected</th>"},
		{"counted heading", ">Counted</th>"},
		{"change heading", ">Change</th>"},
		{"surplus is signed", "&#43;2"},
		{"shortfall is signed", "-2"},
		{"history link", fmt.Sprintf(`href="/stocktakes/%d/history"`, made.ID)},
		{"print button", `id="receipt-print" hidden`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(body, tt.want) {
				t.Errorf("the page is missing %q", tt.want)
			}
		})
	}
	t.Run("a zero change has no sign", func(t *testing.T) {
		if got := signedCount(0); got != "0" {
			t.Errorf("signedCount(0) = %q, want 0", got)
		}
	})
	t.Run("the unit follows each count", func(t *testing.T) {
		if !strings.Contains(body, `12&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi>`) {
			t.Error("the counted lamps carry no unit")
		}
	})
	for _, absent := range noCostText {
		t.Run("shows no "+absent, func(t *testing.T) {
			if strings.Contains(body, absent) {
				t.Errorf("the page shows %q", absent)
			}
		})
	}
	for _, absent := range []string{"Voided", ">Restore</button>", "confirm-restore"} {
		t.Run("has no "+absent, func(t *testing.T) {
			if strings.Contains(body, absent) {
				t.Errorf("a live stocktake page shows %q", absent)
			}
		})
	}
}

func TestTheStocktakePageNeedsASessionAndKnowsItsStocktake(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	if rec := s.do(t, http.MethodGet, stocktakePath(made.ID), nil, ""); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/sign-in" {
		t.Errorf("GET stocktake signed out = %d to %q, want 303 to /sign-in", rec.Code, rec.Header().Get("Location"))
	}
	for _, target := range []string{
		"/stocktakes/999", "/stocktakes/abc", "/stocktakes/0" + fmt.Sprint(made.ID), "/stocktakes/0", "/stocktakes/-1",
		"/stocktakes/99999999999999999999",
	} {
		t.Run(target, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, target, nil, root)
			if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), noSuchPage) {
				t.Errorf("GET %s = %d, want the not-found page", target, rec.Code)
			}
		})
	}
}

func TestAVoidedStocktakePageSaysWhenAndByWhomAndKeepsItsLines(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	voided, err := s.site.stocktakes.Void(t.Context(), s.userActor(t, "clerk"), made.ID, made.Version)
	if err != nil {
		t.Fatalf("void stocktake: %v", err)
	}
	body := s.do(t, http.MethodGet, stocktakePath(made.ID), nil, root).Body.String()
	tests := []struct {
		name string
		want string
	}{
		{"badge", `<span class="badge badge-error badge-soft">Voided</span>`},
		{"header date", fmt.Sprintf(`<time datetime="%s"`, voided.VoidedAt.UTC().Format("2006-01-02T15:04:05Z"))},
		{"notice", "This stocktake is voided."},
		{"who", " by clerk."},
		{"lines kept", "LMP-1"},
		{"counts kept", "&#43;2"},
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
		t.Error("a voided stocktake is marked live")
	}
	for _, absent := range noCostText {
		if strings.Contains(body, absent) {
			t.Errorf("the voided page shows %q", absent)
		}
	}
}

func TestTheStocktakePrintIsAnInternalSheet(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	body := s.do(t, http.MethodGet, stocktakePath(made.ID), nil, root).Body.String()
	sheet := printSheet(t, body)
	for _, want := range []string{
		`<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
		fmt.Sprintf(`<span class="sr-only print:not-sr-only">Stocktake </span>%s</p>`, stocktakeNumber(made.ID)),
		`<dt class="opacity-60">Date</dt>`, `<dt class="opacity-60">Note</dt>`, "Shelf check\nsecond line",
		"LMP-1", "Desk lamp", "BLB", "Bulb", `>SKU</th>`, `>Name</th>`, `>Expected</th>`, `>Counted</th>`, `>Change</th>`,
		"&#43;2", "-2",
	} {
		if !strings.Contains(sheet, want) {
			t.Errorf("the print sheet is missing %q", want)
		}
	}
	absent := append([]string{"Client", "Supplier", "Reference", "Payment", "Voided", "<footer", "Made by", "Price"}, noCostText...)
	for _, word := range absent {
		if strings.Contains(sheet, word) {
			t.Errorf("the print sheet shows %q", word)
		}
	}
	t.Run("a voided stocktake prints Voided with its date", func(t *testing.T) {
		if _, err := s.site.stocktakes.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
			t.Fatal(err)
		}
		sheet := printSheet(t, s.do(t, http.MethodGet, stocktakePath(made.ID), nil, root).Body.String())
		if !strings.Contains(sheet, `<p class="receipt-voided"><span class="font-semibold">Voided</span> <time datetime="`) {
			t.Error("the voided print does not say Voided with a date")
		}
	})
}

func TestThePaperPicksTheStocktakePrintStylesheet(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	tests := []struct {
		name   string
		target string
		is58   bool
	}{
		{"80 mm by default", stocktakePath(made.ID), false},
		{"58 mm", stocktakePath(made.ID) + "?paper=58", true},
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

func TestTheStocktakePageEscapesWhatUsersWrote(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "HOS", Name: hostile, Unit: hostile})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 5, "1")}})
	made := s.count(t, hostile, ledger.NewStocktakeLine{ItemID: item.ID, Expected: 5, Counted: 4})
	for _, target := range []string{stocktakePath(made.ID), stocktakePath(made.ID) + "/history", stocktakePath(made.ID) + "/history/1"} {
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

func TestWasteSalePurchasePagesAreUnchangedByTheStocktakeMode(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t).withWastes()
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
	waste := s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1})
	tests := []struct {
		name   string
		target string
		want   []string
		absent []string
	}{
		{"sale", fmt.Sprintf("/sales/%d", sale.ID), []string{">Price (USD)</th>", ">Amount (USD)</th>", ">Total (USD)</dt>"},
			[]string{"Expected", "Counted"}},
		{"purchase", fmt.Sprintf("/purchases/%d", p.ID), []string{">Unit cost (USD)</th>", ">Total (USD)</dt>"},
			[]string{"Expected", "Counted"}},
		{"waste", wastePath(waste.ID), []string{">Cost (USD)</th>", ">Total cost (USD)</dt>"}, []string{"Expected", "Counted"}},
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
