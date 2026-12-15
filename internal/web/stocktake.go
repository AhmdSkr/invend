package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// stocktakePage is the page of one stocktake: its receipt, which shows no
// cost. Is58 says it is laid out for 58 mm paper rather than 80 mm. Toasts say
// why a change to it was refused.
type stocktakePage struct {
	viewer
	Stocktake ledger.Stocktake
	Is58      bool
	Toasts    []toast
}

func (stocktakePage) templateName() string { return "stocktake" }
func (p stocktakePage) Title() string      { return "Stocktake " + stocktakeNumber(p.Stocktake.ID) }
func (stocktakePage) Section() string      { return "stocktakes" }

// Receipt is the live receipt, as the receipt partial draws it.
func (p stocktakePage) Receipt() stocktakeReceipt {
	return stocktakeReceipt{Stocktake: p.Stocktake, lines: heldStocktakeLines(p.Stocktake)}
}

// Crumbs is the trail above the receipt.
func (p stocktakePage) Crumbs() []docCrumb {
	return []docCrumb{
		{Label: "Stocktakes", Href: stocktakesPath},
		{Label: "Stocktake " + stocktakeNumber(p.Stocktake.ID)},
	}
}

// stocktakeReceipt is a stocktake's receipt as the receipt partial draws it.
// Version is the past version it shows, 0 for the live receipt, which alone
// leads to the history. lines are the lines the receipt shows. It holds no
// money: a stocktake shows no cost.
type stocktakeReceipt struct {
	Stocktake ledger.Stocktake
	Version   int64
	lines     []ledger.StocktakeLine
}

// heldStocktakeLines are the lines a live stocktake shows, in line order: the
// lines not removed, or for a voided stocktake the lines the void removed,
// which are the ones it held just before. A void removes them at its own
// version.
func heldStocktakeLines(s ledger.Stocktake) []ledger.StocktakeLine {
	lines := make([]ledger.StocktakeLine, 0, len(s.Lines))
	isVoided := !s.VoidedAt.IsZero()
	for _, l := range s.Lines {
		isShown := l.RemovedAt.IsZero()
		if isVoided {
			isShown = !l.RemovedAt.IsZero() && l.Version == s.Version
		}
		if isShown {
			lines = append(lines, l)
		}
	}
	return lines
}

// signedCount writes a change of count with its sign: +3, -2 and 0.
func signedCount(n int64) string {
	if n > 0 {
		return "+" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

// IsLive says this is the live receipt rather than a past version's.
func (p stocktakeReceipt) IsLive() bool { return p.Version == 0 }

// Number is the stocktake's number as the pages show it.
func (p stocktakeReceipt) Number() string { return stocktakeNumber(p.Stocktake.ID) }

// Lines are the lines the receipt shows.
func (p stocktakeReceipt) Lines() []ledger.StocktakeLine { return p.lines }

// Change is a line's change of count, signed.
func (p stocktakeReceipt) Change(l ledger.StocktakeLine) string { return signedCount(l.Change) }

// Header is the heading of the receipt: the live receipt leads to the
// history and, while the stocktake is live, to Edit and Void, or once voided
// to Restore. A past version offers Print alone.
func (p stocktakeReceipt) Header() docHeader {
	isVoided := !p.Stocktake.VoidedAt.IsZero()
	actions := &docActions{PrintID: "receipt-print"}
	if p.IsLive() {
		actions = &docActions{
			Base: stocktakePath(p.Stocktake.ID), PrintID: "receipt-print", CanEdit: !isVoided, CanVoid: !isVoided,
			CanRestore: isVoided, HasHistory: true, VoidDialog: "confirm-void", RestoreDialog: "confirm-restore",
		}
	}
	return docHeader{
		Kind: "Stocktake", Number: p.Number(), At: p.Stocktake.CreatedAt, MadeBy: p.Stocktake.MadeByName,
		IsVoided: isVoided, VoidedAt: p.Stocktake.VoidedAt, Version: p.Version, TitleInBar: true, Actions: actions,
	}
}

// Banner is the notice of a voided stocktake: who voided it and when.
func (p stocktakeReceipt) Banner() docBanner {
	return docBanner{Noun: "stocktake", VoidedAt: p.Stocktake.VoidedAt, VoidedBy: p.Stocktake.VoidedByName}
}

// Notes are the note, the only thing typed in beside the lines.
func (p stocktakeReceipt) Notes() docNotes { return docNotes{Note: p.Stocktake.Note} }

// DocLines are the lines the receipt shows, as the shared lines piece takes
// them: each with what was expected, what was counted and the change.
func (p stocktakeReceipt) DocLines() docLines {
	rows := make([]docLineRow, 0, len(p.lines))
	for _, l := range p.lines {
		rows = append(rows, docLineRow{
			Name: l.Name, SKU: l.SKU, Unit: l.Unit, Expected: l.Expected, Counted: l.Counted, ChangeText: signedCount(l.Change),
		})
	}
	return docLines{Stocktake: true, Muted: !p.Stocktake.VoidedAt.IsZero(), Rows: rows}
}

// showStocktake shows the page of the stocktake in the path, laid out for 58
// mm paper when the address says paper=58.
func (s *site) showStocktake(w http.ResponseWriter, r *http.Request) {
	id, ok := s.stocktakeID(w, r)
	if !ok {
		return
	}
	stocktake, err := s.stocktakes.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoStocktake) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := stocktakePage{viewer: viewerOf(r.Context()), Stocktake: stocktake, Is58: r.URL.Query().Get("paper") == "58"}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(stocktakePath(id))); ok {
		p.Toasts = []toast{{Text: re.message, Parts: re.parts, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// stocktakeID reads the stocktake ID in the path, answering 404 for one that
// cannot name a stocktake. Only the canonical form names one, as for wasteID.
func (s *site) stocktakeID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return id, true
}
