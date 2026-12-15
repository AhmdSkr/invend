package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// wastePage is the page of one waste: its receipt. Is58 says it is laid out
// for 58 mm paper rather than 80 mm. Toasts say why a change to it was
// refused.
type wastePage struct {
	viewer
	prices
	Waste  ledger.Waste
	Is58   bool
	Toasts []toast
}

func (wastePage) templateName() string { return "waste" }
func (p wastePage) Title() string      { return "Waste " + wasteNumber(p.Waste.ID) }
func (wastePage) Section() string      { return "waste" }

// Receipt is the live receipt, as the receipt partial draws it.
func (p wastePage) Receipt() wasteReceipt {
	return wasteReceipt{prices: p.prices, Waste: p.Waste, lines: heldWasteLines(p.Waste)}
}

// Crumbs is the trail above the receipt.
func (p wastePage) Crumbs() []docCrumb {
	return []docCrumb{{Label: "Waste", Href: wasteListPath}, {Label: "Waste " + wasteNumber(p.Waste.ID)}}
}

// wasteReceipt is a waste's receipt as the receipt partial draws it. Version
// is the past version it shows, 0 for the live receipt, which alone leads to
// the history. Lines are the lines the receipt shows.
type wasteReceipt struct {
	prices
	Waste   ledger.Waste
	Version int64
	lines   []ledger.WasteLine
}

// heldWasteLines are the lines a live waste shows, in line order: the lines
// not removed, or for a voided waste the lines the void removed, which are the
// ones it held just before. A void removes them at its own version.
func heldWasteLines(w ledger.Waste) []ledger.WasteLine {
	lines := make([]ledger.WasteLine, 0, len(w.Lines))
	isVoided := !w.VoidedAt.IsZero()
	for _, l := range w.Lines {
		isShown := l.RemovedAt.IsZero()
		if isVoided {
			isShown = !l.RemovedAt.IsZero() && l.Version == w.Version
		}
		if isShown {
			lines = append(lines, l)
		}
	}
	return lines
}

// IsLive says this is the live receipt rather than a past version's.
func (p wasteReceipt) IsLive() bool { return p.Version == 0 }

// Number is the waste's number as the pages show it.
func (p wasteReceipt) Number() string { return wasteNumber(p.Waste.ID) }

// Lines are the lines the receipt shows.
func (p wasteReceipt) Lines() []ledger.WasteLine { return p.lines }

// Total is what the lines the receipt shows cost, as shown.
func (p wasteReceipt) Total() *shownPrice {
	var total int64
	for _, l := range p.lines {
		total += l.LineCost
	}
	return p.Money(total)
}

// Cost is a line's cost, as shown.
func (p wasteReceipt) Cost(l ledger.WasteLine) *shownPrice { return p.Money(l.LineCost) }

// Header is the heading of the receipt: the live receipt leads to the
// history and, while the waste is live, to Edit and Void, or once voided to
// Restore. A past version offers Print alone.
func (p wasteReceipt) Header() docHeader {
	isVoided := !p.Waste.VoidedAt.IsZero()
	actions := &docActions{PrintID: "receipt-print"}
	if p.IsLive() {
		actions = &docActions{
			Base: wastePath(p.Waste.ID), PrintID: "receipt-print", CanEdit: !isVoided, CanVoid: !isVoided,
			CanRestore: isVoided, HasHistory: true, VoidDialog: "confirm-void", RestoreDialog: "confirm-restore",
		}
	}
	return docHeader{
		Kind: "Waste", Number: p.Number(), At: p.Waste.CreatedAt, MadeBy: p.Waste.MadeByName,
		IsVoided: isVoided, VoidedAt: p.Waste.VoidedAt, Version: p.Version, TitleInBar: true, Actions: actions,
	}
}

// Banner is the notice of a voided waste: who voided it and when.
func (p wasteReceipt) Banner() docBanner {
	return docBanner{Noun: "waste", VoidedAt: p.Waste.VoidedAt, VoidedBy: p.Waste.VoidedByName}
}

// Notes are the note, the only thing typed in beside the lines.
func (p wasteReceipt) Notes() docNotes { return docNotes{Note: p.Waste.Note} }

// DocLines are the lines the receipt shows, as the shared lines piece takes
// them: each with its quantity and its cost.
func (p wasteReceipt) DocLines() docLines {
	rows := make([]docLineRow, 0, len(p.lines))
	for _, l := range p.lines {
		rows = append(rows, docLineRow{
			Name: l.ItemName, SKU: l.ItemSKU, Unit: l.ItemUnit, Quantity: l.Quantity, Amount: p.Cost(l),
		})
	}
	return docLines{Waste: true, Muted: !p.Waste.VoidedAt.IsZero(), Currency: p.CurrencyCode(), Rows: rows}
}

// Summary is the card of the total cost under the lines.
func (p wasteReceipt) Summary() docSummary {
	return docSummary{Waste: true, Muted: !p.Waste.VoidedAt.IsZero(), Currency: p.CurrencyCode(), Total: p.Total()}
}

// showWaste shows the receipt of the waste in the path, laid out for 58 mm
// paper when the address says paper=58.
func (s *site) showWaste(w http.ResponseWriter, r *http.Request) {
	id, ok := s.wasteID(w, r)
	if !ok {
		return
	}
	waste, err := s.wastes.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoWaste) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := wastePage{viewer: viewerOf(r.Context()), Waste: waste, Is58: r.URL.Query().Get("paper") == "58"}
	if p.prices, _, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(wastePath(id))); ok {
		p.Toasts = []toast{{Text: re.message, Parts: re.parts, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// wasteID reads the waste ID in the path, answering 404 for one that cannot
// name a waste. Only the canonical form names one, as for saleID.
func (s *site) wasteID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return id, true
}
