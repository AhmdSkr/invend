package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

func TestTheStocktakePageOffersTheButtonsOfItsState(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)

	t.Run("a live stocktake offers Edit, Void, Print and History", func(t *testing.T) {
		body := s.do(t, http.MethodGet, stocktakePath(made.ID), nil, root).Body.String()
		for _, want := range []string{
			`<a href="/stocktakes/1/edit" class="btn btn-sm">Edit</a>`, `id="receipt-print" hidden`, `href="/stocktakes/1/history"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the live page is missing %q", want)
			}
		}
		wantConfirmDialog(t, body, confirmDialog{
			id: "confirm-void", trigger: "Void", title: "Void stocktake #0001", says: "change in stock is taken back",
			action: "/stocktakes/1/void", confirm: "btn-error",
		})
		for _, absent := range []string{">Restore</button>", "confirm-restore"} {
			if strings.Contains(body, absent) {
				t.Errorf("the live page shows %q", absent)
			}
		}
	})
	t.Run("a voided stocktake offers Restore, Print and History", func(t *testing.T) {
		if _, err := s.site.stocktakes.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
			t.Fatal(err)
		}
		body := s.do(t, http.MethodGet, stocktakePath(made.ID), nil, root).Body.String()
		for _, want := range []string{`id="receipt-print" hidden`, `href="/stocktakes/1/history"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the voided page is missing %q", want)
			}
		}
		wantConfirmDialog(t, body, confirmDialog{
			id: "confirm-restore", trigger: "Restore", title: "Restore stocktake #0001", says: "change in stock is applied again",
			action: "/stocktakes/1/restore", confirm: "btn-primary",
		})
		for _, absent := range []string{">Edit</a>", ">Void</button>", "confirm-void"} {
			if strings.Contains(body, absent) {
				t.Errorf("the voided page shows %q", absent)
			}
		}
	})
}

func TestAStocktakeVoidThatRecostsNothingVoidsDirectly(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)

	wantRedirect(t, s.do(t, http.MethodPost, stocktakeVoidPath(made.ID), voidForm(made.Version), root), stocktakePath(made.ID))
	got := s.mustGetStocktake(t, made.ID)
	if got.VoidedAt.IsZero() {
		t.Fatal("the stocktake is not voided")
	}
	body := s.do(t, http.MethodGet, stocktakePath(made.ID), nil, root).Body.String()
	if !strings.Contains(body, "This stocktake is voided.") || !strings.Contains(body, "LMP-1") {
		t.Error("the page does not say it was voided, with the lines it held")
	}

	t.Run("voiding it again is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, stocktakeVoidPath(made.ID), voidForm(got.Version), root)
		s.wantRefusedTo(t, rec, root, stocktakePath(made.ID), stocktakeVoidedAlready)
	})
	t.Run("a void sent before another one says so", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, stocktakeVoidPath(made.ID), voidForm(made.Version), root)
		s.wantRefusedTo(t, rec, root, stocktakePath(made.ID), stocktakeVoidedAlready)
	})
	t.Run("an unknown stocktake is not found", func(t *testing.T) {
		if rec := s.do(t, http.MethodPost, "/stocktakes/99/void", voidForm(1), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, stocktakeVoidPath(made.ID), voidForm(made.Version), ""), "/sign-in")
	})
}

func TestAStocktakeVoidThatRecostsLaterDocumentsIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t).withWastes()
	_, root := s.setUp(t)
	_, first, _, _, _ := s.stocktakeRecosting(t)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, stocktakeVoidPath(first.ID), voidForm(first.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Void stocktake #0001 · Invend", `action="/stocktakes/1/void"`, `<input type="hidden" name="version" value="1">`,
		`<li><a href="/stocktakes">Stocktakes</a></li>`, `<li><a href="/stocktakes/1">Stocktake #0001</a></li>`, "<li>Void</li>",
		"Voiding Stocktake\u00a0#0001 re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"Confirm voids Stocktake\u00a0#0001 and re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"first the stocktake is voided and its change in stock is taken back",
		`href="/stocktakes/2" class="link">Stocktake&nbsp;#0002</a>`,
		`href="/stocktakes/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if got := sectionOf(body, "Stocktakes re-costed"); strings.Contains(got, "<bdi>$</bdi>") || strings.Contains(got, "Cost") {
		t.Error("the stocktakes table shows a cost")
	}
	if s.actionCount(t) != actions || !s.mustGetStocktake(t, first.ID).VoidedAt.IsZero() {
		t.Fatal("asking to confirm wrote something")
	}
	wantRedirect(t, s.do(t, http.MethodPost, stocktakeVoidPath(first.ID), confirmed(voidForm(first.Version)), root), stocktakePath(first.ID))
	if s.mustGetStocktake(t, first.ID).VoidedAt.IsZero() {
		t.Error("the confirmed void did not void the stocktake")
	}
}

func TestAStaleStocktakeVoidIsRefused(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	if _, err := s.site.stocktakes.Edit(t.Context(), s.actor(t), made.ID, ledger.StocktakeEdit{
		Version: made.Version, Note: "Changed", Lines: []ledger.NewStocktakeLine{
			{ItemID: made.Lines[0].ItemID, Expected: 10, Counted: 12, UnitCost: typedFigure},
			{ItemID: made.Lines[1].ItemID, Expected: 10, Counted: 8},
		},
	}); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, stocktakeVoidPath(made.ID), voidForm(made.Version), root)
	s.wantRefusedTo(t, rec, root, stocktakePath(made.ID), stocktakeVoidStale)
	if s.actionCount(t) != actions || !s.mustGetStocktake(t, made.ID).VoidedAt.IsZero() {
		t.Error("a stale void wrote something")
	}
}

func TestAStocktakeVoidThatTheLedgerRefusesIsSaidInAToast(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)

	tests := []struct {
		name  string
		setUp func(t *testing.T) ledger.Stocktake
		wants []string
	}{
		{
			name: "an archived item is named",
			setUp: func(t *testing.T) ledger.Stocktake {
				lamp := s.addItem(t, catalog.NewItem{SKU: "ARC", Name: "Archived lamp", Unit: "pcs"})
				s.stock(t, lamp, 5)
				time.Sleep(2 * time.Millisecond)
				made := s.count(t, "Count", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 5, Counted: 4})
				if _, err := s.items.Archive(t.Context(), s.actor(t), lamp.ID); err != nil {
					t.Fatal(err)
				}
				return made
			},
			wants: []string{" Archived lamp (ARC) is archived; unarchive it to void this stocktake."},
		},
		{
			name: "units sold meanwhile name the date",
			setUp: func(t *testing.T) ledger.Stocktake {
				lamp := s.addItem(t, catalog.NewItem{SKU: "SLD", Name: "Sold lamp", Unit: "pcs"})
				s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
				time.Sleep(2 * time.Millisecond)
				made := s.count(t, "Count", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 5, Counted: 7, UnitCost: "10.00"})
				time.Sleep(2 * time.Millisecond)
				s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 7, "15.00")}})
				return made
			},
			wants: []string{" Sold lamp (SLD): stock would fall to ", `<time datetime="`},
		},
		{
			name: "a later count with no stock to value its units asks for a cost",
			setUp: func(t *testing.T) ledger.Stocktake {
				lamp := s.addItem(t, catalog.NewItem{SKU: "CNT", Name: "Counted lamp", Unit: "pcs"})
				made := s.count(t, "Found", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 0, Counted: 3, UnitCost: "5.00"})
				time.Sleep(2 * time.Millisecond)
				s.count(t, "Later", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 3, Counted: 4})
				return made
			},
			wants: []string{
				"Counted lamp (CNT) has no stock at ", "to value the units a stocktake found; give that stocktake a cost, or leave stock before it.",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			made := tt.setUp(t)
			actions := s.actionCount(t)
			rec := s.do(t, http.MethodPost, stocktakeVoidPath(made.ID), voidForm(made.Version), root)
			body := s.wantRefusedTo(t, rec, root, stocktakePath(made.ID), stocktakeNotVoided)
			for _, want := range tt.wants {
				if !strings.Contains(body, want) && !strings.Contains(plainText(body), want) {
					t.Errorf("the toast does not say %q", want)
				}
			}
			if s.actionCount(t) != actions || !s.mustGetStocktake(t, made.ID).VoidedAt.IsZero() {
				t.Error("a refused void wrote something")
			}
		})
	}
}
