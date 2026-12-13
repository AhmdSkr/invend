package ledger

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// boughtAt stores a purchase dated at, with one line of quantity of itemID at
// unitCost, as no route can date one, and returns its ID.
func boughtAt(t *testing.T, d *db.DB, at, itemID, quantity, unitCost int64) int64 {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO purchases (version, created_at, updated_at) VALUES (1, ?1, ?1) RETURNING id", at).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO purchase_lines (purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (?, 1, ?, ?, ?, 1, ?, ?)",
		id, itemID, quantity, unitCost, at, at)
	return id
}

// soldLine is a line of a sale stored by soldAt, with the cost it is stored
// with.
type soldLine struct{ itemID, quantity, cost int64 }

// soldAt stores a sale dated at with lines, as no route can date one, and
// returns its ID.
func soldAt(t *testing.T, d *db.DB, at int64, lines ...soldLine) int64 {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO sales (version, created_at, updated_at) VALUES (1, ?1, ?1) RETURNING id", at).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range lines {
		exec(t, d, "INSERT INTO sale_lines (sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at) VALUES (?, ?, ?, ?, 1500, ?, 1, ?, ?)",
			id, i+1, l.itemID, l.quantity, l.cost, at, at)
	}
	return id
}

// refundedAt stores a refund dated at, with one line bringing back quantity
// units of line lineNo of the sale saleID, as no code stores one yet, and
// returns its ID.
func refundedAt(t *testing.T, d *db.DB, at, saleID int64, lineNo int, quantity int64) int64 {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO refunds (sale_id, version, created_at, updated_at) VALUES (?1, 1, ?2, ?2) RETURNING id", saleID, at).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO refund_lines (refund_id, line_no, sale_line_id, item_id, quantity, version, created_at, updated_at) SELECT ?, 1, id, item_id, ?, 1, ?, ? FROM sale_lines WHERE sale_id = ? AND line_no = ?",
		id, quantity, at, at, saleID, lineNo)
	return id
}

// returnedAt stores a purchase return dated at, with one line sending back
// quantity units of line 1 of the purchase purchaseID, as no code stores one
// yet, and returns its ID.
func returnedAt(t *testing.T, d *db.DB, at, purchaseID, quantity int64) int64 {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO purchase_returns (purchase_id, version, created_at, updated_at) VALUES (?1, 1, ?2, ?2) RETURNING id", purchaseID, at).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO purchase_return_lines (purchase_return_id, line_no, purchase_line_id, item_id, quantity, version, created_at, updated_at) SELECT ?, 1, id, item_id, ?, 1, ?, ? FROM purchase_lines WHERE purchase_id = ? AND line_no = 1",
		id, quantity, at, at, purchaseID)
	return id
}

// mustBuy creates a purchase of lines and returns its ID.
func mustBuy(t *testing.T, p *Purchases, lines ...NewLine) int64 {
	t.Helper()
	got, _, err := p.Create(t.Context(), actor, "", NewPurchase{Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	return got.ID
}

// mustSell creates a sale of lines and returns it.
func mustSell(t *testing.T, s *Sales, lines ...NewSaleLine) Sale {
	t.Helper()
	got, _, err := s.Create(t.Context(), actor, "", NewSale{Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// withUnitCost is a copy of rows with the purchase purchaseID's lines at
// unitCost.
func withUnitCost(rows []timelineRow, purchaseID, unitCost int64) []timelineRow {
	out := slices.Clone(rows)
	for i, r := range out {
		if r.Kind == kindPurchase && r.DocumentID == purchaseID {
			out[i].UnitCost = unitCost
		}
	}
	return out
}

// withoutDocument is a copy of rows with no line of the document of kind and
// id.
func withoutDocument(rows []timelineRow, kind string, id int64) []timelineRow {
	return slices.DeleteFunc(slices.Clone(rows), func(r timelineRow) bool { return r.Kind == kind && r.DocumentID == id })
}

// mustPlan loads the item's timeline, changes it with change and plans it.
func mustPlan(t *testing.T, d *db.DB, itemID int64, change func([]timelineRow) []timelineRow) cascadePlan {
	t.Helper()
	rows, err := loadTimeline(t.Context(), d, itemID)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planCascade(itemID, change(rows))
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// applyAs writes plans for one action on the purchase purchaseID.
// purchase.create stands in for the edit no route records yet.
func applyAs(t *testing.T, d *db.DB, purchaseID int64, plans ...cascadePlan) {
	t.Helper()
	err := db.InTx(t.Context(), d, func(tx *sql.Tx) error {
		rec, err := audit.Record(t.Context(), tx, actor, audit.Action{Name: "purchase.create", Resource: resource, ResourceID: purchaseID})
		if err != nil {
			return err
		}
		return applyCascade(t.Context(), tx, cascadeAction{Rec: rec, Now: 99}, plans)
	})
	if err != nil {
		t.Fatalf("applyCascade = %v", err)
	}
}

// storedLine is a sale line as stored now.
type storedLine struct {
	cost    int64
	cause   string
	version int64
}

func saleLine(t *testing.T, d *db.DB, saleID int64, lineNo int) storedLine {
	t.Helper()
	var l storedLine
	var cause sql.NullString
	err := d.QueryRowContext(t.Context(), "SELECT line_cost, cause, version FROM sale_lines WHERE sale_id = ? AND line_no = ?", saleID, lineNo).
		Scan(&l.cost, &cause, &l.version)
	if err != nil {
		t.Fatal(err)
	}
	l.cause = cause.String
	return l
}

// keptCosts are the costs of the sale's kept line rows, in line and version
// order.
func keptCosts(t *testing.T, d *db.DB, saleID int64) []int64 {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "SELECT line_cost FROM sale_lines_history WHERE sale_id = ? AND version = 1 ORDER BY line_no", saleID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	costs := []int64{}
	for rows.Next() {
		var c int64
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		costs = append(costs, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM sale_lines_history WHERE sale_id = ?", saleID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != len(costs) {
		t.Errorf("sale %d keeps %d rows, %d of them at version 1", saleID, n, len(costs))
	}
	return costs
}

// effect is an effect as recorded.
type effect struct {
	name, resource      string
	resourceID, version int64
}

func effects(t *testing.T, d *db.DB) []effect {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "SELECT effect, resource, resource_id, version FROM system_audit ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []effect{}
	for rows.Next() {
		var e effect
		if err := rows.Scan(&e.name, &e.resource, &e.resourceID, &e.version); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLoadTimelineOrdersByKindAtOneTimeAndSkipsRemovedLines(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	// The sale is stored first, so it has the lower ID, at the same time as
	// the purchase.
	saleID := soldAt(t, d, 50, soldLine{itemID: 1, quantity: 2, cost: 2000}, soldLine{itemID: 2, quantity: 1, cost: 300})
	purchaseID := boughtAt(t, d, 50, 1, 5, 1000)
	earlier := boughtAt(t, d, 10, 1, 1, 700)
	removed := boughtAt(t, d, 20, 1, 9, 900)
	exec(t, d, "UPDATE purchase_lines SET removed_at = 30, cause = 'edit', version = 2, updated_at = 30 WHERE purchase_id = ?", removed)

	got, err := loadTimeline(t.Context(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []timelineRow{
		{Kind: kindPurchase, DocumentID: earlier, LineNo: 1, At: 10, Quantity: 1, UnitCost: 700},
		{Kind: kindPurchase, DocumentID: purchaseID, LineNo: 1, At: 50, Quantity: 5, UnitCost: 1000},
		{Kind: kindSale, DocumentID: saleID, LineNo: 1, At: 50, Quantity: 2, LineCost: 2000},
	}
	if !slices.Equal(got, want) {
		t.Errorf("timeline = %+v, want %+v", got, want)
	}

	none, err := loadTimeline(t.Context(), d, 3)
	if err != nil || none == nil || len(none) != 0 {
		t.Errorf("timeline of an item with no lines = %v, %v; want an empty one", none, err)
	}
}

func TestLoadTimelineReadsRefundsAndReturns(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	// Partly returned, with a voided return besides that counts for nothing.
	partly := boughtAt(t, d, 10, 1, 5, 100)
	returnedAt(t, d, 60, partly, 2)
	voided := returnedAt(t, d, 70, partly, 1)
	exec(t, d, "UPDATE purchase_return_lines SET removed_at = 70, cause = 'void', version = 2, updated_at = 70 WHERE purchase_return_id = ?", voided)
	exec(t, d, "UPDATE purchase_returns SET voided_at = 70, version = 2, updated_at = 70 WHERE id = ?", voided)
	// Fully returned by two returns: left out.
	fully := boughtAt(t, d, 10, 1, 4, 200)
	returnedAt(t, d, 60, fully, 3)
	returnedAt(t, d, 65, fully, 1)
	// Returned in full by a return whose line was removed: whole.
	whole := boughtAt(t, d, 20, 1, 2, 300)
	removed := returnedAt(t, d, 60, whole, 2)
	exec(t, d, "UPDATE purchase_return_lines SET removed_at = 61, cause = 'edit', version = 2, updated_at = 61 WHERE purchase_return_id = ?", removed)
	// A refund of the first sale at the moment of both sales comes after them.
	s1 := soldAt(t, d, 30, soldLine{itemID: 1, quantity: 3, cost: 300})
	s2 := soldAt(t, d, 30, soldLine{itemID: 1, quantity: 1, cost: 100})
	refund := refundedAt(t, d, 30, s1, 1, 1)
	// A voided refund is left out.
	voidedRefund := refundedAt(t, d, 40, s2, 1, 1)
	exec(t, d, "UPDATE refund_lines SET removed_at = 40, cause = 'void', version = 2, updated_at = 40 WHERE refund_id = ?", voidedRefund)
	exec(t, d, "UPDATE refunds SET voided_at = 40, version = 2, updated_at = 40 WHERE id = ?", voidedRefund)

	got, err := loadTimeline(t.Context(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []timelineRow{
		{Kind: kindPurchase, DocumentID: partly, LineNo: 1, At: 10, Quantity: 3, UnitCost: 100},
		{Kind: kindPurchase, DocumentID: whole, LineNo: 1, At: 20, Quantity: 2, UnitCost: 300},
		{Kind: kindSale, DocumentID: s1, LineNo: 1, At: 30, Quantity: 3, LineCost: 300},
		{Kind: kindSale, DocumentID: s2, LineNo: 1, At: 30, Quantity: 1, LineCost: 100},
		{Kind: kindRefund, DocumentID: refund, LineNo: 1, At: 30, Quantity: 1, TargetDocumentID: s1, TargetLineNo: 1},
	}
	if !slices.Equal(got, want) {
		t.Errorf("timeline = %+v, want %+v", got, want)
	}
}

func TestCascadeRecostsTheLaterSalesOfTheWorkedExample(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 3, "10.00"))
	p2 := mustBuy(t, p, buy(1, 4, "11.00"))
	sales := []Sale{mustSell(t, s, sell(1, 2, "15.00")), mustSell(t, s, sell(1, 3, "15.00")), mustSell(t, s, sell(1, 2, "15.00"))}

	plan := mustPlan(t, d, 1, func(rows []timelineRow) []timelineRow { return withUnitCost(rows, p2, 1200) })
	want := cascadePlan{
		ItemID: 1,
		Recosts: []recost{
			{Kind: kindSale, DocumentID: sales[0].ID, LineNo: 1, Old: 2114, New: 2229},
			{Kind: kindSale, DocumentID: sales[1].ID, LineNo: 1, Old: 3172, New: 3343},
			{Kind: kindSale, DocumentID: sales[2].ID, LineNo: 1, Old: 2114, New: 2228},
		},
		After: costing.Stock{},
	}
	if !reflect.DeepEqual(plan, want) {
		t.Fatalf("plan = %+v, want %+v", plan, want)
	}

	applyAs(t, d, p2, plan)
	for i, sale := range sales {
		r := want.Recosts[i]
		if got := saleLine(t, d, sale.ID, 1); got != (storedLine{cost: r.New, cause: "recost", version: 2}) {
			t.Errorf("sale %d line = %+v, want %d by a recost at version 2", sale.ID, got, r.New)
		}
		got, err := loadSale(t.Context(), d, sale.ID)
		if err != nil || got.Version != 2 {
			t.Errorf("sale %d version = %d, %v; want 2", sale.ID, got.Version, err)
		}
		if kept := keptCosts(t, d, sale.ID); !slices.Equal(kept, []int64{r.Old}) {
			t.Errorf("sale %d keeps costs %v, want [%d]", sale.ID, kept, r.Old)
		}
	}
	wantEffects := []effect{}
	for _, sale := range sales {
		wantEffects = append(wantEffects, effect{name: "cost.recosted", resource: "sales", resourceID: sale.ID, version: 2})
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{}) {
		t.Errorf("stock = %+v, want none", got)
	}
}

func TestCascadeGivesASaleOfTwoRecostedItemsOneVersion(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	pa := mustBuy(t, p, buy(1, 2, "10.00"))
	pb := mustBuy(t, p, buy(2, 2, "5.00"))
	sale := mustSell(t, s, sell(1, 1, "15.00"), sell(2, 1, "15.00"))

	planA := mustPlan(t, d, 1, func(rows []timelineRow) []timelineRow { return withUnitCost(rows, pa, 1100) })
	planB := mustPlan(t, d, 2, func(rows []timelineRow) []timelineRow { return withUnitCost(rows, pb, 600) })
	applyAs(t, d, pa, planA, planB)

	for lineNo, cost := range map[int]int64{1: 1100, 2: 600} {
		if got := saleLine(t, d, sale.ID, lineNo); got != (storedLine{cost: cost, cause: "recost", version: 2}) {
			t.Errorf("line %d = %+v, want %d by a recost at version 2", lineNo, got, cost)
		}
	}
	if kept := keptCosts(t, d, sale.ID); !slices.Equal(kept, []int64{1000, 500}) {
		t.Errorf("kept costs = %v, want [1000 500]", kept)
	}
	want := []effect{{name: "cost.recosted", resource: "sales", resourceID: sale.ID, version: 2}}
	if got := effects(t, d); !slices.Equal(got, want) {
		t.Errorf("effects = %+v, want %+v", got, want)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 1, Value: 1100}) {
		t.Errorf("stock of item 1 = %+v, want 1 worth 1100", got)
	}
	if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 1, Value: 600}) {
		t.Errorf("stock of item 2 = %+v, want 1 worth 600", got)
	}
}

func TestCascadeLeavesASaleWhoseCostStaysAlone(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	boughtAt(t, d, 10, 1, 3, 1000)
	before := soldAt(t, d, 20, soldLine{itemID: 1, quantity: 3, cost: 3000})
	p2 := boughtAt(t, d, 30, 1, 4, 1100)
	after := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 4, cost: 4400})

	plan := mustPlan(t, d, 1, func(rows []timelineRow) []timelineRow { return withUnitCost(rows, p2, 1200) })
	applyAs(t, d, p2, plan)

	if got := saleLine(t, d, before, 1); got != (storedLine{cost: 3000, version: 1}) {
		t.Errorf("earlier sale's line = %+v, want 3000 at version 1, unchanged", got)
	}
	if kept := keptCosts(t, d, before); len(kept) != 0 {
		t.Errorf("earlier sale keeps %v, want nothing", kept)
	}
	if got := saleLine(t, d, after, 1); got != (storedLine{cost: 4800, cause: "recost", version: 2}) {
		t.Errorf("later sale's line = %+v, want 4800 by a recost at version 2", got)
	}
	want := []effect{{name: "cost.recosted", resource: "sales", resourceID: after, version: 2}}
	if got := effects(t, d); !slices.Equal(got, want) {
		t.Errorf("effects = %+v, want %+v", got, want)
	}
}

func TestPlanCascadeNamesTheSaleThatRunsShort(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 3, "10.00"))
	p2 := mustBuy(t, p, buy(1, 4, "11.00"))
	mustSell(t, s, sell(1, 2, "15.00"))
	second := mustSell(t, s, sell(1, 3, "15.00"))
	mustSell(t, s, sell(1, 2, "15.00"))
	before := saleWrites(t, d)

	rows, err := loadTimeline(t.Context(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = planCascade(1, withoutDocument(rows, kindPurchase, p2))
	se, ok := errors.AsType[*ShortfallError](err)
	if !ok || !errors.Is(err, ErrNotEnoughStock) {
		t.Fatalf("planCascade = %v, want a *ShortfallError", err)
	}
	want := ShortfallError{ItemID: 1, At: second.CreatedAt, Stock: -2, DocumentKind: kindSale, DocumentID: second.ID, LineNo: 1}
	if *se != want {
		t.Errorf("shortfall = %+v, want %+v", *se, want)
	}
	if got := saleWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
}

func TestPlanCascadeNamesTheRowThatPassesALimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		rows  []timelineRow
		limit string
		cause error
		at    int
	}{
		{
			name: "a purchase past the quantity limit",
			rows: []timelineRow{
				{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 1, Quantity: 5, UnitCost: 1},
				{Kind: kindSale, DocumentID: 1, LineNo: 1, At: 2, Quantity: 5},
				{Kind: kindPurchase, DocumentID: 2, LineNo: 1, At: 3, Quantity: costing.MaxQuantity},
				{Kind: kindPurchase, DocumentID: 3, LineNo: 2, At: 4, Quantity: 1},
			},
			limit: LimitQuantity, cause: costing.ErrQuantityLimit, at: 3,
		},
		{
			name: "a purchase past the value limit",
			rows: func() []timelineRow {
				rows := []timelineRow{}
				for i := range int64(9008) {
					rows = append(rows, timelineRow{Kind: kindPurchase, DocumentID: i + 1, LineNo: 1, At: i, Quantity: 1, UnitCost: costing.MaxUnitCost})
				}
				return rows
			}(),
			limit: LimitValue, cause: costing.ErrValueLimit, at: 9007,
		},
		{
			name: "a refund past the quantity limit",
			rows: []timelineRow{
				{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 1, Quantity: 1, UnitCost: 1},
				{Kind: kindSale, DocumentID: 1, LineNo: 1, At: 2, Quantity: 1},
				{Kind: kindPurchase, DocumentID: 2, LineNo: 1, At: 3, Quantity: costing.MaxQuantity},
				{Kind: kindRefund, DocumentID: 1, LineNo: 1, At: 4, Quantity: 1, TargetDocumentID: 1, TargetLineNo: 1},
			},
			limit: LimitQuantity, cause: costing.ErrQuantityLimit, at: 3,
		},
		{
			name: "a stocktake gain at the average whose cost does not fit in a number",
			rows: []timelineRow{
				{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 1, Quantity: 1, UnitCost: 1_000_000_000_000},
				{Kind: kindStocktake, DocumentID: 1, LineNo: 1, At: 2, Quantity: 99_999_000, Up: true},
			},
			limit: LimitValue, cause: costing.ErrValueLimit, at: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := planCascade(7, tt.rows)
			le, ok := errors.AsType[*TimelineLimitError](err)
			if !ok || !errors.Is(err, ErrStockLimit) || !errors.Is(err, tt.cause) {
				t.Fatalf("planCascade = %v, want a *TimelineLimitError", err)
			}
			r := tt.rows[tt.at]
			isRow := le.DocumentKind == r.Kind && le.DocumentID == r.DocumentID && le.LineNo == r.LineNo && le.At.Equal(time.UnixMilli(r.At))
			if le.ItemID != 7 || le.Limit != tt.limit || !isRow {
				t.Errorf("limit error = %+v, want item 7, %s, at row %d %+v", le, tt.limit, tt.at, r)
			}
		})
	}
}

func TestPlanCascadeLeavesTheCallersRowsAlone(t *testing.T) {
	t.Parallel()
	rows := []timelineRow{
		{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 1, Quantity: 3, UnitCost: 1000},
		{Kind: kindSale, DocumentID: 1, LineNo: 1, At: 2, Quantity: 2, LineCost: 1},
	}
	want := slices.Clone(rows)
	plan, err := planCascade(1, rows)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rows, want) {
		t.Errorf("rows = %+v after planning, want %+v", rows, want)
	}
	if len(plan.Recosts) != 1 || plan.Recosts[0].New != 2000 {
		t.Errorf("plan = %+v, want the sale re-costed to 2000", plan)
	}
}

func TestPlanCascadeCountsAPurchaseLessItsReturns(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	p1 := boughtAt(t, d, 1, 1, 5, 10)
	boughtAt(t, d, 2, 1, 5, 2)
	// 10 on hand worth 60: 5 cost 5 x 60 / 10 = 30.
	sale := soldAt(t, d, 3, soldLine{itemID: 1, quantity: 5, cost: 30})
	same := func(rows []timelineRow) []timelineRow { return rows }

	plan := mustPlan(t, d, 1, same)
	want := cascadePlan{ItemID: 1, Recosts: []recost{}, After: costing.Stock{Quantity: 5, Value: 30}}
	if !reflect.DeepEqual(plan, want) {
		t.Fatalf("plan without the return = %+v, want %+v", plan, want)
	}

	// All of the first purchase sent back, long after the sale: only the
	// second is left, 5 worth 10, all of which the sale takes.
	returnedAt(t, d, 10, p1, 5)
	plan = mustPlan(t, d, 1, same)
	want = cascadePlan{ItemID: 1, Recosts: []recost{{Kind: kindSale, DocumentID: sale, LineNo: 1, Old: 30, New: 10}}, After: costing.Stock{}}
	if !reflect.DeepEqual(plan, want) {
		t.Errorf("plan with the return = %+v, want %+v", plan, want)
	}
}

func TestPlanCascadeNamesTheSaleAReturnLeavesShort(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	p1 := boughtAt(t, d, 1, 1, 5, 10)
	sale := soldAt(t, d, 1, soldLine{itemID: 1, quantity: 5, cost: 50})
	boughtAt(t, d, 2, 1, 5, 2)
	returnedAt(t, d, 10, p1, 5)

	rows, err := loadTimeline(t.Context(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = planCascade(1, rows)
	se, ok := errors.AsType[*ShortfallError](err)
	if !ok || !errors.Is(err, ErrNotEnoughStock) {
		t.Fatalf("planCascade = %v, want a *ShortfallError", err)
	}
	want := ShortfallError{ItemID: 1, At: time.UnixMilli(1), Stock: -5, DocumentKind: kindSale, DocumentID: sale, LineNo: 1}
	if *se != want {
		t.Errorf("shortfall = %+v, want %+v", *se, want)
	}
}

func TestPlanCascadeCostsARefundFromItsSale(t *testing.T) {
	t.Parallel()
	// The worked example: 3 at 10.00 and 4 at 11.00 are 7 worth 7400. The
	// sales take 2 for round(2 x 7400 / 7) = 2114, leaving 5 worth 5286; 3
	// for round(3 x 5286 / 5) = 3172, leaving 2 worth 2114; and the last 2
	// for 2114. Refunds of the second sale are shared out of its 3172.
	type refund struct{ at, quantity int64 }
	tests := []struct {
		name    string
		refunds []refund
		third   int64
		after   costing.Stock
	}{
		{
			// round(1 x 3172 / 3) = 1057.
			name:    "one unit refunded after the last sale",
			refunds: []refund{{at: 60, quantity: 1}},
			third:   2114, after: costing.Stock{Quantity: 1, Value: 1057},
		},
		{
			// 1057, then round(3 x 3172 / 3) - 1057 = 2115: 3172 in all.
			name:    "the rest refunded by a second refund",
			refunds: []refund{{at: 60, quantity: 1}, {at: 70, quantity: 2}},
			third:   2114, after: costing.Stock{Quantity: 3, Value: 3172},
		},
		{
			// round(1 x 3172 / 3) = 1057 makes 3 worth 3171 before the
			// third sale, which takes 2 for round(2 x 3171 / 3) = 2114, as
			// stored, leaving 1 worth 1057.
			name:    "one unit refunded before the last sale",
			refunds: []refund{{at: 45, quantity: 1}},
			third:   2114, after: costing.Stock{Quantity: 1, Value: 1057},
		},
		{
			// round(2 x 3172 / 3) = 2115 makes 4 worth 4229 before the
			// third sale, which takes 2 for round(2 x 4229 / 4) = 2115,
			// leaving 2 worth 2114.
			name:    "two units refunded before the last sale",
			refunds: []refund{{at: 45, quantity: 2}},
			third:   2115, after: costing.Stock{Quantity: 2, Value: 2114},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _ := openStore(t)
			boughtAt(t, d, 10, 1, 3, 1000)
			boughtAt(t, d, 20, 1, 4, 1100)
			soldAt(t, d, 30, soldLine{itemID: 1, quantity: 2, cost: 2114})
			second := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 3, cost: 3172})
			third := soldAt(t, d, 50, soldLine{itemID: 1, quantity: 2, cost: 2114})
			for _, r := range tt.refunds {
				refundedAt(t, d, r.at, second, 1, r.quantity)
			}

			plan := mustPlan(t, d, 1, func(rows []timelineRow) []timelineRow { return rows })
			want := cascadePlan{ItemID: 1, Recosts: []recost{}, After: tt.after}
			if tt.third != 2114 {
				want.Recosts = []recost{{Kind: kindSale, DocumentID: third, LineNo: 1, Old: 2114, New: tt.third}}
			}
			if !reflect.DeepEqual(plan, want) {
				t.Errorf("plan = %+v, want %+v", plan, want)
			}
		})
	}
}

func TestPlanCascadeRefusesARefundOfNoEarlierSale(t *testing.T) {
	t.Parallel()
	purchase := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 1, Quantity: 3, UnitCost: 1000}
	sale := timelineRow{Kind: kindSale, DocumentID: 1, LineNo: 1, At: 3, Quantity: 2, LineCost: 2000}
	refund := timelineRow{Kind: kindRefund, DocumentID: 1, LineNo: 1, At: 2, Quantity: 1, TargetDocumentID: 1, TargetLineNo: 1}
	tests := []struct {
		name string
		rows []timelineRow
	}{
		{name: "a refund before its sale", rows: []timelineRow{purchase, refund, sale}},
		{name: "a refund of a sale not in the timeline", rows: []timelineRow{purchase, refund}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := planCascade(1, tt.rows)
			_, isShort := errors.AsType[*ShortfallError](err)
			_, isLimit := errors.AsType[*TimelineLimitError](err)
			if err == nil || isShort || isLimit {
				t.Errorf("planCascade = %v, want a plain error", err)
			}
			if plan.Recosts == nil || len(plan.Recosts) != 0 {
				t.Errorf("plan = %+v, want no recosts", plan)
			}
		})
	}
}

// wastedAt stores a waste dated at, with one line of quantity units of itemID
// stored at cost, as no code stores one yet, and returns its ID.
func wastedAt(t *testing.T, d *db.DB, at, itemID, quantity, cost int64) int64 {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO wastes (note, version, created_at, updated_at) VALUES ('spoiled', 1, ?1, ?1) RETURNING id", at).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO waste_lines (waste_id, line_no, item_id, quantity, line_cost, version, created_at, updated_at) VALUES (?, 1, ?, ?, ?, 1, ?, ?)",
		id, itemID, quantity, cost, at, at)
	return id
}

// countedAt stores a stocktake dated at, with one line of itemID that expected
// and counted units, a unit cost (nil for none) and a stored cost, as no code
// stores one yet, and returns its ID.
func countedAt(t *testing.T, d *db.DB, at, itemID, expected, counted int64, unitCost any, cost int64) int64 {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO stocktakes (note, version, created_at, updated_at) VALUES ('counted', 1, ?1, ?1) RETURNING id", at).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO stocktake_lines (stocktake_id, line_no, item_id, expected, counted, unit_cost, line_cost, version, created_at, updated_at) VALUES (?, 1, ?, ?, ?, ?, ?, 1, ?, ?)",
		id, itemID, expected, counted, unitCost, cost, at, at)
	return id
}

// otherLine is the stored cost, cause and version of line 1 of a waste or a
// stocktake.
func otherLine(t *testing.T, d *db.DB, table, column string, id int64) storedLine {
	t.Helper()
	var l storedLine
	var cause sql.NullString
	err := d.QueryRowContext(t.Context(), "SELECT line_cost, cause, version FROM "+table+" WHERE "+column+" = ? AND line_no = 1", id).
		Scan(&l.cost, &cause, &l.version)
	if err != nil {
		t.Fatal(err)
	}
	l.cause = cause.String
	return l
}

func TestPlanCascadeCostsWasteAndStocktakeLines(t *testing.T) {
	t.Parallel()
	// A stocktake counts 10 at a typed 5 each (50), waste takes 2 at 5 (10),
	// and a second stocktake expects 8 and counts 9, valued at the average,
	// 5. The item ends with 9 worth 45.
	type stored struct{ typed, waste, uncosted int64 }
	tests := []struct {
		name   string
		stored stored
		want   []recost
	}{
		{name: "costs as stored", stored: stored{typed: 50, waste: 10, uncosted: 5}, want: []recost{}},
		{
			name:   "costs not yet worked out",
			stored: stored{typed: 50, waste: 0, uncosted: 0},
			want: []recost{
				{Kind: kindWaste, DocumentID: 1, LineNo: 1, Old: 0, New: 10},
				{Kind: kindStocktake, DocumentID: 2, LineNo: 1, Old: 0, New: 5},
			},
		},
		{name: "a typed cost is never re-costed", stored: stored{typed: 7, waste: 10, uncosted: 5}, want: []recost{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _ := openStore(t)
			countedAt(t, d, 10, 1, 0, 10, 5, tt.stored.typed)
			wastedAt(t, d, 20, 1, 2, tt.stored.waste)
			countedAt(t, d, 30, 1, 8, 9, nil, tt.stored.uncosted)
			// The first stocktake has ID 1 and the waste 1; the second
			// stocktake is 2.
			plan := mustPlan(t, d, 1, func(rows []timelineRow) []timelineRow { return rows })
			want := cascadePlan{ItemID: 1, Recosts: tt.want, After: costing.Stock{Quantity: 9, Value: 45}}
			if !reflect.DeepEqual(plan, want) {
				t.Errorf("plan = %+v, want %+v", plan, want)
			}
		})
	}
}

func TestEditRecostsALaterWasteAndUncostedStocktakeButNotATypedOne(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	id := mustBuy(t, p, buy(1, 10, "5.00"))
	at := time.Now().Add(time.Hour).UnixMilli()
	// 10 worth 5000; waste of 2 costs 1000, leaving 8 worth 4000; 1 found at
	// the average costs 500; 1 found at a typed 700 costs 700.
	waste := wastedAt(t, d, at, 1, 2, 1000)
	uncosted := countedAt(t, d, at+1, 1, 8, 9, nil, 500)
	typed := countedAt(t, d, at+2, 1, 9, 10, 700, 700)

	if _, err := p.Edit(t.Context(), actor, id, edit(1, buy(1, 10, "6.00"))); err != nil {
		t.Fatalf("Edit = %v", err)
	}

	// The waste now costs 2 x 6000 / 10 = 1200, leaving 8 worth 4800; the
	// uncosted line takes 1 in at 4800 / 8 = 600.
	if got, want := otherLine(t, d, "waste_lines", "waste_id", waste), (storedLine{cost: 1200, cause: "recost", version: 2}); got != want {
		t.Errorf("waste line = %+v, want %+v", got, want)
	}
	if got, want := otherLine(t, d, "stocktake_lines", "stocktake_id", uncosted), (storedLine{cost: 600, cause: "recost", version: 2}); got != want {
		t.Errorf("uncosted stocktake line = %+v, want %+v", got, want)
	}
	if got, want := otherLine(t, d, "stocktake_lines", "stocktake_id", typed), (storedLine{cost: 700, version: 1}); got != want {
		t.Errorf("typed stocktake line = %+v, want %+v untouched", got, want)
	}
	wantEffects := []effect{
		{name: "cost.recosted", resource: "waste", resourceID: waste, version: 2},
		{name: "cost.recosted", resource: "stocktakes", resourceID: uncosted, version: 2},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
	if got, want := stockOf(t, d, 1), (costing.Stock{Quantity: 10, Value: 6100}); got != want {
		t.Errorf("stock = %+v, want %+v", got, want)
	}
}

func TestPlanCascadeNamesTheWasteOrStocktakeAnEarlierRemovalLeavesShort(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// add stores the row that runs short and returns its document ID.
		add  func(t *testing.T, d *db.DB) int64
		kind string
		want int64
	}{
		{
			name: "waste",
			add:  func(t *testing.T, d *db.DB) int64 { return wastedAt(t, d, 3, 1, 8, 80) },
			kind: kindWaste,
			want: -3,
		},
		{
			name: "a stocktake that found less",
			add:  func(t *testing.T, d *db.DB) int64 { return countedAt(t, d, 3, 1, 10, 2, nil, 80) },
			kind: kindStocktake,
			want: -3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _ := openStore(t)
			p1 := boughtAt(t, d, 1, 1, 5, 10)
			boughtAt(t, d, 2, 1, 5, 10)
			doc := tt.add(t, d)

			rows, err := loadTimeline(t.Context(), d, 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := planCascade(1, rows); err != nil {
				t.Fatalf("planCascade before the removal = %v", err)
			}
			_, err = planCascade(1, withoutDocument(rows, kindPurchase, p1))
			se, ok := errors.AsType[*ShortfallError](err)
			if !ok || !errors.Is(err, ErrNotEnoughStock) {
				t.Fatalf("planCascade = %v, want a *ShortfallError", err)
			}
			want := ShortfallError{ItemID: 1, At: time.UnixMilli(3), Stock: tt.want, DocumentKind: tt.kind, DocumentID: doc, LineNo: 1}
			if *se != want {
				t.Errorf("shortfall = %+v, want %+v", *se, want)
			}
		})
	}
}

func TestPlanCascadeRefusesAnUncostedStocktakeLineWithNoStockBeforeIt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// change drops what comes before the stocktake line.
		change func(rows []timelineRow, purchase int64) []timelineRow
	}{
		{name: "nothing was ever bought", change: func(rows []timelineRow, purchase int64) []timelineRow {
			return withoutDocument(rows, kindPurchase, purchase)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _ := openStore(t)
			purchase := boughtAt(t, d, 1, 1, 5, 10)
			doc := countedAt(t, d, 2, 1, 5, 6, nil, 10)
			rows, err := loadTimeline(t.Context(), d, 1)
			if err != nil {
				t.Fatal(err)
			}

			_, err = planCascade(1, tt.change(rows, purchase))
			ne, ok := errors.AsType[*NoAverageError](err)
			if !ok || !errors.Is(err, costing.ErrNoAverage) {
				t.Fatalf("planCascade = %v, want a *NoAverageError", err)
			}
			want := NoAverageError{ItemID: 1, At: time.UnixMilli(2), DocumentID: doc, LineNo: 1}
			if *ne != want {
				t.Errorf("error = %+v, want %+v", *ne, want)
			}
		})
	}
}

func TestCostingRowsMapsStocktakeAndWasteRows(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		row  timelineRow
		want costing.Row
	}{
		{
			name: "a stocktake that found more, with a unit cost",
			row:  timelineRow{Kind: kindStocktake, Quantity: 3, UnitCost: 40, Up: true, Typed: true},
			want: costing.Row{Incoming: true, Quantity: 3, UnitCost: 40},
		},
		{
			name: "a stocktake that found more, with none",
			row:  timelineRow{Kind: kindStocktake, Quantity: 3, Up: true},
			want: costing.Row{AtAverage: true, Quantity: 3},
		},
		{
			name: "a stocktake that found less",
			row:  timelineRow{Kind: kindStocktake, Quantity: 3},
			want: costing.Row{Quantity: 3},
		},
		{
			name: "waste",
			row:  timelineRow{Kind: kindWaste, Quantity: 2, LineCost: 9},
			want: costing.Row{Quantity: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := costingRows(1, []timelineRow{tt.row})
			if err != nil {
				t.Fatal(err)
			}
			if want := []costing.Row{tt.want}; !reflect.DeepEqual(got, want) {
				t.Errorf("costingRows = %+v, want %+v", got, want)
			}
		})
	}
	t.Run("an unknown kind", func(t *testing.T) {
		if _, err := costingRows(1, []timelineRow{{Kind: "other", Quantity: 1}}); err == nil {
			t.Error("costingRows = nil, want an error")
		}
	})
}
