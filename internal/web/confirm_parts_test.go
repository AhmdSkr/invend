package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// The confirmation pieces are rendered through the doc part renderer, so
// they are added to its names.
func init() {
	docPartNames = append(docPartNames, "confirm-sales", "confirm-items", "confirm-bar", "confirm-wastes", "confirm-stocktakes")
}

func TestTheConfirmationSentenceSaysWhatConfirmDoes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		page purchaseConfirmPage
		want string
	}{
		{
			name: "a void with refunds and re-costed sales",
			page: purchaseConfirmPage{SaleID: 14, IsVoid: true, AllSales: 2, Refunds: []int64{1, 2}, Header: docHeader{Kind: "Sale", Number: "#0014"}},
			want: "Confirm voids Sale #0014, its 2 refunds, and re-costs 2 later sales.",
		},
		{
			name: "a restore with one return",
			page: purchaseConfirmPage{PurchaseID: 8, IsVoid: true, IsRestore: true, Returns: []int64{3}, Header: docHeader{Kind: "Purchase", Number: "#0008"}},
			want: "Confirm restores Purchase #0008 and its 1 return.",
		},
		{
			name: "a plain void",
			page: purchaseConfirmPage{SaleID: 23, IsVoid: true, Header: docHeader{Kind: "Sale", Number: "#0023"}},
			want: "Confirm voids Sale #0023. Nothing else changes.",
		},
		{
			name: "an edit that re-costs one sale",
			page: purchaseConfirmPage{PurchaseID: 8, AllSales: 1, Header: docHeader{Kind: "Purchase", Number: "#0008"}},
			want: "Confirm saves Purchase #0008 and re-costs 1 later sale.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.page.Bar().Sentence; got != tt.want {
				t.Errorf("sentence = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTheConfirmationBannerListsTheStepsInOrder(t *testing.T) {
	t.Parallel()
	page := purchaseConfirmPage{SaleID: 14, IsVoid: true, AllSales: 2, Refunds: []int64{1, 2}, Header: docHeader{Kind: "Sale", Number: "#0014"}}
	banner := page.Banner()
	if want := "Voiding Sale #0014 re-costs 2 later sales."; banner.Title != want {
		t.Errorf("title = %q, want %q", banner.Title, want)
	}
	want := "In this order: first the sale is voided and its goods go back in stock, then its 2 refunds are voided with it, last the costs of 2 later sales are recalculated from the purchases that remain. Nothing is changed until you press Confirm."
	if banner.Detail != want {
		t.Errorf("detail = %q, want %q", banner.Detail, want)
	}
	plain := purchaseConfirmPage{SaleID: 23, IsVoid: true, Header: docHeader{Kind: "Sale", Number: "#0023"}}.Banner()
	if want := "Voiding Sale #0023 changes only the sale itself."; plain.Title != want {
		t.Errorf("plain title = %q, want %q", plain.Title, want)
	}
}

func TestTheConfirmationBarColoursAndCancels(t *testing.T) {
	t.Parallel()
	void := renderDocPart(t, "confirm-bar", purchaseConfirmPage{SaleID: 1, IsVoid: true, Header: docHeader{Kind: "Sale", Number: "#0001"}}.Bar())
	restore := renderDocPart(t, "confirm-bar", purchaseConfirmPage{SaleID: 1, IsVoid: true, IsRestore: true, Header: docHeader{Kind: "Sale", Number: "#0001"}}.Bar())
	edit := renderDocPart(t, "confirm-bar", purchaseConfirmPage{PurchaseID: 1, AllSales: 1}.Bar())
	wantDocMarkup(t, void, []string{`href="/sales/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`}, nil)
	wantDocMarkup(t, restore, []string{`href="/sales/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`}, []string{"btn-error"})
	wantDocMarkup(t, edit, []string{`name="cancel" value="1" class="btn btn-sm">Cancel</button>`, `btn-primary">Confirm`}, []string{"<a "})
}

func TestTheConfirmationCostTablesShowNowAndAfter(t *testing.T) {
	t.Parallel()
	now := &shownPrice{Symbol: "$", Amount: "11.40"}
	after := &shownPrice{Symbol: "$", Amount: "12.75"}
	items := renderDocPart(t, "confirm-items", confirmItems{Currency: "USD", Rows: []confirmItemRow{
		{Name: "Desk lamp", SKU: "LMP", Now: now, After: after},
		{Name: "USB cable", SKU: "USB-C", After: after},
	}})
	wantDocMarkup(t, items, []string{
		"Average cost, now &rarr; after (USD)", `<div class="font-medium wrap-anywhere"><bdi dir="auto">Desk lamp</bdi></div>`,
		`<bdi>$</bdi>&nbsp;11.40</span> &rarr; <span class="whitespace-nowrap font-semibold"><bdi>$</bdi>&nbsp;12.75`, `none &rarr; <span`,
	}, nil)
	sales := renderDocPart(t, "confirm-sales", confirmSales{Currency: "USD", Total: 41, Pages: 3, From: 21, To: 21, Prev: 1, Next: 3, Rows: []confirmSaleRow{
		{Number: "#0016", Href: "/sales/16", Old: now, New: after},
	}})
	wantDocMarkup(t, sales, []string{
		"Cost, now &rarr; after (USD)", `href="/sales/16" class="link">Sale&nbsp;#0016</a>`, "Showing 21–21 of 41",
		`name="page" value="1"`, `name="page" value="3"`,
	}, nil)
}

func TestTheConfirmationSentenceCountsWastesAndStocktakes(t *testing.T) {
	t.Parallel()
	head := docHeader{Kind: "Waste", Number: "#0007"}
	tests := []struct {
		name string
		page purchaseConfirmPage
		want string
	}{
		{
			name: "a plain void of a waste",
			page: purchaseConfirmPage{WasteID: 7, IsVoid: true, Header: head},
			want: "Confirm voids Waste #0007. Nothing else changes.",
		},
		{
			name: "a void that re-costs sales",
			page: purchaseConfirmPage{WasteID: 7, IsVoid: true, AllSales: 2, Header: head},
			want: "Confirm voids Waste #0007 and re-costs 2 later sales.",
		},
		{
			name: "an edit that re-costs one waste",
			page: purchaseConfirmPage{WasteID: 7, Wastes: []ledger.PreviewWaste{{WasteID: 8}}, Header: head},
			want: "Confirm saves Waste #0007 and re-costs 1 later waste.",
		},
		{
			name: "a restore that re-costs wastes and stocktakes",
			page: purchaseConfirmPage{
				WasteID: 7, IsVoid: true, IsRestore: true, Header: head,
				Wastes:     []ledger.PreviewWaste{{WasteID: 8}, {WasteID: 9}},
				Stocktakes: []ledger.PreviewStocktake{{StocktakeID: 1}},
			},
			want: "Confirm restores Waste #0007 and re-costs 2 later wastes and 1 later stocktake.",
		},
		{
			name: "everything at once",
			page: purchaseConfirmPage{
				WasteID: 7, AllSales: 3, Header: head,
				Wastes:     []ledger.PreviewWaste{{WasteID: 8}},
				Stocktakes: []ledger.PreviewStocktake{{StocktakeID: 1}, {StocktakeID: 2}},
			},
			want: "Confirm saves Waste #0007 and re-costs 3 later sales, 1 later waste and 2 later stocktakes.",
		},
		{
			name: "a plain edit of a stocktake",
			page: purchaseConfirmPage{StocktakeID: 7, Header: docHeader{Kind: "Stocktake", Number: "#0007"}},
			want: "Confirm saves Stocktake #0007. Nothing else changes.",
		},
		{
			name: "a void of a stocktake that re-costs a later sale and a later waste",
			page: purchaseConfirmPage{
				StocktakeID: 7, IsVoid: true, AllSales: 1, Wastes: []ledger.PreviewWaste{{WasteID: 2}},
				Header: docHeader{Kind: "Stocktake", Number: "#0007"},
			},
			want: "Confirm voids Stocktake #0007 and re-costs 1 later sale and 1 later waste.",
		},
		{
			name: "a purchase edit that re-costs a stocktake alone",
			page: purchaseConfirmPage{
				PurchaseID: 8, Header: docHeader{Kind: "Purchase", Number: "#0008"},
				Stocktakes: []ledger.PreviewStocktake{{StocktakeID: 1}},
			},
			want: "Confirm saves Purchase #0008 and re-costs 1 later stocktake.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.page.Bar().Sentence; got != tt.want {
				t.Errorf("sentence = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTheConfirmationBannerOfAWasteListsTheStepsInOrder(t *testing.T) {
	t.Parallel()
	page := purchaseConfirmPage{
		WasteID: 7, IsVoid: true, IsRestore: true, AllSales: 1, Header: docHeader{Kind: "Waste", Number: "#0007"},
		Stocktakes: []ledger.PreviewStocktake{{StocktakeID: 1}},
	}
	banner := page.Banner()
	if want := "Restoring Waste #0007 re-costs 1 later sale and 1 later stocktake."; banner.Title != want {
		t.Errorf("title = %q, want %q", banner.Title, want)
	}
	want := "In this order: first the waste is restored and its goods leave stock again, " +
		"then 1 later sale and 1 later stocktake are recalculated from the purchases that remain. " +
		"Nothing is changed until you press Confirm."
	if banner.Detail != want {
		t.Errorf("detail = %q, want %q", banner.Detail, want)
	}
}

func TestTheWasteAndStocktakeTablesShowACostForWastesOnly(t *testing.T) {
	t.Parallel()
	now := &shownPrice{Symbol: "$", Amount: "10.00"}
	after := &shownPrice{Symbol: "$", Amount: "11.50"}
	wastes := renderDocPart(t, "confirm-wastes", confirmWastes{Currency: "USD", Rows: []confirmWasteRow{
		{Number: "#0009", Href: "/waste/9", Old: now, New: after},
	}})
	wantDocMarkup(t, wastes, []string{
		"Wastes re-costed", "Cost, now &rarr; after (USD)", `href="/waste/9" class="link">Waste&nbsp;#0009</a>`,
		`<bdi>$</bdi>&nbsp;10.00</span> &rarr; <span class="whitespace-nowrap font-semibold"><bdi>$</bdi>&nbsp;11.50`,
	}, nil)
	stocktakes := renderDocPart(t, "confirm-stocktakes", confirmStocktakes{Rows: []confirmStocktakeRow{{Number: "#0005", Href: "/stocktakes/5"}}})
	wantDocMarkup(t, stocktakes, []string{"Stocktakes re-costed", `href="/stocktakes/5" class="link">Stocktake&nbsp;#0005</a>`}, []string{"<bdi>$</bdi>", "Cost", "&rarr;"})
}

func TestAPurchaseEditThatRecostsAWasteAndAStocktakeListsThem(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bought := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	waste := s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 2})
	time.Sleep(2 * time.Millisecond)
	count := s.countStock(t, lamp, 8, 7)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseEditPath(bought.ID), editForm(bought.Version, at(lamp, "10", "12.00")), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Saving Purchase #0001 re-costs 1 later waste and 1 later stocktake.",
		"Confirm saves Purchase #0001 and re-costs 1 later waste and 1 later stocktake.",
		"Wastes re-costed", `href="/waste/` + strconv.FormatInt(waste.ID, 10) + `" class="link">Waste&nbsp;#0001</a>`,
		"&nbsp;20.00</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;24.00</span>",
		"Stocktakes re-costed", `href="/stocktakes/` + strconv.FormatInt(count.ID, 10) + `" class="link">Stocktake&nbsp;#` + fmt.Sprintf("%04d", count.ID) + `</a>`,
		"Average cost, now",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if strings.Contains(body, "Sales re-costed") {
		t.Error("the confirmation lists sales though none are re-costed")
	}
	if got := sectionOf(body, "Stocktakes re-costed"); strings.Contains(got, "<bdi>$</bdi>") || strings.Contains(got, "Cost") {
		t.Errorf("the stocktakes table shows a cost: %s", got)
	}
	if s.actionCount(t) != actions {
		t.Error("asking to confirm wrote something")
	}
	wantRedirect(t, s.do(t, http.MethodPost, purchaseEditPath(bought.ID), confirmed(editForm(bought.Version, at(lamp, "10", "12.00"))), root),
		purchasePath(bought.ID))
}

func TestASaleEditThatRecostsAWasteAloneListsOnlyTheWaste(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
	time.Sleep(2 * time.Millisecond)
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "20.00")}})
	time.Sleep(2 * time.Millisecond)
	s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 3})

	rec := s.do(t, http.MethodPost, saleEditPath(sale.ID), saleEditForm(sale.Version, at(lamp, "3", "15.00")), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Saving Sale #0001 re-costs 1 later waste.", "Confirm saves Sale #0001 and re-costs 1 later waste.",
		"Wastes re-costed", `href="/waste/1" class="link">Waste&nbsp;#0001</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if strings.Contains(body, "Sales re-costed") || strings.Contains(body, "Stocktakes re-costed") {
		t.Error("the confirmation lists a table of documents that are not re-costed")
	}
}

func TestTheConfirmationOfASaleIsUnchangedWhenNoWasteOrStocktakeIsInvolved(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, first, _ := s.recostedExample(t)

	rec := s.do(t, http.MethodPost, saleEditPath(first.ID), saleEditForm(first.Version, at(lamp, "2", "15.00")), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{"Saving Sale #0001 re-costs 1 later sale.", "Confirm saves Sale #0001 and re-costs 1 later sale.", "Sales re-costed"} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	for _, absent := range []string{"Wastes re-costed", "Stocktakes re-costed", "data-confirm-waste", "data-confirm-stocktake"} {
		if strings.Contains(body, absent) {
			t.Errorf("the confirmation shows %q", absent)
		}
	}
}

func TestTheConfirmationOfAStocktakeNamesItsChangeInStockInBothDirections(t *testing.T) {
	t.Parallel()
	head := docHeader{Kind: "Stocktake", Number: "#0007"}
	tests := []struct {
		name string
		page purchaseConfirmPage
		want string
	}{
		{
			name: "a void takes the change back",
			page: purchaseConfirmPage{StocktakeID: 7, IsVoid: true, AllSales: 1, Header: head},
			want: "first the stocktake is voided and its change in stock is taken back",
		},
		{
			name: "a restore applies it again",
			page: purchaseConfirmPage{StocktakeID: 7, IsVoid: true, IsRestore: true, AllSales: 1, Header: head},
			want: "first the stocktake is restored and its change in stock is applied again",
		},
		{
			name: "an edit saves the changes",
			page: purchaseConfirmPage{StocktakeID: 7, AllSales: 1, Header: head},
			want: "first the stocktake is saved with your changes",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.page.Banner().Detail; !strings.Contains(got, tt.want) {
				t.Errorf("detail = %q, want it to hold %q", got, tt.want)
			}
		})
	}
	t.Run("the page is the stocktake's", func(t *testing.T) {
		page := purchaseConfirmPage{StocktakeID: 7, IsVoid: true}
		if page.Noun() != "stocktake" || page.DocPath() != "/stocktakes/7" || page.ListPath() != "/stocktakes" ||
			page.Section() != "stocktakes" || page.Title() != "Void stocktake #0007" {
			t.Errorf("got %q %q %q %q %q", page.Noun(), page.DocPath(), page.ListPath(), page.Section(), page.Title())
		}
	})
}

func TestTheRecalculationStepAgreesItsVerbWithWhatIsRecosted(t *testing.T) {
	t.Parallel()
	stocktakes := func(n int) []ledger.PreviewStocktake { return make([]ledger.PreviewStocktake, n) }
	tests := []struct {
		name string
		page purchaseConfirmPage
		want string
	}{
		{
			name: "one stocktake",
			page: purchaseConfirmPage{Stocktakes: stocktakes(1)},
			want: "1 later stocktake is recalculated from the purchases that remain",
		},
		{
			name: "two stocktakes",
			page: purchaseConfirmPage{Stocktakes: stocktakes(2)},
			want: "2 later stocktakes are recalculated from the purchases that remain",
		},
		{
			name: "sales and a stocktake",
			page: purchaseConfirmPage{AllSales: 2, Stocktakes: stocktakes(1)},
			want: "2 later sales and 1 later stocktake are recalculated from the purchases that remain",
		},
		{
			name: "no stocktake keeps the costs",
			page: purchaseConfirmPage{AllSales: 1},
			want: "the costs of 1 later sale are recalculated from the purchases that remain",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.page.recostStep(); got != tt.want {
				t.Errorf("step = %q, want %q", got, tt.want)
			}
		})
	}
}
