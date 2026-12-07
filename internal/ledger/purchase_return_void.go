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
	//go:embed queries/void_purchase_return.sql
	voidPurchaseReturnSQL string
	//go:embed queries/void_purchase_return_line.sql
	voidPurchaseReturnLineSQL string
)

// Void voids the return id, removing every live line of it, and puts its
// goods back into its purchase as of the purchase's date, re-costing every
// later sale of each item those lines hold, all in one transaction: a
// refusal writes nothing.
//
// It is refused in this order: ErrNoPurchaseReturn; ErrStale when version is
// not the return's current version; ErrPurchaseReturnVoided; then each live
// line of an archived item, with an *ArchivedError whose Line is -1; then
// every item whose stock the void would take over a limit, with a
// *TimelineLimitError. A void only puts units back, so it runs no item short.
// Refusals of one step are joined with errors.Join.
//
// The header and every live line get one new version, one above the current
// one, and the lines are removed with the cause void; they keep their
// quantity and their purchase line. The purchase gets one new version, as
// Create describes, which its header and each line the return held take. It
// records one return.void action, a purchase.returned effect for the
// purchase's new version, and re-costs the later sales.
func (r *PurchaseReturns) Void(ctx context.Context, who audit.Actor, id, version int64) (PurchaseReturn, error) {
	var ret PurchaseReturn
	err := db.InTx(ctx, r.db, func(tx *sql.Tx) error {
		current, err := loadCurrentPurchaseReturn(ctx, tx, id, version)
		if err != nil {
			return err
		}
		e, err := planPurchaseReturnVoid(ctx, tx, current)
		if err != nil {
			return err
		}
		plans, err := planRefundItems(ctx, tx, e.changes())
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		newVersion := current.Version + 1
		rec, err := audit.Record(ctx, tx, who, audit.Action{
			Name:       "return.void",
			Resource:   returnResource,
			ResourceID: id,
			Version:    &newVersion,
		})
		if err != nil {
			return err
		}
		if err := recordPurchaseReturnVoid(ctx, tx, rec, e, now); err != nil {
			return err
		}
		if err := applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: now}, plans); err != nil {
			return err
		}
		ret, err = loadPurchaseReturn(ctx, tx, id)
		return err
	})
	if err != nil {
		return PurchaseReturn{}, fmt.Errorf("void return: %w", err)
	}
	return ret, nil
}

// PreviewVoid works out what Void would do with the same request and writes
// nothing: it is refused as Void would be.
func (r *PurchaseReturns) PreviewVoid(ctx context.Context, id, version int64) (Preview, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return void: %w", err)
	}
	defer tx.Rollback() // a preview writes nothing
	current, err := loadCurrentPurchaseReturn(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return void: %w", err)
	}
	e, err := planPurchaseReturnVoid(ctx, tx, current)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return void: %w", err)
	}
	plans, err := planRefundItems(ctx, tx, e.changes())
	if err != nil {
		return Preview{}, fmt.Errorf("preview return void: %w", err)
	}
	pv, err := readPreview(ctx, tx, plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return void: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview return void: %w", err)
	}
	return pv, nil
}

// planPurchaseReturnVoid reads the purchase of current, a live return, and
// works out its void as an edit that removes every live line, refusing each
// line of an archived item with an *ArchivedError whose Line is -1, joined.
// It writes nothing and plans no cascade: the edit's changes are what the
// void does to the timelines of its items, so a caller planning one return's
// void plans them alone, and one voiding more than the return plans them
// together with its own. recordPurchaseReturnVoid writes the void.
func planPurchaseReturnVoid(ctx context.Context, tx *sql.Tx, current PurchaseReturn) (purchaseReturnEdit, error) {
	p, err := load(ctx, tx, current.PurchaseID)
	if err != nil {
		return purchaseReturnEdit{}, err
	}
	// A void is an edit that leaves no line.
	e := purchaseReturnEdit{isChanged: true, current: current, purchase: p, note: current.Note}
	e.changed, e.added, e.removed = diffReturnLines(current, p, []returnLineToStore{})
	if err := refuseArchivedReturn(ctx, tx, p.ID, e.removed); err != nil {
		return purchaseReturnEdit{}, err
	}
	return e, nil
}

// returnRows names the rows of one return that a void or a restore writes:
// the return's ID, the version they take, one above its current one, and the
// numbers of its lines.
type returnRows struct {
	id      int64
	version int64
	lineNos []int64
}

// recordPurchaseReturnVoid writes the void planned in e, at now, in tx: the
// return's rows are voided as voidPurchaseReturnRows describes, at one
// version above its current one, and its purchase gets a new version with
// the returned count of each of those lines worked out again, recorded as a
// purchase.returned effect of rec. It records no action and writes no
// cascade, so that the caller records the action the void is part of and
// writes the cascade it planned.
func recordPurchaseReturnVoid(ctx context.Context, tx *sql.Tx, rec *audit.Recorded, e purchaseReturnEdit, now int64) error {
	rows := returnRows{id: e.current.ID, version: e.current.Version + 1, lineNos: make([]int64, 0, len(e.removed))}
	for _, l := range e.removed {
		rows.lineNos = append(rows.lineNos, l.stored.LineNo)
	}
	if err := voidPurchaseReturnRows(ctx, tx, rows, now); err != nil {
		return err
	}

	purchaseVersion, err := writeReturnedPurchase(ctx, tx, e.purchase, e.removed, now)
	if err != nil {
		return err
	}
	if len(e.removed) == 0 {
		return nil
	}
	err = rec.VersionedEffect(ctx, tx, audit.VersionedEffect{
		Effect: returnedEffect, Resource: resource, ResourceID: e.purchase.ID, Version: purchaseVersion,
	})
	if err != nil {
		return fmt.Errorf("record return of purchase %d: %w", e.purchase.ID, err)
	}
	return nil
}

// voidPurchaseReturnRows voids the header of the return r names and removes
// each of its lines r names with the cause void, all at r's version, at now,
// in tx. It leaves the return's purchase alone.
func voidPurchaseReturnRows(ctx context.Context, tx *sql.Tx, r returnRows, now int64) error {
	if err := execGuarded(ctx, tx, fmt.Sprintf("void return %d", r.id), voidPurchaseReturnSQL, now, r.version, r.id); err != nil {
		return err
	}
	for _, lineNo := range r.lineNos {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d of return %d", lineNo, r.id), voidPurchaseReturnLineSQL,
			now, r.version, r.id, lineNo)
		if err != nil {
			return err
		}
	}
	return nil
}
