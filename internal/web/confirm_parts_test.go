package web

import "testing"

// The confirmation pieces are rendered through the doc part renderer, so
// they are added to its names.
func init() {
	docPartNames = append(docPartNames, "confirm-sales", "confirm-items", "confirm-bar")
}

func TestTheConfirmationSentenceSaysWhatConfirmDoes(t *testing.T) {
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
	void := renderDocPart(t, "confirm-bar", purchaseConfirmPage{SaleID: 1, IsVoid: true, Header: docHeader{Kind: "Sale", Number: "#0001"}}.Bar())
	restore := renderDocPart(t, "confirm-bar", purchaseConfirmPage{SaleID: 1, IsVoid: true, IsRestore: true, Header: docHeader{Kind: "Sale", Number: "#0001"}}.Bar())
	edit := renderDocPart(t, "confirm-bar", purchaseConfirmPage{PurchaseID: 1, AllSales: 1}.Bar())
	wantDocMarkup(t, void, []string{`href="/sales/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`}, nil)
	wantDocMarkup(t, restore, []string{`href="/sales/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`}, []string{"btn-error"})
	wantDocMarkup(t, edit, []string{`name="cancel" value="1" class="btn btn-sm">Cancel</button>`, `btn-primary">Confirm`}, []string{"<a "})
}

func TestTheConfirmationCostTablesShowNowAndAfter(t *testing.T) {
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
