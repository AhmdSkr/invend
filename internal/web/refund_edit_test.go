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

// refundEditForm is a refund's edit form as a browser sends it: the version
// it was read at, the note, and for each pair of a sale line number and a
// quantity its field.
func refundEditForm(version int64, note string, quantities ...[2]string) url.Values {
	f := refundForm("", note, quantities...)
	f.Del(fieldKey)
	f.Set("version", strconv.FormatInt(version, 10))
	return f
}

func TestTheRefundEditFormShowsTheRefundAsItIsNow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	made := s.refund(t, sale.ID, "damaged", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	path := refundEditPath(sale.ID, made.ID)

	rec := s.do(t, http.MethodGet, path, nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Edit refund #0001 · Invend", `action="/sales/1/refunds/1/edit"`, `<input type="hidden" name="version" value="1">`,
		`<li><a href="/sales/1">Sale #0001</a></li>`, `<li><a href="/sales/1/refunds/1">Refund #0001</a></li>`, "<li>Edit</li>",
		`id="quantity_1" name="quantity_1" value="2" min="0" max="5"`, ">damaged</textarea>",
		`href="/sales/1/refunds/1" class="btn btn-ghost w-full">Cancel`, `class="btn btn-primary btn-lg w-full">Save changes`,
		`<h1 class="text-xl font-bold truncate">Edit refund #0001</h1>`, " &middot; Made by " + rootName, `<span class="text-base-content/60">Refund of</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the edit form is missing %q", want)
		}
	}
	if strings.Contains(body, `name="key"`) {
		t.Error("the edit form carries a key")
	}
	if rows := refundRows(body); len(rows) != 1 || !strings.Contains(plainText(rows[0]), "Left to refund5 pcs") {
		t.Errorf("the line does not count its own units as left: %v", rows)
	}

	t.Run("the refund's page leads to it and to the void", func(t *testing.T) {
		page := s.do(t, http.MethodGet, refundPath(sale.ID, made.ID), nil, root).Body.String()
		if !strings.Contains(page, `<a href="/sales/1/refunds/1/edit" class="btn btn-sm">Edit</a>`) {
			t.Error("the refund's page has no Edit button")
		}
		wantConfirmDialog(t, page, confirmDialog{
			id: "confirm-void", trigger: "Void", title: "Void refund #0001", says: "recalculated",
			action: "/sales/1/refunds/1/void", confirm: "btn-error",
		})
		if !strings.Contains(page, `<input type="hidden" name="version" value="1">`) {
			t.Error("the dialog does not send the version")
		}
	})
	t.Run("an unknown refund is not found", func(t *testing.T) {
		for _, target := range []string{refundEditPath(sale.ID, 99), refundEditPath(99, made.ID), "/sales/1/refunds/01/edit"} {
			if rec := s.do(t, http.MethodGet, target, nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", target, rec.Code)
			}
		}
		if rec := s.do(t, http.MethodPost, refundEditPath(sale.ID, 99), refundEditForm(1, "", [2]string{"1", "1"}), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST to an unknown refund = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, path, nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, path, refundEditForm(1, "", [2]string{"1", "1"}), ""), "/sign-in")
	})
}

func TestSavingARefundEdit(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	made := s.refund(t, sale.ID, "damaged", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	path := refundEditPath(sale.ID, made.ID)

	t.Run("an edit with no change goes back to the page and writes nothing", func(t *testing.T) {
		actions := s.actionCount(t)
		wantRedirect(t, s.do(t, http.MethodPost, path, refundEditForm(made.Version, "damaged", [2]string{"1", "2"}), root), refundPath(sale.ID, made.ID))
		if s.actionCount(t) != actions {
			t.Error("an edit that changes nothing wrote something")
		}
	})
	t.Run("a post with no quantity above 0 comes back with the message", func(t *testing.T) {
		for _, f := range []url.Values{
			refundEditForm(made.Version, "typed", [2]string{"1", "0"}), refundEditForm(made.Version, "typed"),
		} {
			rec := s.do(t, http.MethodPost, path, f, root)
			body := rec.Body.String()
			if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, refundNoQuantity) || !strings.Contains(body, ">typed</textarea>") {
				t.Errorf("POST = %d, want 422 with %q in a toast and the note kept: %s", rec.Code, refundNoQuantity, body)
			}
			if !strings.Contains(body, `name="quantity_1" value="0"`) || !strings.Contains(body, `name="version" value="1"`) {
				t.Error("the form does not come back with what was sent and its version")
			}
		}
		if got, err := s.refunds.Get(t.Context(), made.ID); err != nil || got.Version != made.Version {
			t.Errorf("a refused edit changed the refund: %+v, %v", got, err)
		}
	})
	t.Run("a quantity over what is left marks its line", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, path, refundEditForm(made.Version, "", [2]string{"1", "9"}), root)
		rows := refundRows(rec.Body.String())
		if rec.Code != http.StatusUnprocessableEntity || len(rows) != 1 || !strings.Contains(rows[0], `value="9"`) ||
			!strings.Contains(plainText(rows[0]), "A quantity is 1 to 5.") || !strings.Contains(rows[0], "input-error") {
			t.Errorf("POST = %d, want 422 with the line marked: %v", rec.Code, rows)
		}
	})
	t.Run("a good edit goes to the refund's page and the goods change", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, path, refundEditForm(made.Version, "  fewer  ", [2]string{"1", " 3 "}), root), refundPath(sale.ID, made.ID))
		got, err := s.refunds.Get(t.Context(), made.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Note != "fewer" || got.Total != 4500 || got.Version != made.Version+1 {
			t.Errorf("stored %+v, want 3 lamps at 15.00 with the note fewer", got)
		}
		if line := s.mustGetSale(t, sale.ID).Lines[0]; line.Refunded != 3 {
			t.Errorf("the sale line is refunded %d, want 3", line.Refunded)
		}
		if page := plainText(s.do(t, http.MethodGet, refundPath(sale.ID, made.ID), nil, root).Body.String()); !strings.Contains(page, "$ 45.00") {
			t.Errorf("the refund's page does not show 45.00: %s", page)
		}
	})
	t.Run("a stale save is refused and the form comes back with the current values", func(t *testing.T) {
		actions := s.actionCount(t)
		rec := s.do(t, http.MethodPost, path, refundEditForm(made.Version, "old", [2]string{"1", "1"}), root)
		body := s.wantRefusedTo(t, rec, root, path, refundStale)
		if !strings.Contains(body, `name="quantity_1" value="3"`) || !strings.Contains(body, `name="version" value="2"`) ||
			!strings.Contains(body, ">fewer</textarea>") {
			t.Error("the form does not show the refund as it is now")
		}
		if s.actionCount(t) != actions {
			t.Error("a stale edit wrote something")
		}
	})
}

func TestARefundEditThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	made := s.refund(t, sales[1].ID, "damaged", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	// A new refund is dated after every sale, so the last sale is moved after
	// it.
	s.moveSaleTo(t, sales[2].ID, time.Now().Add(time.Hour))
	target := refundEditPath(sales[1].ID, made.ID)
	form := refundEditForm(made.Version, "damaged", [2]string{"1", "2"})
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, target, form, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Edit refund #0001 · Invend", `action="/sales/2/refunds/1/edit"`, `<input type="hidden" name="quantity_1" value="2">`,
		`<input type="hidden" name="version" value="1">`, `<input type="hidden" name="note" value="damaged">`,
		`<li><a href="/sales/2">Sale #0002</a></li>`, `<li><a href="/sales/2/refunds/1">Refund #0001</a></li>`, "<li>Edit</li>",
		"Saving Refund\u00a0#0001 re-costs 1 later sale.", `href="/sales/3" class="link">Sale&nbsp;#0003</a>`,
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
		if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, `name="quantity_1" value="2"`) ||
			!strings.Contains(body, `name="version" value="1"`) {
			t.Errorf("cancel = %d, want the form with 2 lamps: %s", rec.Code, body)
		}
		if s.actionCount(t) != actions {
			t.Error("cancel wrote something")
		}
	})
	t.Run("confirm saves and goes to the refund's page", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(form), root), refundPath(sales[1].ID, made.ID))
		if got, err := s.refunds.Get(t.Context(), made.ID); err != nil || got.Total != 3000 {
			t.Errorf("stored %+v, %v; want 2 lamps at 15.00", got, err)
		}
	})
}

func TestARefundOfAnArchivedItemCannotBeChanged(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, _ := s.soldLamps(t)
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Unit: "pcs"})
	s.stock(t, old, 4)
	two := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00"), saleLine(old, 2, "4.00")}})
	made := s.refund(t, two.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1}, ledger.NewRefundLine{SaleLineNo: 2, Quantity: 1})
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	path := refundEditPath(two.ID, made.ID)

	t.Run("the form shows the line but takes no change to it", func(t *testing.T) {
		rows := refundRows(s.do(t, http.MethodGet, path, nil, root).Body.String())
		if len(rows) != 2 || strings.Contains(rows[0], "readonly") || !strings.Contains(rows[1], " readonly") ||
			strings.Contains(rows[1], " disabled") || !strings.Contains(rows[1], `value="1"`) || !strings.Contains(plainText(rows[1]), refundArchived) {
			t.Errorf("the archived line is not shown read-only with its reason: %v", rows)
		}
	})
	t.Run("the other line can change and the archived one stays", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, path, refundEditForm(made.Version, "", [2]string{"1", "2"}, [2]string{"2", "1"}), root), refundPath(two.ID, made.ID))
		got, err := s.refunds.Get(t.Context(), made.ID)
		if err != nil || got.Total != 3400 {
			t.Errorf("stored %+v, %v; want 2 lamps and 1 old lamp", got, err)
		}
	})
	t.Run("a change to the archived line is refused and names it", func(t *testing.T) {
		current, err := s.refunds.Get(t.Context(), made.ID)
		if err != nil {
			t.Fatal(err)
		}
		rec := s.do(t, http.MethodPost, path, refundEditForm(current.Version, "", [2]string{"1", "2"}, [2]string{"2", "2"}), root)
		rows := refundRows(rec.Body.String())
		if rec.Code != http.StatusConflict || len(rows) != 2 || !strings.Contains(plainText(rows[1]), refundArchived) ||
			!strings.Contains(rows[1], "input-error") || strings.Contains(rows[0], "input-error") {
			t.Errorf("POST = %d, want 409 with the archived line marked: %v", rec.Code, rows)
		}
	})
}

func TestAVoidedRefundCannotBeEdited(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	made := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	other := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	if _, err := s.refunds.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	t.Run("the form shows the refund's page with a toast", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, refundEditPath(sale.ID, made.ID), nil, root)
		s.wantRefusedTo(t, rec, root, refundPath(sale.ID, made.ID), refundVoidedEdit)
	})
	t.Run("a post writes nothing", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, refundEditPath(sale.ID, made.ID), refundEditForm(made.Version+1, "x", [2]string{"1", "1"}), root)
		s.wantRefusedTo(t, rec, root, refundPath(sale.ID, made.ID), refundVoidedEdit)
		if s.actionCount(t) != actions {
			t.Error("an edit of a voided refund wrote something")
		}
	})
	t.Run("a refund voided with its sale shows its page with a toast", func(t *testing.T) {
		s.mustVoidSale(t, sale.ID, s.mustGetSale(t, sale.ID).Version)
		if got, err := s.refunds.Get(t.Context(), other.ID); err != nil || got.VoidedAt.IsZero() {
			t.Fatalf("the sale's void left the refund live: %+v, %v", got, err)
		}
		rec := s.do(t, http.MethodGet, refundEditPath(sale.ID, other.ID), nil, root)
		s.wantRefusedTo(t, rec, root, refundPath(sale.ID, other.ID), refundVoidedEdit)
	})
}
