package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/void_purchase.sql
	voidPurchaseSQL string
	//go:embed queries/void_purchase_line.sql
	voidPurchaseLineSQL string
	//go:embed queries/purchase_live_returns.sql
	purchaseLiveReturnsSQL string
)

// The effects a purchase's void or restore records on each return it voids
// or restores with it, with the version of the return it made.
const (
	returnVoidedEffect   = "return.voided"
	returnRestoredEffect = "return.restored"
)

// Void voids the purchase id, removing every live line of it, and re-costs
// every later sale of each item those lines hold, all in one transaction: a
// refusal writes nothing.
//
// It is refused in this order: ErrNoPurchase; ErrStale when version is not
// the purchase's current version; ErrVoided when it is voided already; then
// each live line of an archived item, with an *ArchivedError whose Line is
// -1; then every item whose stock the void would take below zero or over a
// limit, with a *ShortfallError or a *TimelineLimitError. Refusals of one
// step are joined with errors.Join. The timeline holds each purchase line at
// its quantity less its live returns, so the void takes out that net.
//
// The header and every live line get one new version, one above the current
// one, and the lines are removed with the cause void; they keep what of them
// is returned. Every live return of the purchase is voided with it: its
// header and every live line get one new version, one above its current one,
// and the lines are removed with the cause void; the purchase gets no other
// version for them. It records one purchase.void action and a return.voided
// effect for each return's new version.
func (s *Purchases) Void(ctx context.Context, who audit.Actor, id int64, version int64) (Purchase, error) {
	var p Purchase
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planVoid(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := plan.record(ctx, tx, who, "purchase.void"); err != nil {
			return err
		}
		p, err = load(ctx, tx, id)
		return err
	})
	if err != nil {
		return Purchase{}, fmt.Errorf("void purchase: %w", err)
	}
	return p, nil
}

// PreviewVoid works out what Void would do with the same request and writes
// nothing: it is refused as Void would be. It names the returns it would
// void, oldest first.
func (s *Purchases) PreviewVoid(ctx context.Context, id int64, version int64) (Preview, error) {
	pv, err := s.preview(ctx, func(tx *sql.Tx) (editPlan, error) { return planVoid(ctx, tx, id, version) })
	if err != nil {
		return Preview{}, fmt.Errorf("preview purchase void: %w", err)
	}
	return pv, nil
}

// planVoid checks the void, writes the voided rows of the purchase and of its
// live returns in tx and plans the cascade of every item its live lines hold.
// It records nothing and leaves sales and stock alone.
func planVoid(ctx context.Context, tx *sql.Tx, id int64, version int64) (editPlan, error) {
	none := editPlan{plans: []cascadePlan{}, returns: []returnRows{}}
	current, err := loadCurrent(ctx, tx, id, version)
	if err != nil {
		return none, err
	}
	// A void is an edit that leaves no line.
	_, _, removed := diffLines(current.Lines, []lineToStore{})
	if err := refuseArchived(ctx, tx, []lineEdit{}, []lineEdit{}, removed); err != nil {
		return none, err
	}
	returns, err := loadLiveReturns(ctx, tx, id)
	if err != nil {
		return none, err
	}

	plan := editPlan{
		isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli(),
		returns: returns, returnEffect: returnVoidedEffect,
	}
	if err := execOne(ctx, tx, "void purchase", voidPurchaseSQL, plan.now, plan.version, id); err != nil {
		return none, err
	}
	for _, e := range removed {
		err := execOne(ctx, tx, fmt.Sprintf("remove line %d", e.stored.LineNo), voidPurchaseLineSQL,
			plan.now, plan.version, id, e.stored.LineNo)
		if err != nil {
			return none, err
		}
	}
	for _, r := range returns {
		if err := voidPurchaseReturnRows(ctx, tx, r, plan.now); err != nil {
			return none, err
		}
	}

	// The timeline is read as tx now holds it, without the purchase's lines,
	// so the net each line's returns left goes with them.
	plan.plans, err = planItems(ctx, tx, removed)
	if err != nil {
		return none, err
	}
	return plan, nil
}

// loadLiveReturns reads every live return of the purchase purchaseID with
// the numbers of its live lines, in one statement, and returns them, oldest
// first, each at one version above its current one.
func loadLiveReturns(ctx context.Context, tx *sql.Tx, purchaseID int64) ([]returnRows, error) {
	return scanReturnRows(ctx, tx, purchaseLiveReturnsSQL, purchaseID)
}

// scanReturnRows runs query, which reads returns of the purchase purchaseID
// in order, one row per line, as the return's ID, its version and the line's
// number, NULL for a return with no line, and returns them, each at one
// version above the one read.
func scanReturnRows(ctx context.Context, q rowQuerier, query string, purchaseID int64) ([]returnRows, error) {
	rows, err := q.QueryContext(ctx, query, purchaseID)
	if err != nil {
		return []returnRows{}, fmt.Errorf("read returns of purchase %d: %w", purchaseID, err)
	}
	defer rows.Close()
	returns := []returnRows{}
	for rows.Next() {
		var id, version int64
		var lineNo sql.NullInt64
		if err := rows.Scan(&id, &version, &lineNo); err != nil {
			return []returnRows{}, fmt.Errorf("read returns of purchase %d: %w", purchaseID, err)
		}
		if n := len(returns); n == 0 || returns[n-1].id != id {
			returns = append(returns, returnRows{id: id, version: version + 1, lineNos: []int64{}})
		}
		if !lineNo.Valid {
			continue // a return with no line to write
		}
		r := &returns[len(returns)-1]
		r.lineNos = append(r.lineNos, lineNo.Int64)
	}
	if err := rows.Err(); err != nil {
		return []returnRows{}, fmt.Errorf("read returns of purchase %d: %w", purchaseID, err)
	}
	return returns, nil
}
