package api

import (
	"net/http"
	"slices"
	"testing"
)

func TestPurchaseReturnVersionsListEveryVersionWithItsAction(t *testing.T) {
	w := newReturned(t)
	readJSON(t, w.sendJSON(http.MethodPut, purchaseReturnPath(w.ret.ID), w.secret, editReturnLine(1, 3), `"1"`))

	page := readVersionPage(t, w.fixture, purchaseReturnPath(w.ret.ID)+"/versions", w.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("versions = %v, want [2 1]", got)
	}
	edited, created := page.Items[0], page.Items[1]
	editedAction, _ := edited["action"].(map[string]any)
	createdAction, _ := created["action"].(map[string]any)
	if editedAction["action"] != "return.edit" || createdAction["action"] != "return.create" {
		t.Errorf("actions = %v and %v, want return.edit and return.create", edited["action"], created["action"])
	}
	if edited["recost_by"] != nil || created["recost_by"] != nil {
		t.Errorf("recost_by = %v and %v, want null on both", edited["recost_by"], created["recost_by"])
	}
	if edited["total"] != "30.00" || created["total"] != "20.00" {
		t.Errorf("totals = %v and %v, want 30.00 and 20.00", edited["total"], created["total"])
	}
	changes, _ := edited["changes"].(map[string]any)
	lines, _ := changes["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["kind"] != "changed" {
		t.Errorf("changes = %v, want the one line changed", changes)
	}

	one := readJSON(t, w.get(purchaseReturnPath(w.ret.ID)+"/versions/1", w.secret))
	if one["version"] != 1.0 || one["total"] != "20.00" || one["action"] == nil {
		t.Errorf("version 1 = %v, want it as the list shows it", one)
	}
}

func TestPurchaseReturnVersionsNameThePurchaseVoidBehindThem(t *testing.T) {
	w := newReturned(t)
	// The purchase is at version 2 after the return, and its void voids the
	// return.
	voided, err := w.purchases.Void(t.Context(), w.actor(), w.purchase.ID, 2)
	if err != nil {
		t.Fatal(err)
	}

	page := readVersionPage(t, w.fixture, purchaseReturnPath(w.ret.ID)+"/versions", w.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("versions = %v, want [2 1]", got)
	}
	made := page.Items[0]
	if made["action"] != nil {
		t.Errorf("action = %v, want null on a version its purchase's void made", made["action"])
	}
	by, _ := made["recost_by"].(map[string]any)
	byAction, _ := by["action"].(map[string]any)
	isPurchaseVoid := by["resource"] == "purchases" && by["resource_id"] == float64(w.purchase.ID) &&
		by["version"] == float64(voided.Version)
	if !isPurchaseVoid || byAction["action"] != "purchase.void" || byAction["user_id"] != float64(w.root().ID) {
		t.Errorf("recost_by = %v, want the void of purchase %d at version %d", made["recost_by"], w.purchase.ID, voided.Version)
	}
	if made["voided_at"] == nil {
		t.Errorf("version 2 = %v, want it voided", made)
	}

	one := readJSON(t, w.get(purchaseReturnPath(w.ret.ID)+"/versions/2", w.secret))
	if one["recost_by"] == nil || one["action"] != nil {
		t.Errorf("version 2 = %v, want it as the list shows it", one)
	}
}

func TestPurchaseVersionsNameTheReturnBehindThem(t *testing.T) {
	w := newReturned(t)

	page := readVersionPage(t, w.fixture, purchasePath(w.purchase.ID)+"/versions", w.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("versions = %v, want [2 1]", got)
	}
	made := page.Items[0]
	if made["action"] != nil {
		t.Errorf("action = %v, want null on a version a return made", made["action"])
	}
	by, _ := made["recost_by"].(map[string]any)
	byAction, _ := by["action"].(map[string]any)
	isReturn := by["resource"] == "returns" && by["resource_id"] == float64(w.ret.ID) && by["version"] == 1.0
	if !isReturn || byAction["action"] != "return.create" {
		t.Errorf("recost_by = %v, want the create of return %d", made["recost_by"], w.ret.ID)
	}
	lines, _ := made["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["returned"] != 2.0 {
		t.Errorf("lines = %v, want 2 returned", lines)
	}
}

func TestPurchaseReturnVersionsShowNoCostButTheUnitCost(t *testing.T) {
	w := newReturned(t)
	readJSON(t, w.sendJSON(http.MethodPut, purchaseReturnPath(w.ret.ID), w.secret, editReturnLine(1, 3), `"1"`))

	page := readVersionPage(t, w.fixture, purchaseReturnPath(w.ret.ID)+"/versions", w.secret)
	bodies := []any{readJSON(t, w.get(purchaseReturnPath(w.ret.ID)+"/versions/1", w.secret))}
	for _, v := range page.Items {
		bodies = append(bodies, v)
	}
	// recost_by says only who changed a version.
	keys := slices.DeleteFunc(otherCostKeys(bodies), func(key string) bool { return key == "recost_by" })
	if got := append(keys, changedCostFields(bodies)...); len(got) != 0 {
		t.Errorf("return versions carry %v", got)
	}
}
