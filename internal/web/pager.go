package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// tablePageSize is how many rows a paged table shows at a time.
const tablePageSize = 20

// A paged table has a name, used three ways: its rows sit in a container with
// the id tableID(name), filled by a template of that same name, and its page
// number is the query parameter pageParam(name). The page template holds
//
//	<div id="table-<name>">{{template "table-<name>" .}}</div>
//
// and the "table-<name>" template ends with {{template "pager" <its pager>}}.
// A page can hold several tables, each turning its own pages. Names must be
// plain words: they become an element id and a query parameter.

func tableID(table string) string   { return "table-" + table }
func pageParam(table string) string { return table + ".page" }

// pager is one table's position, with everything the pager template draws.
type pager struct {
	Table string
	Page  int // 1-based, within 1..Last
	Last  int // 1 for an empty table
	Total int // rows in the whole table
	From  int // 1-based number of the first row shown; 0 when there are none
	To    int
	// PrevURL and NextURL are empty where there is nowhere to go.
	PrevURL string
	NextURL string
	// Pages is the numbered window, empty when one page holds every row.
	Pages []pageLink
}

// pageLink is one numbered button. Gap marks an ellipsis instead.
type pageLink struct {
	Number  int
	URL     string
	Current bool
	Gap     bool
}

// newPager places table, which has total rows, at the page r asks for. A
// missing, unreadable or below-1 page is the first; one past the end is the
// last. Every link keeps r's other query parameters, so turning one table's
// pages leaves the others where they are.
func newPager(r *http.Request, table string, total int) pager {
	total = max(total, 0)
	last := max(1, (total+tablePageSize-1)/tablePageSize)
	page := min(requestedPage(r, table), last)
	p := pager{
		Table: table,
		Page:  page,
		Last:  last,
		Total: total,
	}
	if total > 0 {
		p.From = p.Offset() + 1
		p.To = min(page*tablePageSize, total)
	}
	if page > 1 {
		p.PrevURL = pageURL(r, table, page-1)
	}
	if page < last {
		p.NextURL = pageURL(r, table, page+1)
	}
	if last > 1 {
		for _, n := range pageWindow(page, last) {
			if n == 0 {
				p.Pages = append(p.Pages, pageLink{Gap: true})
				continue
			}
			p.Pages = append(p.Pages, pageLink{Number: n, URL: pageURL(r, table, n), Current: n == page})
		}
	}
	return p
}

// Offset is how many rows come before this page, for the query that reads it.
func (p pager) Offset() int { return (p.Page - 1) * tablePageSize }

// Limit is how many rows the query that reads this page asks for.
func (p pager) Limit() int { return tablePageSize }

// ID is the id of the table's container, which also prefixes the ids of the
// pager's controls.
func (p pager) ID() string { return tableID(p.Table) }

// Target is the selector of the table's container, which htmx swaps.
func (p pager) Target() string { return "#" + p.ID() }

// requestedPage reads the page r asks for in table, 1 when it names none or
// none that can exist.
func requestedPage(r *http.Request, table string) int {
	n, err := strconv.Atoi(r.URL.Query().Get(pageParam(table)))
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// pageWindow lists the page numbers the pager shows: the first, the last, and
// two either side of the current one, with a 0 wherever numbers are skipped.
func pageWindow(current, last int) []int {
	numbers := []int{1}
	for n := max(2, current-2); n <= min(last-1, current+2); n++ {
		numbers = append(numbers, n)
	}
	if last > 1 {
		numbers = append(numbers, last)
	}
	window := make([]int, 0, len(numbers)+2)
	for i, n := range numbers {
		if i > 0 && n > numbers[i-1]+1 {
			window = append(window, 0)
		}
		window = append(window, n)
	}
	return window
}

// pageURL is r's URL showing page n of table, every other parameter kept.
// Page 1 is the default, so it drops the parameter.
func pageURL(r *http.Request, table string, n int) string {
	q := r.URL.Query()
	if n <= 1 {
		q.Del(pageParam(table))
	} else {
		q.Set(pageParam(table), strconv.Itoa(n))
	}
	dropEmpty(q)
	u := url.URL{Path: r.URL.Path, RawQuery: q.Encode()}
	return u.String()
}

// dropEmpty removes the parameters that carry nothing, such as a filter field
// sent empty, so a link built from a query does not repeat them.
func dropEmpty(q url.Values) {
	for k, vs := range q {
		empty := true
		for _, v := range vs {
			if strings.TrimSpace(v) != "" {
				empty = false
			}
		}
		if empty {
			delete(q, k)
		}
	}
}

// isHTMX reports whether r was sent by htmx rather than by the browser itself.
func isHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

// wantsTable reports whether r is htmx asking for just table's container, as
// the pager's links do.
func wantsTable(r *http.Request, table string) bool {
	return isHTMX(r) && r.Header.Get("HX-Target") == tableID(table)
}
