package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/ledger"
)

func TestTheWastePageOffersTheButtonsOfItsState(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)

	t.Run("a live waste offers Edit, Void, Print and History", func(t *testing.T) {
		body := s.do(t, http.MethodGet, wastePath(made.ID), nil, root).Body.String()
		for _, want := range []string{
			`<a href="/waste/1/edit" class="btn btn-sm">Edit</a>`, `id="receipt-print" hidden`, `href="/waste/1/history"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the live page is missing %q", want)
			}
		}
		wantConfirmDialog(t, body, confirmDialog{
			id: "confirm-void", trigger: "Void", title: "Void waste #0001", says: "go back in stock",
			action: "/waste/1/void", confirm: "btn-error",
		})
		for _, absent := range []string{">Restore</button>", "confirm-restore"} {
			if strings.Contains(body, absent) {
				t.Errorf("the live page shows %q", absent)
			}
		}
	})
	t.Run("a voided waste offers Restore, Print and History", func(t *testing.T) {
		if _, err := s.site.wastes.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
			t.Fatal(err)
		}
		body := s.do(t, http.MethodGet, wastePath(made.ID), nil, root).Body.String()
		for _, want := range []string{`id="receipt-print" hidden`, `href="/waste/1/history"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the voided page is missing %q", want)
			}
		}
		wantConfirmDialog(t, body, confirmDialog{
			id: "confirm-restore", trigger: "Restore", title: "Restore waste #0001", says: "leave stock again",
			action: "/waste/1/restore", confirm: "btn-primary",
		})
		for _, absent := range []string{">Edit</a>", ">Void</button>", "confirm-void"} {
			if strings.Contains(body, absent) {
				t.Errorf("the voided page shows %q", absent)
			}
		}
	})
}

func TestAWasteVoidThatRecostsNothingVoidsDirectly(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)

	wantRedirect(t, s.do(t, http.MethodPost, wasteVoidPath(made.ID), voidForm(made.Version), root), wastePath(made.ID))
	got := s.mustGetWaste(t, made.ID)
	if got.VoidedAt.IsZero() {
		t.Fatal("the waste is not voided")
	}
	body := s.do(t, http.MethodGet, wastePath(made.ID), nil, root).Body.String()
	if !strings.Contains(body, "This waste is voided.") || !strings.Contains(body, "<bdi>$</bdi>&nbsp;32.50") {
		t.Error("the page does not say it was voided, with the lines it held")
	}

	t.Run("voiding it again is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, wasteVoidPath(made.ID), voidForm(got.Version), root)
		s.wantRefusedTo(t, rec, root, wastePath(made.ID), wasteVoidedAlready)
	})
	t.Run("a void sent before another one says so", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, wasteVoidPath(made.ID), voidForm(made.Version), root)
		s.wantRefusedTo(t, rec, root, wastePath(made.ID), wasteVoidedAlready)
	})
	t.Run("an unknown waste is not found", func(t *testing.T) {
		if rec := s.do(t, http.MethodPost, "/waste/99/void", voidForm(1), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, wasteVoidPath(made.ID), voidForm(made.Version), ""), "/sign-in")
	})
}

func TestAWasteVoidThatRecostsLaterDocumentsIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	_, first, _, _, _ := s.wasteRecosting(t)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, wasteVoidPath(first.ID), voidForm(first.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Void waste #0001 · Invend", `action="/waste/1/void"`, `<input type="hidden" name="version" value="1">`,
		`<li><a href="/waste">Waste</a></li>`, `<li><a href="/waste/1">Waste #0001</a></li>`, "<li>Void</li>",
		"Voiding Waste\u00a0#0001 re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"Confirm voids Waste\u00a0#0001 and re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"first the waste is voided and its goods go back in stock",
		`href="/waste/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if got := sectionOf(body, "Stocktakes re-costed"); strings.Contains(got, "<bdi>$</bdi>") {
		t.Error("the stocktakes table shows a cost")
	}
	if s.actionCount(t) != actions || !s.mustGetWaste(t, first.ID).VoidedAt.IsZero() {
		t.Fatal("asking to confirm wrote something")
	}
	wantRedirect(t, s.do(t, http.MethodPost, wasteVoidPath(first.ID), confirmed(voidForm(first.Version)), root), wastePath(first.ID))
	if s.mustGetWaste(t, first.ID).VoidedAt.IsZero() {
		t.Error("the confirmed void did not void the waste")
	}
}

func TestAStaleWasteVoidIsRefused(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	if _, err := s.site.wastes.Edit(t.Context(), s.actor(t), made.ID, ledger.WasteEdit{
		Version: made.Version, Note: "Changed", Lines: []ledger.NewWasteLine{{ItemID: made.Lines[0].ItemID, Quantity: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, wasteVoidPath(made.ID), voidForm(made.Version), root)
	s.wantRefusedTo(t, rec, root, wastePath(made.ID), wasteVoidStale)
	if s.actionCount(t) != actions || !s.mustGetWaste(t, made.ID).VoidedAt.IsZero() {
		t.Error("a stale void wrote something")
	}
}

func TestAWasteVoidThatTheLedgerRefusesIsSaidInAToast(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)

	t.Run("an archived item is named", func(t *testing.T) {
		lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
		s.stock(t, lamp, 5)
		made := s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1})
		if _, err := s.items.Archive(t.Context(), s.actor(t), lamp.ID); err != nil {
			t.Fatal(err)
		}
		actions := s.actionCount(t)
		rec := s.do(t, http.MethodPost, wasteVoidPath(made.ID), voidForm(made.Version), root)
		body := s.wantRefusedTo(t, rec, root, wastePath(made.ID), wasteNotVoided)
		if want := " Desk lamp (LMP) is archived; unarchive it to void this waste."; !strings.Contains(body, want) {
			t.Errorf("the toast does not say %q", want)
		}
		if s.actionCount(t) != actions || !s.mustGetWaste(t, made.ID).VoidedAt.IsZero() {
			t.Error("a refused void wrote something")
		}
	})
	t.Run("stock over its limit names the date", func(t *testing.T) {
		cap := s.addItem(t, catalog.NewItem{SKU: "CAP", Name: "Capped", Unit: "pcs"})
		s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(cap, costing.MaxQuantity, "1.00")}})
		time.Sleep(2 * time.Millisecond)
		made := s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: cap.ID, Quantity: 1})
		time.Sleep(2 * time.Millisecond)
		s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(cap, 1, "1.00")}})
		rec := s.do(t, http.MethodPost, wasteVoidPath(made.ID), voidForm(made.Version), root)
		body := s.wantRefusedTo(t, rec, root, wastePath(made.ID), wasteNotVoided)
		if want := " Capped (CAP): stock would go over its limit on "; !strings.Contains(body, want) {
			t.Errorf("the toast does not say %q", want)
		}
		if !strings.Contains(body, `<time datetime="`) {
			t.Error("the toast does not name its date in local time")
		}
	})
}
