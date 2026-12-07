package api

import (
	"net/http"
	"slices"
	"testing"
)

func TestRefundVersionsListEveryVersionWithItsAction(t *testing.T) {
	w := newRefunded(t)
	readJSON(t, w.sendJSON(http.MethodPut, refundPath(w.refund.ID), w.secret, editRefundLine(1, 3), `"1"`))

	page := readVersionPage(t, w.fixture, refundPath(w.refund.ID)+"/versions", w.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("versions = %v, want [2 1]", got)
	}
	edited, created := page.Items[0], page.Items[1]
	editedAction, _ := edited["action"].(map[string]any)
	createdAction, _ := created["action"].(map[string]any)
	if editedAction["action"] != "refund.edit" || createdAction["action"] != "refund.create" {
		t.Errorf("actions = %v and %v, want refund.edit and refund.create", edited["action"], created["action"])
	}
	if edited["recost_by"] != nil || created["recost_by"] != nil {
		t.Errorf("recost_by = %v and %v, want null on both", edited["recost_by"], created["recost_by"])
	}
	if edited["total"] != "60.00" || created["total"] != "40.00" {
		t.Errorf("totals = %v and %v, want 60.00 and 40.00", edited["total"], created["total"])
	}
	changes, _ := edited["changes"].(map[string]any)
	lines, _ := changes["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["kind"] != "changed" {
		t.Errorf("changes = %v, want the one line changed", changes)
	}

	one := readJSON(t, w.get(refundPath(w.refund.ID)+"/versions/1", w.secret))
	if one["version"] != 1.0 || one["total"] != "40.00" || one["action"] == nil {
		t.Errorf("version 1 = %v, want it as the list shows it", one)
	}
}

func TestRefundVersionsNameTheSaleVoidBehindThem(t *testing.T) {
	w := newRefunded(t)
	// The sale is at version 2 after the refund, and its void voids the refund.
	voided, err := w.sales.Void(t.Context(), w.actor(), w.sale.ID, 2)
	if err != nil {
		t.Fatal(err)
	}

	page := readVersionPage(t, w.fixture, refundPath(w.refund.ID)+"/versions", w.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("versions = %v, want [2 1]", got)
	}
	made := page.Items[0]
	if made["action"] != nil {
		t.Errorf("action = %v, want null on a version its sale's void made", made["action"])
	}
	by, _ := made["recost_by"].(map[string]any)
	byAction, _ := by["action"].(map[string]any)
	isSaleVoid := by["resource"] == "sales" && by["resource_id"] == float64(w.sale.ID) &&
		by["version"] == float64(voided.Version)
	if !isSaleVoid || byAction["action"] != "sale.void" || byAction["user_id"] != float64(w.root().ID) {
		t.Errorf("recost_by = %v, want the void of sale %d at version %d", made["recost_by"], w.sale.ID, voided.Version)
	}
	if made["voided_at"] == nil {
		t.Errorf("version 2 = %v, want it voided", made)
	}

	one := readJSON(t, w.get(refundPath(w.refund.ID)+"/versions/2", w.secret))
	if one["recost_by"] == nil || one["action"] != nil {
		t.Errorf("version 2 = %v, want it as the list shows it", one)
	}
}

func TestSaleVersionsNameTheRefundBehindThem(t *testing.T) {
	w := newRefunded(t)

	page := readVersionPage(t, w.fixture, salePath(w.sale.ID)+"/versions", w.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("versions = %v, want [2 1]", got)
	}
	made := page.Items[0]
	if made["action"] != nil {
		t.Errorf("action = %v, want null on a version a refund made", made["action"])
	}
	by, _ := made["recost_by"].(map[string]any)
	byAction, _ := by["action"].(map[string]any)
	isRefund := by["resource"] == "refunds" && by["resource_id"] == float64(w.refund.ID) && by["version"] == 1.0
	if !isRefund || byAction["action"] != "refund.create" {
		t.Errorf("recost_by = %v, want the create of refund %d", made["recost_by"], w.refund.ID)
	}
	lines, _ := made["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["refunded"] != 2.0 {
		t.Errorf("lines = %v, want 2 refunded", lines)
	}
}

func TestRefundVersionsNeverShowACost(t *testing.T) {
	w := newRefunded(t)
	readJSON(t, w.sendJSON(http.MethodPut, refundPath(w.refund.ID), w.secret, editRefundLine(1, 3), `"1"`))

	page := readVersionPage(t, w.fixture, refundPath(w.refund.ID)+"/versions", w.secret)
	bodies := []any{readJSON(t, w.get(refundPath(w.refund.ID)+"/versions/1", w.secret))}
	for _, v := range page.Items {
		bodies = append(bodies, v)
	}
	// recost_by says only who changed a version.
	keys := slices.DeleteFunc(costKeys(bodies), func(key string) bool { return key == "recost_by" })
	if got := append(keys, changedCostFields(bodies)...); len(got) != 0 {
		t.Errorf("refund versions carry %v", got)
	}
}
