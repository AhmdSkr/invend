package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// voidedStocktake voids stocktake through the ledger and returns it as it is
// then.
func (s *testSite) voidedStocktake(t *testing.T, stocktake ledger.Stocktake) ledger.Stocktake {
	t.Helper()
	voided, err := s.site.stocktakes.Void(t.Context(), s.actor(t), stocktake.ID, stocktake.Version)
	if err != nil {
		t.Fatalf("void stocktake: %v", err)
	}
	return voided
}

func TestAStocktakeRestoreThatRecostsNothingRestoresDirectly(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	voided := s.voidedStocktake(t, made)

	wantRedirect(t, s.do(t, http.MethodPost, stocktakeRestorePath(made.ID), voidForm(voided.Version), root), stocktakePath(made.ID))
	got := s.mustGetStocktake(t, made.ID)
	if !got.VoidedAt.IsZero() {
		t.Fatal("the stocktake is still voided")
	}
	body := s.do(t, http.MethodGet, stocktakePath(made.ID), nil, root).Body.String()
	if strings.Contains(body, "This stocktake is voided.") || !strings.Contains(body, `<a href="/stocktakes/1/edit" class="btn btn-sm">Edit</a>`) {
		t.Error("the page is not the live one")
	}

	t.Run("a restore sent after another says so and writes nothing", func(t *testing.T) {
		actions := s.actionCount(t)
		rec := s.do(t, http.MethodPost, stocktakeRestorePath(made.ID), voidForm(voided.Version), root)
		page := s.wantRefusedTo(t, rec, root, stocktakePath(made.ID), stocktakeRestoredAlready)
		if strings.Contains(page, "This stocktake is voided.") {
			t.Error("the page is not the live one")
		}
		again := s.do(t, http.MethodPost, stocktakeRestorePath(made.ID), voidForm(got.Version), root)
		s.wantRefusedTo(t, again, root, stocktakePath(made.ID), stocktakeRestoredAlready)
		if s.actionCount(t) != actions {
			t.Error("a second restore wrote something")
		}
	})
	t.Run("an unknown stocktake is not found", func(t *testing.T) {
		if rec := s.do(t, http.MethodPost, "/stocktakes/99/restore", voidForm(1), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, stocktakeRestorePath(made.ID), voidForm(got.Version), ""), "/sign-in")
	})
}

func TestAStocktakeRestoreThatRecostsLaterDocumentsIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t).withWastes()
	_, root := s.setUp(t)
	_, first, _, _, _ := s.stocktakeRecosting(t)
	// The void re-costs the later documents already; the restore re-costs them back.
	voided := s.voidedStocktake(t, first)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, stocktakeRestorePath(first.ID), voidForm(voided.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Restore stocktake #0001 · Invend", `action="/stocktakes/1/restore"`, "<li>Restore</li>",
		"Restoring Stocktake\u00a0#0001 re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"Confirm restores Stocktake\u00a0#0001 and re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"first the stocktake is restored and its change in stock is applied again",
		`href="/stocktakes/2" class="link">Stocktake&nbsp;#0002</a>`,
		`href="/stocktakes/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if got := sectionOf(body, "Stocktakes re-costed"); strings.Contains(got, "<bdi>$</bdi>") || strings.Contains(got, "Cost") {
		t.Error("the stocktakes table shows a cost")
	}
	if s.actionCount(t) != actions || s.mustGetStocktake(t, first.ID).VoidedAt.IsZero() {
		t.Fatal("asking to confirm wrote something")
	}
	wantRedirect(t, s.do(t, http.MethodPost, stocktakeRestorePath(first.ID), confirmed(voidForm(voided.Version)), root), stocktakePath(first.ID))
	if !s.mustGetStocktake(t, first.ID).VoidedAt.IsZero() {
		t.Error("the confirmed restore did not restore the stocktake")
	}
}

func TestAStocktakeRestoreThatTheLedgerRefusesIsSaidInAToast(t *testing.T) {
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
				voided := s.voidedStocktake(t, s.count(t, "Count", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 5, Counted: 4}))
				if _, err := s.items.Archive(t.Context(), s.actor(t), lamp.ID); err != nil {
					t.Fatal(err)
				}
				return voided
			},
			wants: []string{" Archived lamp (ARC) is archived; unarchive it to restore this stocktake."},
		},
		{
			name: "stock sold meanwhile names the date",
			setUp: func(t *testing.T) ledger.Stocktake {
				lamp := s.addItem(t, catalog.NewItem{SKU: "SLD", Name: "Sold lamp", Unit: "pcs"})
				s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
				time.Sleep(2 * time.Millisecond)
				voided := s.voidedStocktake(t, s.count(t, "Count", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 5, Counted: 3}))
				time.Sleep(2 * time.Millisecond)
				s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 5, "15.00")}})
				return voided
			},
			wants: []string{" Sold lamp (SLD): stock would fall to ", `<time datetime="`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			voided := tt.setUp(t)
			actions := s.actionCount(t)
			rec := s.do(t, http.MethodPost, stocktakeRestorePath(voided.ID), voidForm(voided.Version), root)
			body := s.wantRefusedTo(t, rec, root, stocktakePath(voided.ID), stocktakeNotRestored)
			for _, want := range tt.wants {
				if !strings.Contains(body, want) && !strings.Contains(plainText(body), want) {
					t.Errorf("the toast does not say %q", want)
				}
			}
			if s.actionCount(t) != actions || s.mustGetStocktake(t, voided.ID).VoidedAt.IsZero() {
				t.Error("a refused restore wrote something")
			}
		})
	}
}

func TestAStaleStocktakeRestoreIsRefused(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	voided := s.voidedStocktake(t, made)
	if _, err := s.site.stocktakes.Restore(t.Context(), s.actor(t), made.ID, voided.Version); err != nil {
		t.Fatal(err)
	}
	again := s.voidedStocktake(t, s.mustGetStocktake(t, made.ID))
	actions := s.actionCount(t)

	// A restore read before the stocktake was restored and voided again.
	rec := s.do(t, http.MethodPost, stocktakeRestorePath(made.ID), voidForm(voided.Version), root)
	s.wantRefusedTo(t, rec, root, stocktakePath(made.ID), stocktakeRestoreStale)
	if s.actionCount(t) != actions || s.mustGetStocktake(t, made.ID).VoidedAt.IsZero() || again.Version == voided.Version {
		t.Error("a stale restore wrote something")
	}
}
