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
	//go:embed queries/update_refund_header.sql
	updateRefundHeaderSQL string
	//go:embed queries/update_refund_line.sql
	updateRefundLineSQL string
	//go:embed queries/remove_refund_line.sql
	removeRefundLineSQL string
	//go:embed queries/insert_edited_refund_line.sql
	insertEditedRefundLineSQL string
)

// ErrRefundVoided means a voided refund cannot be changed.
var ErrRefundVoided = errors.New("a voided refund cannot be changed")

// EditRefund is a refund as the caller wants it, whole: a note and its lines,
// as NewRefund takes them. The sale is the refund's own, which an edit keeps.
type EditRefund struct {
	Note  string
	Lines []NewRefundLine
}

// refundEdit is a refund's edit that passed its checks: the refund and its
// sale as read, the note, checked and trimmed, the kept lines whose quantity
// changes and the added ones, both in request order, the removed ones, in
// line order, and the refund's highest line number. isChanged is false for
// an edit that changes nothing, which writes nothing.
type refundEdit struct {
	isChanged  bool
	current    Refund
	sale       Sale
	note       string
	changed    []refundLineEdit
	added      []refundLineEdit
	removed    []refundLineEdit
	lastLineNo int64
}

// Edit replaces the note and the lines of the refund id, read at version,
// with in, and re-costs every later sale of each item whose quantity it
// changes, all in one transaction: a refusal writes nothing.
//
// It is refused in this order: ErrNoRefund; ErrStale when version is not the
// refund's current version; ErrRefundVoided; then bad values, as Create
// checks them, in a *ValidationError, a line bringing back 1 up to what of
// its sale line no other live refund line brings back; a request with no
// line is refused there too, as such a refund is voided instead. Then
// ErrSaleVoided. Lines are matched by the sale line they name: a sale line
// the refund holds no live line for is added, a live line the request leaves
// out is removed, and a kept line changes only when its quantity does. An
// added line that would need a line number past the last, as a removed line
// keeps its number, is refused at "lines" in a *ValidationError. Each line of
// an archived item that is changed, added or removed is refused with an
// *ArchivedError, a removed one with Line -1. Then every item whose stock the
// edit would take below zero, as when units it brought back were sold again,
// or over a limit is refused with a *ShortfallError or a *TimelineLimitError.
// Refusals of one step are joined with errors.Join.
//
// The refund's sale and date never change. An edit that changes nothing
// writes nothing, records no action and returns the refund as it is. Any
// other gives the refund's header and every line it changes one new version,
// one above the current one. The sale gets one new version, one above its
// current one, which its header and each line whose refunded count changes
// take, with the cause refund, as Create describes; an edit of the note
// alone leaves the sale alone. It records one refund.edit action, a
// sale.refunded effect for the sale's new version, and re-costs the later
// sales.
func (r *Refunds) Edit(ctx context.Context, who audit.Actor, id, version int64, in EditRefund) (Refund, error) {
	var refund Refund
	err := db.InTx(ctx, r.db, func(tx *sql.Tx) error {
		current, err := loadCurrentRefund(ctx, tx, id, version)
		if err != nil {
			return err
		}
		e, err := checkRefundEdit(ctx, tx, current, in)
		if err != nil {
			return err
		}
		if !e.isChanged {
			refund = current
			return nil
		}
		if err := writeRefundEdit(ctx, tx, who, e); err != nil {
			return err
		}
		refund, err = loadRefund(ctx, tx, id)
		return err
	})
	if err != nil {
		return Refund{}, fmt.Errorf("edit refund: %w", err)
	}
	return refund, nil
}

// PreviewEdit works out what Edit would do with the same request and writes
// nothing: it is refused as Edit would be, and an edit that changes nothing
// previews as empty. A limit an added line would pass is named at document
// pendingRefundID, as PreviewCreate names it.
func (r *Refunds) PreviewEdit(ctx context.Context, id, version int64, in EditRefund) (Preview, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund edit: %w", err)
	}
	defer tx.Rollback() // a preview writes nothing
	current, err := loadCurrentRefund(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund edit: %w", err)
	}
	e, err := checkRefundEdit(ctx, tx, current, in)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund edit: %w", err)
	}
	plans := []cascadePlan{}
	if e.isChanged {
		if plans, err = planRefundItems(ctx, tx, e.changes()); err != nil {
			return Preview{}, fmt.Errorf("preview refund edit: %w", err)
		}
	}
	pv, err := readPreview(ctx, tx, plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund edit: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview refund edit: %w", err)
	}
	return pv, nil
}

// loadCurrentRefund reads the refund id to change, refusing it with
// ErrNoRefund, then ErrStale when version is not its current version, then
// ErrRefundVoided.
func loadCurrentRefund(ctx context.Context, tx *sql.Tx, id, version int64) (Refund, error) {
	current, err := loadRefund(ctx, tx, id)
	if err != nil {
		return Refund{}, err
	}
	if version != current.Version {
		return Refund{}, ErrStale
	}
	if !current.VoidedAt.IsZero() {
		return Refund{}, ErrRefundVoided
	}
	return current, nil
}

// checkRefundEdit reads the refund's sale and checks the edit of current
// against it, in the order Edit gives up to the replay, and returns the edit
// ready to write.
func checkRefundEdit(ctx context.Context, tx *sql.Tx, current Refund, in EditRefund) (refundEdit, error) {
	sale, err := loadSale(ctx, tx, current.SaleID)
	if err != nil {
		return refundEdit{}, err
	}
	own := map[int64]int64{}
	var lastLineNo int64
	for _, l := range current.Lines {
		lastLineNo = max(lastLineNo, l.LineNo)
		if l.RemovedAt.IsZero() {
			own[l.SaleLineNo] = l.Quantity
		}
	}
	c, err := checkRefundValues(sale, NewRefund{SaleID: sale.ID, Note: in.Note, Lines: in.Lines}, own,
		"a refund keeps 1 to "+strconv.Itoa(maxLines)+" lines; to bring nothing back, void it")
	if err != nil {
		return refundEdit{}, err
	}
	if !sale.VoidedAt.IsZero() {
		return refundEdit{}, ErrSaleVoided
	}

	e := refundEdit{current: current, sale: sale, note: c.note, lastLineNo: lastLineNo}
	e.changed, e.added, e.removed = diffRefundLines(current, sale, c.lines)
	// A removed line keeps its number, so a refund edited often can run out
	// of them.
	if lastLineNo+int64(len(e.added)) > maxLines {
		return refundEdit{}, &ValidationError{Subject: refundValidationSubject, Fields: []FieldError{{
			Field:  "lines",
			Reason: "this refund has used all " + strconv.Itoa(maxLines) + " line numbers; enter the rest as a new refund",
		}}}
	}
	if c.note == current.Note && len(e.changed)+len(e.added)+len(e.removed) == 0 {
		return e, nil
	}
	if err := refuseArchivedRefund(ctx, tx, sale.ID, slices.Concat(e.changed, e.added, e.removed)); err != nil {
		return refundEdit{}, err
	}
	e.isChanged = true
	return e, nil
}

// diffRefundLines matches the requested lines to the live lines of current
// by the sale line they name and returns the kept lines whose quantity
// differs, the requested lines of sale lines the refund holds no live line
// for, both in request order, and the live lines the request leaves out, in
// line order, each with its sale line as sale holds it.
func diffRefundLines(current Refund, sale Sale, requested []refundLineToStore) (changed, added, removed []refundLineEdit) {
	changed, added, removed = []refundLineEdit{}, []refundLineEdit{}, []refundLineEdit{}
	live := map[int64]RefundLine{}
	for _, l := range current.Lines {
		if l.RemovedAt.IsZero() {
			live[l.SaleLineNo] = l
		}
	}
	kept := map[int64]bool{}
	for i, r := range requested {
		l, isHeld := live[r.saleLine.LineNo]
		if !isHeld {
			added = append(added, refundLineEdit{index: i, line: r})
			continue
		}
		kept[r.saleLine.LineNo] = true
		if l.Quantity != r.quantity {
			changed = append(changed, refundLineEdit{stored: l, index: i, line: r})
		}
	}
	saleLines := map[int64]SaleLine{}
	for _, l := range sale.Lines {
		saleLines[l.LineNo] = l
	}
	for _, l := range current.Lines {
		if l.RemovedAt.IsZero() && !kept[l.SaleLineNo] {
			removed = append(removed, refundLineEdit{
				stored: l, index: -1, line: refundLineToStore{saleLine: saleLines[l.SaleLineNo], quantity: l.Quantity},
			})
		}
	}
	return changed, added, removed
}

// changes are the changes the edit makes to the timelines of its items, by
// item ID: each changed or removed line's row changed or removed, and each
// added line's row added at the refund's date.
func (e refundEdit) changes() map[int64][]saleChange {
	byItem := map[int64][]saleChange{}
	// Line numbers are at most maxLines, so they fit an int.
	for _, l := range e.changed {
		byItem[l.stored.ItemID] = append(byItem[l.stored.ItemID], saleChange{
			Op: setRefundQuantity, DocumentID: e.current.ID, LineNo: int(l.stored.LineNo), Quantity: l.line.quantity,
		})
	}
	for _, l := range e.removed {
		byItem[l.stored.ItemID] = append(byItem[l.stored.ItemID], saleChange{
			Op: removeRefund, DocumentID: e.current.ID, LineNo: int(l.stored.LineNo),
		})
	}
	for _, l := range e.added {
		byItem[l.line.saleLine.ItemID] = append(byItem[l.line.saleLine.ItemID], saleChange{
			Op: addRefund, DocumentID: e.sale.ID, LineNo: int(l.line.saleLine.LineNo),
			At: e.current.CreatedAt.UnixMilli(), Quantity: l.line.quantity,
		})
	}
	return byItem
}

// writeRefundEdit writes the refund's changed rows and its sale's new
// version, records the action and re-costs the later sales, in tx.
func writeRefundEdit(ctx context.Context, tx *sql.Tx, who audit.Actor, e refundEdit) error {
	now := time.Now().UnixMilli()
	id := e.current.ID
	version := e.current.Version + 1
	// A header the edit leaves as it is keeps its version: the refund's
	// version is then the highest of its lines.
	if e.note != e.current.Note {
		if err := execGuarded(ctx, tx, "update refund", updateRefundHeaderSQL, nullText(e.note), version, now, id); err != nil {
			return err
		}
	}
	for _, l := range e.changed {
		err := execGuarded(ctx, tx, fmt.Sprintf("update line %d", l.stored.LineNo), updateRefundLineSQL,
			l.line.quantity, version, now, id, l.stored.LineNo)
		if err != nil {
			return err
		}
	}
	for _, l := range e.removed {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d", l.stored.LineNo), removeRefundLineSQL,
			now, version, id, l.stored.LineNo)
		if err != nil {
			return err
		}
	}
	for i, l := range e.added {
		lineNo := e.lastLineNo + int64(i) + 1
		_, err := tx.ExecContext(ctx, insertEditedRefundLineSQL,
			id, lineNo, l.line.saleLine.ID, l.line.saleLine.ItemID, l.line.quantity, version, now)
		if err != nil {
			return fmt.Errorf("insert line %d: %w", lineNo, err)
		}
	}

	// Each sale line appears once among the touched lines, and each changes
	// what it brings back of it, so its refunded count changes.
	touched := slices.Concat(e.changed, e.added, e.removed)
	saleVersion, err := writeRefundedSale(ctx, tx, e.sale, touched, now)
	if err != nil {
		return err
	}

	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "refund.edit",
		Resource:   refundResource,
		ResourceID: id,
		Version:    &version,
	})
	if err != nil {
		return err
	}
	if len(touched) > 0 {
		err := rec.VersionedEffect(ctx, tx, audit.VersionedEffect{
			Effect: refundedEffect, Resource: saleResource, ResourceID: e.sale.ID, Version: saleVersion,
		})
		if err != nil {
			return fmt.Errorf("record refund of sale %d: %w", e.sale.ID, err)
		}
	}

	// The edit's rows are stored now, so each item's timeline holds them as
	// it is read.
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

// writeRefundedSale gives sale one new version, one above its current one,
// changed at now, which its header and the sale line of each of lines take,
// in line order, with the cause refund: each such line's refunded count
// becomes the sum of its live refund lines. Each sale line appears at most
// once among lines. It returns the new version, and writes nothing for no
// line.
func writeRefundedSale(ctx context.Context, tx *sql.Tx, sale Sale, lines []refundLineEdit, now int64) (int64, error) {
	sorted := slices.SortedFunc(slices.Values(lines), func(a, b refundLineEdit) int {
		return cmp.Compare(a.line.saleLine.LineNo, b.line.saleLine.LineNo)
	})
	version := sale.Version + 1
	if len(sorted) > 0 {
		if err := execGuarded(ctx, tx, "refund sale", refundSaleSQL, version, now, sale.ID); err != nil {
			return 0, err
		}
	}
	for _, l := range sorted {
		err := execGuarded(ctx, tx, fmt.Sprintf("refund line %d", l.line.saleLine.LineNo), refundSaleLineSQL,
			version, now, sale.ID, l.line.saleLine.LineNo, l.line.saleLine.Version)
		if err != nil {
			return 0, err
		}
	}
	return version, nil
}
