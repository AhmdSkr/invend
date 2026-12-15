package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// wasteTable is the name of the paged waste table.
const wasteTable = "waste"

// wasteListPath is the waste list.
const wasteListPath = "/waste"

// wasteNumber is how a waste is named: its ID padded to four digits.
func wasteNumber(id int64) string { return fmt.Sprintf("#%04d", id) }

// wastePath is the page of the waste with the ID id.
func wastePath(id int64) string { return wasteListPath + "/" + strconv.FormatInt(id, 10) }

// wastesPage lists wastes, a page at a time, as Filter picks them. The filter
// is the sales list's, and its refusals are the same. Users are the choices
// of the made-by filter. Toasts say why a filter that could not be used was
// dropped. IsFragment says htmx asked for the results alone, which then carry
// the toasts out of band.
type wastesPage struct {
	viewer
	prices
	Rows       []ledger.WasteRow
	Pager      pager
	Filter     purchaseFilter
	Users      []choice
	Toasts     []toast
	IsFragment bool
}

func (wastesPage) templateName() string { return "waste-list" }
func (wastesPage) Title() string        { return "Waste" }
func (wastesPage) Section() string      { return "waste" }

// IsFiltered says the list is narrowed.
func (p wastesPage) IsFiltered() bool { return len(p.Filter.query()) > 0 }

// Badges are the filters in use, each with the link that drops it.
func (p wastesPage) Badges() []filterBadge { return p.Filter.badges(wasteListPath, "waste", p.Users) }

// BadgeRow is the filters in use, as the shared badges row shows them.
func (p wastesPage) BadgeRow() filterBadges {
	return filterBadges{Badges: p.Badges(), ClearHref: wasteListPath}
}

// wasteListRow is one waste as the list shows it. Note is the first line of
// its note and FullNote all of it. Cost is what the goods cost, which a waste
// shows. VoidedAt is when a voided one was voided.
type wasteListRow struct {
	Number   string
	Href     string
	At       time.Time
	Note     string
	FullNote string
	Lines    int
	Cost     *shownPrice
	MadeBy   string
	IsVoided bool
	VoidedAt time.Time
}

// LinesText is the line count with its noun, "1 line" or "3 lines".
func (r wasteListRow) LinesText() string {
	if r.Lines == 1 {
		return "1 line"
	}
	return strconv.Itoa(r.Lines) + " lines"
}

// wasteListTable is the results of the list: the currency code of the cost
// heading (empty while no currency is set), the rows, and the sentence an
// empty list says. IsEmpty says there is nothing to list at all, so the list
// offers a first waste.
type wasteListTable struct {
	CurrencyCode string
	Empty        string
	IsEmpty      bool
	Rows         []wasteListRow
}

// firstLine is the first line of a note.
func firstLine(note string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(note), "\n")
	return strings.TrimSpace(line)
}

// Table is the waste results, as the list template shows them.
func (p wastesPage) Table() wasteListTable {
	rows := make([]wasteListRow, 0, len(p.Rows))
	for _, r := range p.Rows {
		rows = append(rows, wasteListRow{
			Number: wasteNumber(r.ID), Href: wastePath(r.ID), At: r.CreatedAt, Note: firstLine(r.Note),
			FullNote: r.Note, Lines: r.Lines, Cost: p.Money(r.TotalCost), MadeBy: r.MadeByName,
			IsVoided: !r.VoidedAt.IsZero(), VoidedAt: r.VoidedAt,
		})
	}
	empty := "No waste yet."
	if p.IsFiltered() {
		empty = "No waste matches this filter."
	}
	return wasteListTable{
		CurrencyCode: p.CurrencyCode(), Empty: empty, IsEmpty: len(rows) == 0 && !p.IsFiltered(), Rows: rows,
	}
}

// listWastes shows a page of the wastes the query picks, narrowed as the
// sales list is: q searches the note and the items' names, item narrows to an
// item's wastes (an SKU or a name), from and to are days in UTC, made_by is a
// user's ID and voided=include lists voided wastes too. htmx searching or
// turning pages gets the results alone. A filter that can't be used is
// dropped, and a toast says so.
func (s *site) listWastes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()
	p := wastesPage{viewer: viewerOf(ctx), IsFragment: wantsTable(r, wasteTable)}
	var err error
	if p.prices, _, err = s.readPrices(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	f, err := s.readPurchaseFilter(ctx, query, &p.Toasts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The first page is read straight away, as on the sales list: its count
	// places the pager for any other.
	rows, total, err := s.wastes.List(ctx, f.forLedger(), 0, tablePageSize)
	if errors.Is(err, ledger.ErrSearchTooLong) {
		p.Toasts = append(p.Toasts, toast{Text: purchasesSearchTooLong, IsError: true})
		f.Q = ""
		rows, total, err = s.wastes.List(ctx, f.forLedger(), 0, tablePageSize)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Filter = f
	// The pager's links are built from the filter as read, so a dropped
	// value is not carried to the next page.
	clean := f.query()
	if n := query.Get(pageParam(wasteTable)); n != "" {
		clean.Set(pageParam(wasteTable), n)
	}
	cleanReq := r.WithContext(ctx)
	cleanURL := *r.URL
	cleanURL.RawQuery = clean.Encode()
	cleanReq.URL = &cleanURL
	p.Pager = newPager(cleanReq, wasteTable, total)
	if p.Pager.Offset() > 0 {
		rows, _, err = s.wastes.List(ctx, f.forLedger(), p.Pager.Offset(), p.Pager.Limit())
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
	s.showTables(w, r, http.StatusOK, p, wasteTable)
}
