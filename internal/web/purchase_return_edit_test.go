package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// purchaseReturnEditForm is a return's edit form as a browser sends it: the
// version it was read at, the note, and for each pair of a purchase line
// number and a quantity its field.
func purchaseReturnEditForm(version int64, note string, quantities ...[2]string) url.Values {
	f := returnForm("", note, quantities...)
	f.Del(fieldKey)
	f.Set("version", strconv.FormatInt(version, 10))
	return f
}

func TestThePurchaseReturnEditFormShowsTheReturnAsItIsNow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	made := s.returnGoods(t, p.ID, "damaged", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	path := purchaseReturnEditPath(p.ID, made.ID)

	rec := s.do(t, http.MethodGet, path, nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Edit return #0001 · Invend", `action="/purchases/1/returns/1/edit"`, `<input type="hidden" name="version" value="1">`,
		`<li><a href="/purchases/1">Purchase #0001</a></li>`, `<li><a href="/purchases/1/returns/1">Return #0001</a></li>`, "<li>Edit</li>",
		`id="quantity_1" name="quantity_1" value="2" min="0" max="5"`, ">damaged</textarea>",
		`href="/purchases/1/returns/1" class="btn btn-ghost w-full">Cancel`, `class="btn btn-primary btn-lg w-full">Save changes`,
		"Edit Return&nbsp;#0001", "Made by " + rootName, "Return of",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the edit form is missing %q", want)
		}
	}
	if strings.Contains(body, `name="key"`) {
		t.Error("the edit form carries a key")
	}
	if rows := returnRows(body); len(rows) != 1 || !strings.Contains(rows[0], `Left to return</dt><dd class="tabular-nums font-semibold">5&nbsp;`) {
		t.Errorf("the line does not count its own units as left: %v", rows)
	}

	t.Run("the return's page leads to it and to the void", func(t *testing.T) {
		page := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, made.ID), nil, root).Body.String()
		if !strings.Contains(page, `<a href="/purchases/1/returns/1/edit" class="btn btn-sm">Edit</a>`) {
			t.Error("the return's page has no Edit button")
		}
		wantConfirmDialog(t, page, confirmDialog{
			id: "confirm-void", trigger: "Void", title: "Void return #0001", says: "recalculated",
			action: "/purchases/1/returns/1/void", confirm: "btn-error",
		})
		if !strings.Contains(page, `<input type="hidden" name="version" value="1">`) {
			t.Error("the dialog does not send the version")
		}
	})
	t.Run("an unknown return is not found", func(t *testing.T) {
		for _, target := range []string{purchaseReturnEditPath(p.ID, 99), purchaseReturnEditPath(99, made.ID), "/purchases/1/returns/01/edit"} {
			if rec := s.do(t, http.MethodGet, target, nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", target, rec.Code)
			}
		}
		if rec := s.do(t, http.MethodPost, purchaseReturnEditPath(p.ID, 99), purchaseReturnEditForm(1, "", [2]string{"1", "1"}), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST to an unknown return = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, path, nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, path, purchaseReturnEditForm(1, "", [2]string{"1", "1"}), ""), "/sign-in")
	})
}

func TestSavingAPurchaseReturnEdit(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	made := s.returnGoods(t, p.ID, "damaged", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	path := purchaseReturnEditPath(p.ID, made.ID)

	t.Run("an edit with no change goes back to the page and writes nothing", func(t *testing.T) {
		actions := s.actionCount(t)
		wantRedirect(t, s.do(t, http.MethodPost, path, purchaseReturnEditForm(made.Version, "damaged", [2]string{"1", "2"}), root), purchaseReturnPath(p.ID, made.ID))
		if s.actionCount(t) != actions {
			t.Error("an edit that changes nothing wrote something")
		}
	})
	t.Run("a post with no quantity above 0 comes back with the message", func(t *testing.T) {
		for _, f := range []url.Values{
			purchaseReturnEditForm(made.Version, "typed", [2]string{"1", "0"}), purchaseReturnEditForm(made.Version, "typed"),
		} {
			rec := s.do(t, http.MethodPost, path, f, root)
			body := rec.Body.String()
			if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, returnNoQuantity) || !strings.Contains(body, ">typed</textarea>") {
				t.Errorf("POST = %d, want 422 with %q in a toast and the note kept: %s", rec.Code, returnNoQuantity, body)
			}
			if !strings.Contains(body, `name="quantity_1" value="0"`) || !strings.Contains(body, `name="version" value="1"`) {
				t.Error("the form does not come back with what was sent and its version")
			}
		}
		if got, err := s.purchaseReturns.Get(t.Context(), made.ID); err != nil || got.Version != made.Version {
			t.Errorf("a refused edit changed the return: %+v, %v", got, err)
		}
	})
	t.Run("a quantity over what is left marks its line", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, path, purchaseReturnEditForm(made.Version, "", [2]string{"1", "9"}), root)
		rows := returnRows(rec.Body.String())
		if rec.Code != http.StatusUnprocessableEntity || len(rows) != 1 || !strings.Contains(rows[0], `value="9"`) ||
			!strings.Contains(plainText(rows[0]), "A quantity is 1 to 5.") || !strings.Contains(rows[0], "input-error") {
			t.Errorf("POST = %d, want 422 with the line marked: %v", rec.Code, rows)
		}
	})
	t.Run("a good edit goes to the return's page and the goods change", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, path, purchaseReturnEditForm(made.Version, "  fewer  ", [2]string{"1", " 3 "}), root), purchaseReturnPath(p.ID, made.ID))
		got, err := s.purchaseReturns.Get(t.Context(), made.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Note != "fewer" || got.Total != 3000 || got.Version != made.Version+1 {
			t.Errorf("stored %+v, want 3 lamps at 10.00 with the note fewer", got)
		}
		if line := s.mustGetPurchase(t, p.ID).Lines[0]; line.Returned != 3 {
			t.Errorf("the purchase line is returned %d, want 3", line.Returned)
		}
		if page := plainText(s.do(t, http.MethodGet, purchaseReturnPath(p.ID, made.ID), nil, root).Body.String()); !strings.Contains(page, "$ 30.00") {
			t.Errorf("the return's page does not show 30.00: %s", page)
		}
	})
	t.Run("a stale save is refused and the form comes back with the current values", func(t *testing.T) {
		actions := s.actionCount(t)
		rec := s.do(t, http.MethodPost, path, purchaseReturnEditForm(made.Version, "old", [2]string{"1", "1"}), root)
		body := s.wantRefusedTo(t, rec, root, path, returnStale)
		if !strings.Contains(body, `name="quantity_1" value="3"`) || !strings.Contains(body, `name="version" value="2"`) ||
			!strings.Contains(body, ">fewer</textarea>") {
			t.Error("the form does not show the return as it is now")
		}
		if s.actionCount(t) != actions {
			t.Error("a stale edit wrote something")
		}
	})
}

func TestAPurchaseReturnEditThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, purchases, _ := s.recostedReturnExample(t)
	made := s.returnGoods(t, purchases[0].ID, "damaged", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	target := purchaseReturnEditPath(purchases[0].ID, made.ID)
	form := purchaseReturnEditForm(made.Version, "damaged", [2]string{"1", "5"})
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, target, form, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Edit return #0001 · Invend", `action="/purchases/1/returns/1/edit"`, `<input type="hidden" name="quantity_1" value="5">`,
		`<input type="hidden" name="version" value="1">`, `<input type="hidden" name="note" value="damaged">`,
		`<li><a href="/purchases/1">Purchase #0001</a></li>`, `<li><a href="/purchases/1/returns/1">Return #0001</a></li>`, "<li>Edit</li>",
		"Saving Return\u00a0#0001 re-costs 1 later sale.", `href="/sales/1" class="link">Sale&nbsp;#0001</a>`,
		`name="cancel" value="1"`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions {
		t.Fatal("asking to confirm wrote something")
	}

	t.Run("cancel shows the form with what was sent", func(t *testing.T) {
		cancel := url.Values{fieldCancel: {"1"}}
		for k, v := range form {
			cancel[k] = v
		}
		rec := s.do(t, http.MethodPost, target, cancel, root)
		if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, `name="quantity_1" value="5"`) ||
			!strings.Contains(body, `name="version" value="1"`) {
			t.Errorf("cancel = %d, want the form with 5 lamps: %s", rec.Code, body)
		}
		if s.actionCount(t) != actions {
			t.Error("cancel wrote something")
		}
	})
	t.Run("confirm saves and goes to the return's page", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(form), root), purchaseReturnPath(purchases[0].ID, made.ID))
		if got, err := s.purchaseReturns.Get(t.Context(), made.ID); err != nil || got.Total != 5000 {
			t.Errorf("stored %+v, %v; want 5 lamps at 10.00", got, err)
		}
	})
}

func TestARaisedPurchaseReturnThatRunsALaterSaleShortNamesItAndTheDate(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 4, "15.00")}})
	now := time.Now()
	s.moveTo(t, p.ID, now.Add(-72*time.Hour))
	s.moveSaleTo(t, sale.ID, now.Add(-48*time.Hour))
	made := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseReturnEditPath(p.ID, made.ID), purchaseReturnEditForm(made.Version, "", [2]string{"1", "2"}), root)
	body := rec.Body.String()
	rows := returnRows(body)
	if rec.Code != http.StatusConflict || len(rows) != 1 {
		t.Fatalf("POST = %d with %d lines, want 409 with 1: %s", rec.Code, len(rows), body)
	}
	want := "Stock would fall to −1 pcs on " + localTime(s.mustGetSale(t, sale.ID).CreatedAt) + "."
	if !strings.Contains(rows[0], `<bdi dir="auto">Desk lamp</bdi>`) || !strings.Contains(rows[0], want) || !strings.Contains(rows[0], `name="quantity_1" value="2"`) {
		t.Errorf("the line does not name its item and the date, or lost what was sent: %s", rows[0])
	}
	if !inErrorToast(body, returnRefused) {
		t.Errorf("the toast does not say %q", returnRefused)
	}
	if got, err := s.purchaseReturns.Get(t.Context(), made.ID); err != nil || got.Version != made.Version || s.actionCount(t) != actions {
		t.Error("a refused edit wrote something")
	}
}

func TestAPurchaseReturnOfAnArchivedItemCannotBeChanged(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00"), line(old, 2, "4.00")}})
	made := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1}, ledger.NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	path := purchaseReturnEditPath(p.ID, made.ID)

	t.Run("the form shows the line but takes no change to it", func(t *testing.T) {
		rows := returnRows(s.do(t, http.MethodGet, path, nil, root).Body.String())
		if len(rows) != 2 || strings.Contains(rows[0], "readonly") || !strings.Contains(rows[1], " readonly") ||
			strings.Contains(rows[1], " disabled") || !strings.Contains(rows[1], `value="1"`) || !strings.Contains(plainText(rows[1]), returnArchived) {
			t.Errorf("the archived line is not shown read-only with its reason: %v", rows)
		}
	})
	t.Run("the other line can change and the archived one stays", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, path, purchaseReturnEditForm(made.Version, "", [2]string{"1", "2"}, [2]string{"2", "1"}), root), purchaseReturnPath(p.ID, made.ID))
		got, err := s.purchaseReturns.Get(t.Context(), made.ID)
		if err != nil || got.Total != 2400 {
			t.Errorf("stored %+v, %v; want 2 lamps and 1 old lamp", got, err)
		}
	})
	t.Run("a change to the archived line is refused and names it", func(t *testing.T) {
		current, err := s.purchaseReturns.Get(t.Context(), made.ID)
		if err != nil {
			t.Fatal(err)
		}
		rec := s.do(t, http.MethodPost, path, purchaseReturnEditForm(current.Version, "", [2]string{"1", "2"}, [2]string{"2", "2"}), root)
		rows := returnRows(rec.Body.String())
		if rec.Code != http.StatusConflict || len(rows) != 2 || !strings.Contains(plainText(rows[1]), returnArchived) ||
			!strings.Contains(rows[1], "input-error") || strings.Contains(rows[0], "input-error") {
			t.Errorf("POST = %d, want 409 with the archived line marked: %v", rec.Code, rows)
		}
	})
}

func TestAVoidedPurchaseReturnCannotBeEdited(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	made := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	other := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	t.Run("the form shows the return's page with a toast", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, purchaseReturnEditPath(p.ID, made.ID), nil, root)
		s.wantRefusedTo(t, rec, root, purchaseReturnPath(p.ID, made.ID), returnVoidedEdit)
	})
	t.Run("a post writes nothing", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, purchaseReturnEditPath(p.ID, made.ID), purchaseReturnEditForm(made.Version+1, "x", [2]string{"1", "1"}), root)
		s.wantRefusedTo(t, rec, root, purchaseReturnPath(p.ID, made.ID), returnVoidedEdit)
		if s.actionCount(t) != actions {
			t.Error("an edit of a voided return wrote something")
		}
	})
	t.Run("a return voided with its purchase shows its page with a toast", func(t *testing.T) {
		s.mustVoidPurchase(t, p.ID, s.mustGetPurchase(t, p.ID).Version)
		if got, err := s.purchaseReturns.Get(t.Context(), other.ID); err != nil || got.VoidedAt.IsZero() {
			t.Fatalf("the purchase's void left the return live: %+v, %v", got, err)
		}
		rec := s.do(t, http.MethodGet, purchaseReturnEditPath(p.ID, other.ID), nil, root)
		s.wantRefusedTo(t, rec, root, purchaseReturnPath(p.ID, other.ID), returnVoidedEdit)
	})
}
