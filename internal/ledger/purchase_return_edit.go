package ledger

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/update_purchase_return_header.sql
	updatePurchaseReturnHeaderSQL string
	//go:embed queries/update_purchase_return_line.sql
	updatePurchaseReturnLineSQL string
	//go:embed queries/remove_purchase_return_line.sql
	removePurchaseReturnLineSQL string
	//go:embed queries/insert_edited_purchase_return_line.sql
	insertEditedPurchaseReturnLineSQL string
)

// ErrPurchaseReturnVoided means a voided return cannot be changed.
var ErrPurchaseReturnVoided = errors.New("a voided return cannot be changed")

// EditPurchaseReturn is a return as the caller wants it, whole: a note and its
// lines, as NewPurchaseReturn takes them. The purchase is the return's own,
// which an edit keeps.
type EditPurchaseReturn struct {
	Note  string
	Lines []NewPurchaseReturnLine
}

// purchaseReturnEdit is a return's edit that passed its checks: the return
// and its purchase as read, the note, checked and trimmed, the kept lines
// whose quantity changes and the added ones, both in request order, the
// removed ones, in line order, and the return's highest line number.
// isChanged is false for an edit that changes nothing, which writes nothing.
type purchaseReturnEdit struct {
	isChanged  bool
	current    PurchaseReturn
	purchase   Purchase
	note       string
	changed    []returnLineEdit
	added      []returnLineEdit
	removed    []returnLineEdit
	lastLineNo int64
}

// Edit replaces the note and the lines of the return id, read at version,
// with in, and re-costs every later sale of each item whose quantity it
// changes, all in one transaction: a refusal writes nothing.
//
// It is refused in this order: ErrNoPurchaseReturn; ErrStale when version is
// not the return's current version; ErrPurchaseReturnVoided; then bad values,
// as Create checks them, in a *ValidationError, a line sending back 1 up to
// what of its purchase line no other live return line sends back; a request
// with no line is refused there too, as such a return is voided instead. Then
// ErrVoided. Lines are matched by the purchase line they name: a purchase line
// the return holds no live line for is added, a live line the request leaves
// out is removed, and a kept line changes only when its quantity does. An
// added line that would need a line number past the last, as a removed line
// keeps its number, is refused at "lines" in a *ValidationError. Each line of
// an archived item that is changed, added or removed is refused with an
// *ArchivedError, a removed one with Line -1. Then every item whose stock the
// edit would take below zero or over a limit anywhere on its timeline is
// refused with a *ShortfallError or a *TimelineLimitError. A return is not a
// row of the timeline: raising or adding a line takes its units off the
// purchase line from the purchase's own date, and lowering or removing one
// puts them back there. Refusals of one step are joined with errors.Join.
//
// The return's purchase and date never change. An edit that changes nothing
// writes nothing, records no action and returns the return as it is. Any
// other gives the return's header and every line it changes one new version,
// one above the current one. The purchase gets one new version, one above its
// current one, which its header and each line whose returned count changes
// take, with the cause return, as Create describes; an edit of the note alone
// leaves the purchase alone. It records one return.edit action, a
// purchase.returned effect for the purchase's new version, and re-costs the
// later sales.
func (r *PurchaseReturns) Edit(ctx context.Context, who audit.Actor, id, version int64, in EditPurchaseReturn) (PurchaseReturn, error) {
	var ret PurchaseReturn
	err := db.InTx(ctx, r.db, func(tx *sql.Tx) error {
		current, err := loadCurrentPurchaseReturn(ctx, tx, id, version)
		if err != nil {
			return err
		}
		e, err := checkPurchaseReturnEdit(ctx, tx, current, in)
		if err != nil {
			return err
		}
		if !e.isChanged {
			ret = current
			return nil
		}
		if err := writePurchaseReturnEdit(ctx, tx, who, e); err != nil {
			return err
		}
		ret, err = loadPurchaseReturn(ctx, tx, id)
		return err
	})
	if err != nil {
		return PurchaseReturn{}, fmt.Errorf("edit return: %w", err)
	}
	return ret, nil
}

// PreviewEdit works out what Edit would do with the same request and writes
// nothing: it is refused as Edit would be, and an edit that changes nothing
// previews as empty.
func (r *PurchaseReturns) PreviewEdit(ctx context.Context, id, version int64, in EditPurchaseReturn) (Preview, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return edit: %w", err)
	}
	defer tx.Rollback() // a preview writes nothing
	current, err := loadCurrentPurchaseReturn(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return edit: %w", err)
	}
	e, err := checkPurchaseReturnEdit(ctx, tx, current, in)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return edit: %w", err)
	}
	plans := []cascadePlan{}
	if e.isChanged {
		if plans, err = planRefundItems(ctx, tx, e.changes()); err != nil {
			return Preview{}, fmt.Errorf("preview return edit: %w", err)
		}
	}
	pv, err := readPreview(ctx, tx, plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return edit: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview return edit: %w", err)
	}
	return pv, nil
}

// loadCurrentPurchaseReturn reads the return id to change, refusing it with
// ErrNoPurchaseReturn, then ErrStale when version is not its current version,
// then ErrPurchaseReturnVoided.
func loadCurrentPurchaseReturn(ctx context.Context, tx *sql.Tx, id, version int64) (PurchaseReturn, error) {
	current, err := loadPurchaseReturn(ctx, tx, id)
	if err != nil {
		return PurchaseReturn{}, err
	}
	if version != current.Version {
		return PurchaseReturn{}, ErrStale
	}
	if !current.VoidedAt.IsZero() {
		return PurchaseReturn{}, ErrPurchaseReturnVoided
	}
	return current, nil
}

// checkPurchaseReturnEdit reads the return's purchase and checks the edit of
// current against it, in the order Edit gives up to the replay, and returns
// the edit ready to write.
func checkPurchaseReturnEdit(ctx context.Context, tx *sql.Tx, current PurchaseReturn, in EditPurchaseReturn) (purchaseReturnEdit, error) {
	p, err := load(ctx, tx, current.PurchaseID)
	if err != nil {
		return purchaseReturnEdit{}, err
	}
	own := map[int64]int64{}
	var lastLineNo int64
	for _, l := range current.Lines {
		lastLineNo = max(lastLineNo, l.LineNo)
		if l.RemovedAt.IsZero() {
			own[l.PurchaseLineNo] = l.Quantity
		}
	}
	c, err := checkPurchaseReturnValues(p, NewPurchaseReturn{PurchaseID: p.ID, Note: in.Note, Lines: in.Lines}, own,
		"a return keeps 1 to "+strconv.Itoa(maxLines)+" lines; to send nothing back, void it")
	if err != nil {
		return purchaseReturnEdit{}, err
	}
	if !p.VoidedAt.IsZero() {
		return purchaseReturnEdit{}, ErrVoided
	}

	e := purchaseReturnEdit{current: current, purchase: p, note: c.note, lastLineNo: lastLineNo}
	e.changed, e.added, e.removed = diffReturnLines(current, p, c.lines)
	// A removed line keeps its number, so a return edited often can run out
	// of them.
	if lastLineNo+int64(len(e.added)) > maxLines {
		return purchaseReturnEdit{}, &ValidationError{Subject: returnValidationSubject, Fields: []FieldError{{
			Field:  "lines",
			Reason: "this return has used all " + strconv.Itoa(maxLines) + " line numbers; enter the rest as a new return",
		}}}
	}
	if c.note == current.Note && len(e.changed)+len(e.added)+len(e.removed) == 0 {
		return e, nil
	}
	if err := refuseArchivedReturn(ctx, tx, p.ID, slices.Concat(e.changed, e.added, e.removed)); err != nil {
		return purchaseReturnEdit{}, err
	}
	e.isChanged = true
	return e, nil
}

// diffReturnLines matches the requested lines to the live lines of current by
// the purchase line they name and returns the kept lines whose quantity
// differs, the requested lines of purchase lines the return holds no live
// line for, both in request order, and the live lines the request leaves out,
// in line order, each with its purchase line as p holds it.
func diffReturnLines(current PurchaseReturn, p Purchase, requested []returnLineToStore) (changed, added, removed []returnLineEdit) {
	changed, added, removed = []returnLineEdit{}, []returnLineEdit{}, []returnLineEdit{}
	live := map[int64]PurchaseReturnLine{}
	for _, l := range current.Lines {
		if l.RemovedAt.IsZero() {
			live[l.PurchaseLineNo] = l
		}
	}
	kept := map[int64]bool{}
	for i, r := range requested {
		l, isHeld := live[r.purchaseLine.LineNo]
		if !isHeld {
			added = append(added, returnLineEdit{index: i, line: r})
			continue
		}
		kept[r.purchaseLine.LineNo] = true
		if l.Quantity != r.quantity {
			changed = append(changed, returnLineEdit{stored: l, index: i, line: r})
		}
	}
	purchaseLines := map[int64]Line{}
	for _, l := range p.Lines {
		purchaseLines[l.LineNo] = l
	}
	for _, l := range current.Lines {
		if l.RemovedAt.IsZero() && !kept[l.PurchaseLineNo] {
			removed = append(removed, returnLineEdit{
				stored: l, index: -1, line: returnLineToStore{purchaseLine: purchaseLines[l.PurchaseLineNo], quantity: l.Quantity},
			})
		}
	}
	return changed, added, removed
}

// changes are the changes the edit makes to the timelines of its items, by
// item ID: each purchase row whose line the edit sends back more of loses
// those units, and each whose line it sends back less of, or none, gets them
// back, at the purchase's date.
func (e purchaseReturnEdit) changes() map[int64][]saleChange {
	byItem := map[int64][]saleChange{}
	at := e.purchase.CreatedAt.UnixMilli()
	// take sends back delta more units of l's purchase line, or -delta fewer.
	// Line numbers are at most maxLines, so they fit an int.
	take := func(l returnLineToStore, delta int64) {
		c := saleChange{Op: addReturn, DocumentID: e.purchase.ID, LineNo: int(l.purchaseLine.LineNo), Quantity: delta}
		if delta < 0 {
			c = saleChange{
				Op: undoReturn, DocumentID: e.purchase.ID, LineNo: int(l.purchaseLine.LineNo),
				At: at, Quantity: -delta, UnitCost: l.purchaseLine.UnitCost,
			}
		}
		byItem[l.purchaseLine.ItemID] = append(byItem[l.purchaseLine.ItemID], c)
	}
	for _, l := range e.changed {
		take(l.line, l.line.quantity-l.stored.Quantity)
	}
	for _, l := range e.removed {
		take(l.line, -l.stored.Quantity)
	}
	for _, l := range e.added {
		take(l.line, l.line.quantity)
	}
	return byItem
}

// writePurchaseReturnEdit writes the return's changed rows and its purchase's
// new version, records the action and re-costs the later sales, in tx.
func writePurchaseReturnEdit(ctx context.Context, tx *sql.Tx, who audit.Actor, e purchaseReturnEdit) error {
	now := time.Now().UnixMilli()
	id := e.current.ID
	version := e.current.Version + 1
	// A header the edit leaves as it is keeps its version: the return's
	// version is then the highest of its lines.
	if e.note != e.current.Note {
		if err := execGuarded(ctx, tx, "update return", updatePurchaseReturnHeaderSQL, nullText(e.note), version, now, id); err != nil {
			return err
		}
	}
	for _, l := range e.changed {
		err := execGuarded(ctx, tx, fmt.Sprintf("update line %d", l.stored.LineNo), updatePurchaseReturnLineSQL,
			l.line.quantity, version, now, id, l.stored.LineNo)
		if err != nil {
			return err
		}
	}
	for _, l := range e.removed {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d", l.stored.LineNo), removePurchaseReturnLineSQL,
			now, version, id, l.stored.LineNo)
		if err != nil {
			return err
		}
	}
	for i, l := range e.added {
		lineNo := e.lastLineNo + int64(i) + 1
		_, err := tx.ExecContext(ctx, insertEditedPurchaseReturnLineSQL,
			id, lineNo, l.line.purchaseLine.ID, l.line.purchaseLine.ItemID, l.line.quantity, version, now)
		if err != nil {
			return fmt.Errorf("insert line %d: %w", lineNo, err)
		}
	}

	// Each purchase line appears once among the touched lines, and each
	// changes what it sends back of it, so its returned count changes.
	touched := slices.Concat(e.changed, e.added, e.removed)
	purchaseVersion, err := writeReturnedPurchase(ctx, tx, e.purchase, touched, now)
	if err != nil {
		return err
	}

	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "return.edit",
		Resource:   returnResource,
		ResourceID: id,
		Version:    &version,
	})
	if err != nil {
		return err
	}
	if len(touched) > 0 {
		err := rec.VersionedEffect(ctx, tx, audit.VersionedEffect{
			Effect: returnedEffect, Resource: resource, ResourceID: e.purchase.ID, Version: purchaseVersion,
		})
		if err != nil {
			return fmt.Errorf("record return of purchase %d: %w", e.purchase.ID, err)
		}
	}

	// The edit's lines are stored now, so each item's timeline counts them
	// against their purchase lines as it is read.
	stored := map[int64][]saleChange{}
	for itemID := range e.changes() {
		stored[itemID] = []saleChange{}
	}
	plans, err := planRefundItems(ctx, tx, stored)
	if err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: now}, plans)
}

// writeReturnedPurchase gives p one new version, one above its current one,
// changed at now, which its header and the purchase line of each of lines
// take, in line order, with the cause return: each such line's returned count
// becomes the sum of its live return lines. Each purchase line appears at
// most once among lines. It returns the new version, and writes nothing for
// no line.
func writeReturnedPurchase(ctx context.Context, tx *sql.Tx, p Purchase, lines []returnLineEdit, now int64) (int64, error) {
	sorted := slices.SortedFunc(slices.Values(lines), func(a, b returnLineEdit) int {
		return cmp.Compare(a.line.purchaseLine.LineNo, b.line.purchaseLine.LineNo)
	})
	version := p.Version + 1
	if len(sorted) > 0 {
		if err := execGuarded(ctx, tx, "return purchase", returnPurchaseSQL, version, now, p.ID); err != nil {
			return 0, err
		}
	}
	for _, l := range sorted {
		err := execGuarded(ctx, tx, fmt.Sprintf("return line %d", l.line.purchaseLine.LineNo), returnPurchaseLineSQL,
			version, now, p.ID, l.line.purchaseLine.LineNo, l.line.purchaseLine.Version)
		if err != nil {
			return 0, err
		}
	}
	return version, nil
}
