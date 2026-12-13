package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// voidedWaste voids waste through the ledger and returns it as it is then.
func (s *testSite) voidedWaste(t *testing.T, waste ledger.Waste) ledger.Waste {
	t.Helper()
	voided, err := s.site.wastes.Void(t.Context(), s.actor(t), waste.ID, waste.Version)
	if err != nil {
		t.Fatalf("void waste: %v", err)
	}
	return voided
}

func TestAWasteRestoreThatRecostsNothingRestoresDirectly(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	voided := s.voidedWaste(t, made)

	wantRedirect(t, s.do(t, http.MethodPost, wasteRestorePath(made.ID), voidForm(voided.Version), root), wastePath(made.ID))
	got := s.mustGetWaste(t, made.ID)
	if !got.VoidedAt.IsZero() {
		t.Fatal("the waste is still voided")
	}
	body := s.do(t, http.MethodGet, wastePath(made.ID), nil, root).Body.String()
	if strings.Contains(body, "This waste is voided.") || !strings.Contains(body, `<a href="/waste/1/edit" class="btn btn-sm">Edit</a>`) {
		t.Error("the page is not the live one")
	}

	t.Run("a restore sent after another says so and writes nothing", func(t *testing.T) {
		actions := s.actionCount(t)
		rec := s.do(t, http.MethodPost, wasteRestorePath(made.ID), voidForm(voided.Version), root)
		page := s.wantRefusedTo(t, rec, root, wastePath(made.ID), wasteRestoredAlready)
		if strings.Contains(page, "This waste is voided.") {
			t.Error("the page is not the live one")
		}
		again := s.do(t, http.MethodPost, wasteRestorePath(made.ID), voidForm(got.Version), root)
		s.wantRefusedTo(t, again, root, wastePath(made.ID), wasteRestoredAlready)
		if s.actionCount(t) != actions {
			t.Error("a second restore wrote something")
		}
	})
	t.Run("an unknown waste is not found", func(t *testing.T) {
		if rec := s.do(t, http.MethodPost, "/waste/99/restore", voidForm(1), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, wasteRestorePath(made.ID), voidForm(got.Version), ""), "/sign-in")
	})
}

func TestAWasteRestoreThatRecostsLaterDocumentsIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	_, first, _, _, _ := s.wasteRecosting(t)
	// The void and its confirmation re-cost the later documents already; the
	// restore re-costs them back.
	voided := s.voidedWaste(t, first)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, wasteRestorePath(first.ID), voidForm(voided.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Restore waste #0001 · Invend", `action="/waste/1/restore"`, "<li>Restore</li>",
		"Restoring Waste\u00a0#0001 re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"Confirm restores Waste\u00a0#0001 and re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"first the waste is restored and its goods leave stock again",
		`href="/waste/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions || s.mustGetWaste(t, first.ID).VoidedAt.IsZero() {
		t.Fatal("asking to confirm wrote something")
	}
	wantRedirect(t, s.do(t, http.MethodPost, wasteRestorePath(first.ID), confirmed(voidForm(voided.Version)), root), wastePath(first.ID))
	if !s.mustGetWaste(t, first.ID).VoidedAt.IsZero() {
		t.Error("the confirmed restore did not restore the waste")
	}
}

func TestAWasteRestoreThatTheLedgerRefusesIsSaidInAToast(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)

	tests := []struct {
		name  string
		setUp func(t *testing.T) ledger.Waste
		wants []string
	}{
		{
			name: "an archived item is named",
			setUp: func(t *testing.T) ledger.Waste {
				lamp := s.addItem(t, catalog.NewItem{SKU: "ARC", Name: "Archived lamp", Unit: "pcs"})
				s.stock(t, lamp, 5)
				voided := s.voidedWaste(t, s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1}))
				if _, err := s.items.Archive(t.Context(), s.actor(t), lamp.ID); err != nil {
					t.Fatal(err)
				}
				return voided
			},
			wants: []string{" Archived lamp (ARC) is archived; unarchive it to restore this waste."},
		},
		{
			name: "stock sold meanwhile names the date",
			setUp: func(t *testing.T) ledger.Waste {
				lamp := s.addItem(t, catalog.NewItem{SKU: "SLD", Name: "Sold lamp", Unit: "pcs"})
				s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
				time.Sleep(2 * time.Millisecond)
				voided := s.voidedWaste(t, s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1}))
				time.Sleep(2 * time.Millisecond)
				s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 5, "15.00")}})
				return voided
			},
			wants: []string{" Sold lamp (SLD): stock would fall to ", `<time datetime="`},
		},
		{
			name: "a stocktake with no stock to value its units asks for a cost",
			setUp: func(t *testing.T) ledger.Waste {
				lamp := s.addItem(t, catalog.NewItem{SKU: "CNT", Name: "Counted lamp", Unit: "pcs"})
				s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
				time.Sleep(2 * time.Millisecond)
				voided := s.voidedWaste(t, s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 3}))
				time.Sleep(2 * time.Millisecond)
				s.countStock(t, lamp, 3, 4)
				return voided
			},
			wants: []string{
				"Counted lamp (CNT) has no stock at ", "to value the units a stocktake found; give that stocktake a cost, or leave stock before it.",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			voided := tt.setUp(t)
			actions := s.actionCount(t)
			rec := s.do(t, http.MethodPost, wasteRestorePath(voided.ID), voidForm(voided.Version), root)
			body := s.wantRefusedTo(t, rec, root, wastePath(voided.ID), wasteNotRestored)
			for _, want := range tt.wants {
				if !strings.Contains(body, want) && !strings.Contains(plainText(body), want) {
					t.Errorf("the toast does not say %q", want)
				}
			}
			if s.actionCount(t) != actions || s.mustGetWaste(t, voided.ID).VoidedAt.IsZero() {
				t.Error("a refused restore wrote something")
			}
		})
	}
}
