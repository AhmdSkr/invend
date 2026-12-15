package web

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// stocktakeTable is the name of the paged stocktake table.
const stocktakeTable = "stocktakes"

// stocktakeListPath is the stocktake list.
const stocktakeListPath = "/stocktakes"

// stocktakesPage lists stocktakes, a page at a time, as Filter picks them. The
// filter is the sales list's, and its refusals are the same. Users are the
// choices of the made-by filter. Toasts say why a filter that could not be
// used was dropped. IsFragment says htmx asked for the results alone, which
// then carry the toasts out of band.
type stocktakesPage struct {
	viewer
	Rows       []ledger.StocktakeRow
	Pager      pager
	Filter     purchaseFilter
	Users      []choice
	Toasts     []toast
	IsFragment bool
}

func (stocktakesPage) templateName() string { return "stocktake-list" }
func (stocktakesPage) Title() string        { return "Stocktakes" }
func (stocktakesPage) Section() string      { return "stocktakes" }

// IsFiltered says the list is narrowed.
func (p stocktakesPage) IsFiltered() bool { return len(p.Filter.query()) > 0 }

// Badges are the filters in use, each with the link that drops it.
func (p stocktakesPage) Badges() []filterBadge {
	return p.Filter.badges(stocktakeListPath, "stocktake", p.Users)
}

// BadgeRow is the filters in use, as the shared badges row shows them.
func (p stocktakesPage) BadgeRow() filterBadges {
	return filterBadges{Badges: p.Badges(), ClearHref: stocktakeListPath}
}

// stocktakeListRow is one stocktake as the list shows it. Note is the first
// line of its note and FullNote all of it. VoidedAt is when a voided one was
// voided.
type stocktakeListRow struct {
	Number   string
	Href     string
	At       time.Time
	Note     string
	FullNote string
	Lines    int
	MadeBy   string
	IsVoided bool
	VoidedAt time.Time
}

// LinesText is the line count with its noun, "1 line" or "3 lines".
func (r stocktakeListRow) LinesText() string {
	if r.Lines == 1 {
		return "1 line"
	}
	return strconv.Itoa(r.Lines) + " lines"
}

// stocktakeListTable is the results of the list: the rows, and the sentence
// an empty list says. IsEmpty says there is nothing to list at all, so the
// list offers a first stocktake.
type stocktakeListTable struct {
	Empty   string
	IsEmpty bool
	Rows    []stocktakeListRow
}

// Table is the stocktake results, as the list template shows them.
func (p stocktakesPage) Table() stocktakeListTable {
	rows := make([]stocktakeListRow, 0, len(p.Rows))
	for _, r := range p.Rows {
		rows = append(rows, stocktakeListRow{
			Number:   stocktakeNumber(r.ID),
			Href:     stocktakePath(r.ID),
			At:       r.CreatedAt,
			Note:     firstLine(r.Note),
			FullNote: r.Note,
			Lines:    r.Lines,
			MadeBy:   r.MadeByName,
			IsVoided: !r.VoidedAt.IsZero(),
			VoidedAt: r.VoidedAt,
		})
	}
	empty := "No stocktakes yet."
	if p.IsFiltered() {
		empty = "No stocktakes match this filter."
	}
	return stocktakeListTable{Empty: empty, IsEmpty: len(rows) == 0 && !p.IsFiltered(), Rows: rows}
}

// listStocktakes shows a page of the stocktakes the query picks, narrowed as
// the waste list is: q searches the note and the items' names, item narrows to
// an item's stocktakes (an SKU or a name), from and to are days in UTC, made_by
// is a user's ID and voided=include lists voided stocktakes too. htmx searching
// or turning pages gets the results alone. A filter that can't be used is
// dropped, and a toast says so.
func (s *site) listStocktakes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()
	p := stocktakesPage{viewer: viewerOf(ctx), IsFragment: wantsTable(r, stocktakeTable)}
	f, err := s.readPurchaseFilter(ctx, query, &p.Toasts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The first page is read straight away, as on the waste list: its count
	// places the pager for any other.
	rows, total, err := s.stocktakes.List(ctx, f.forLedger(), 0, tablePageSize)
	if errors.Is(err, ledger.ErrSearchTooLong) {
		p.Toasts = append(p.Toasts, toast{Text: purchasesSearchTooLong, IsError: true})
		f.Q = ""
		rows, total, err = s.stocktakes.List(ctx, f.forLedger(), 0, tablePageSize)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Filter = f
	// The pager's links are built from the filter as read, so a dropped
	// value is not carried to the next page.
	clean := f.query()
	if n := query.Get(pageParam(stocktakeTable)); n != "" {
		clean.Set(pageParam(stocktakeTable), n)
	}
	cleanReq := r.WithContext(ctx)
	cleanURL := *r.URL
	cleanURL.RawQuery = clean.Encode()
	cleanReq.URL = &cleanURL
	p.Pager = newPager(cleanReq, stocktakeTable, total)
	if p.Pager.Offset() > 0 {
		rows, _, err = s.stocktakes.List(ctx, f.forLedger(), p.Pager.Offset(), p.Pager.Limit())
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	p.Rows = rows
	users, err := s.users.All(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Users = userChoices(users, f.MadeBy)
	s.showTables(w, r, http.StatusOK, p, stocktakeTable)
}
