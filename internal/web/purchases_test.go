package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// buy makes a purchase straight through the ledger as who and returns it.
func (s *testSite) buy(t *testing.T, who audit.Actor, in ledger.NewPurchase) ledger.Purchase {
	t.Helper()
	made, _, err := s.purchases.Create(t.Context(), who, "", in)
	if err != nil {
		t.Fatalf("create purchase: %v", err)
	}
	return made
}

// line is a line of one unit of item at cost.
func line(item catalog.Item, quantity int64, cost string) ledger.NewLine {
	return ledger.NewLine{ItemID: item.ID, Quantity: quantity, UnitCost: cost}
}

// userActor is an actor who acts as the user called name.
func (s *testSite) userActor(t *testing.T, name string) audit.Actor {
	t.Helper()
	who := s.actor(t)
	if err := s.db.QueryRowContext(t.Context(), "SELECT id FROM users WHERE name = ?", name).Scan(&who.UserID); err != nil {
		t.Fatalf("find user %q: %v", name, err)
	}
	return who
}

// moveTo gives the purchase the creation time at.
func (s *testSite) moveTo(t *testing.T, id int64, at time.Time) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(),
		"UPDATE purchases SET created_at = ?, version = version + 1 WHERE id = ?", at.UnixMilli(), id); err != nil {
		t.Fatal(err)
	}
}

// void marks the purchase voided.
func (s *testSite) void(t *testing.T, id int64) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(),
		"UPDATE purchases SET voided_at = ?, version = version + 1 WHERE id = ?", time.Now().UnixMilli(), id); err != nil {
		t.Fatal(err)
	}
}

// getPurchasesHTMX asks for the purchases results as htmx searching or
// turning pages does.
func (s *testSite) getPurchasesHTMX(t *testing.T, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-purchases")
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

// listed finds the IDs of the purchases a list shows, in order.
func listed(body string) []string {
	var ids []string
	for _, m := range regexp.MustCompile(`<td class="whitespace-nowrap"><div class="flex items-center gap-2"><a href="/purchases/(\d+)" class="link`).FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

func TestThePurchasesEntryIsInTheSidebarForEveryone(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	entry := `<li><a href="/purchases" class="is-drawer-close:tooltip is-drawer-close:tooltip-right`
	for name, token := range map[string]string{"root": root, "clerk": clerk} {
		t.Run(name, func(t *testing.T) {
			if body := s.do(t, http.MethodGet, "/", nil, token).Body.String(); !strings.Contains(body, entry+`" data-tip="Purchases">`) {
				t.Error("home has no inactive Purchases entry")
			}
			if body := s.do(t, http.MethodGet, "/purchases", nil, token).Body.String(); !strings.Contains(body, entry+` menu-active" data-tip="Purchases">`) {
				t.Error("the purchases page does not mark its entry active")
			}
			if body := s.do(t, http.MethodGet, "/items", nil, token).Body.String(); strings.Contains(body, entry+` menu-active"`) {
				t.Error("the items page marks the Purchases entry active")
			}
		})
	}
}

func TestThePurchasesListIsForSignedInUsers(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	for _, target := range []string{"/purchases", "/purchases/1"} {
		if rec := s.do(t, http.MethodGet, target, nil, ""); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sign-in" {
			t.Errorf("GET %s signed out = %d to %q, want 303 to /sign-in", target, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestThePurchasesListShowsPurchasesNewestFirstAndPages(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	for range 22 {
		s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 2, "1.50")}})
	}

	rec := s.do(t, http.MethodGet, "/purchases", nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /purchases = %d", rec.Code)
	}
	ids := listed(body)
	if len(ids) != 20 || ids[0] != "22" || ids[19] != "3" {
		t.Errorf("first page lists %v, want 22 down to 3", ids)
	}
	for _, want := range []string{"Showing 1–20 of 22", `href="/purchases/new"`, `name="q"`, ">Purchase&nbsp;#0022</a>", "<bdi>$</bdi>&nbsp;3.00", `tabular-nums">1</td>`, "Total (USD)"} {
		if !strings.Contains(body, want) {
			t.Errorf("first page is missing %q", want)
		}
	}
	if !strings.Contains(body, `<time datetime="`) || !strings.Contains(body, "UTC</time>") {
		t.Error("the date is not a UTC time for the script to localize")
	}

	t.Run("second page", func(t *testing.T) {
		ids := listed(s.do(t, http.MethodGet, "/purchases?purchases.page=2", nil, root).Body.String())
		if len(ids) != 2 || ids[0] != "2" || ids[1] != "1" {
			t.Errorf("second page lists %v, want 2 and 1", ids)
		}
	})
	t.Run("htmx gets only the results", func(t *testing.T) {
		rec := s.getPurchasesHTMX(t, "/purchases?purchases.page=2", root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Contains(body, "<html") || strings.Contains(body, `id="table-purchases"`) || strings.Contains(body, `name="q"`) {
			t.Fatalf("got %d %q, want the results alone, without the search box", rec.Code, body)
		}
		if !strings.Contains(body, "Showing 21–22 of 22") || !strings.Contains(body, `<div id="purchases-toasts" hx-swap-oob="true">`) {
			t.Error("the fragment is not the second page with the toasts out of band")
		}
		if vary := rec.Header().Values("Vary"); !strings.Contains(strings.Join(vary, ","), "HX-Request") {
			t.Errorf("Vary = %v, want HX-Request", vary)
		}
	})
	t.Run("a page past the end shows the last", func(t *testing.T) {
		if body := s.do(t, http.MethodGet, "/purchases?purchases.page=9", nil, root).Body.String(); !strings.Contains(body, "Showing 21–22 of 22") {
			t.Error("a page past the end is not the last")
		}
	})
}

func TestAnEmptyPurchasesListSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	if body := s.do(t, http.MethodGet, "/purchases", nil, root).Body.String(); !strings.Contains(body, "No purchases yet.") {
		t.Error("an empty list does not say so")
	}
	if body := s.do(t, http.MethodGet, "/purchases?q=zzz", nil, root).Body.String(); !strings.Contains(body, "No purchases match this filter.") {
		t.Error("an empty filtered list does not say so")
	}
}

func TestThePurchasesListSearchesAndFilters(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.signInClerk(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP-1", Name: "Desk lamp"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	s.addItem(t, catalog.NewItem{SKU: "BLB-2", Name: "Bulb box"})
	day := func(d int) time.Time { return time.Date(2026, 3, d, 23, 30, 0, 0, time.UTC) }
	rootActor, clerkActor := s.actor(t), s.userActor(t, "clerk")

	p1 := s.buy(t, rootActor, ledger.NewPurchase{Supplier: "Acme", Reference: "INV-100", Lines: []ledger.NewLine{line(lamp, 1, "5")}})
	p2 := s.buy(t, clerkActor, ledger.NewPurchase{Supplier: "Bolt & Co", Lines: []ledger.NewLine{line(bulb, 1, "1")}})
	p3 := s.buy(t, rootActor, ledger.NewPurchase{Supplier: "100% Lamps", Lines: []ledger.NewLine{line(lamp, 1, "1"), line(bulb, 1, "1")}})
	p4 := s.buy(t, clerkActor, ledger.NewPurchase{Supplier: "Acme", Lines: []ledger.NewLine{line(bulb, 1, "1")}})
	s.moveTo(t, p1.ID, day(1))
	s.moveTo(t, p2.ID, day(2))
	s.moveTo(t, p3.ID, day(3))
	s.moveTo(t, p4.ID, day(4))
	s.void(t, p4.ID)
	userID := fmt.Sprint(clerkActor.UserID)

	tests := []struct {
		name  string
		query url.Values
		want  []int64 // newest first
	}{
		{name: "no filter hides voided", want: []int64{p3.ID, p2.ID, p1.ID}},
		{name: "voided included", query: url.Values{"voided": {"include"}}, want: []int64{p4.ID, p3.ID, p2.ID, p1.ID}},
		{name: "search ignores case", query: url.Values{"q": {"ACME"}}, want: []int64{p1.ID}},
		{name: "search matches the reference", query: url.Values{"q": {"inv-1"}}, want: []int64{p1.ID}},
		{name: "percent matches itself", query: url.Values{"q": {"100%"}}, want: []int64{p3.ID}},
		{name: "search matches an item's name", query: url.Values{"q": {"desk lamp"}}, want: []int64{p3.ID, p1.ID}},
		{name: "item by SKU", query: url.Values{"item": {"lmp-1"}}, want: []int64{p3.ID, p1.ID}},
		{name: "item by SKU beside others holding it", query: url.Values{"item": {"BLB"}}, want: []int64{p3.ID, p2.ID}},
		{name: "item by its only name", query: url.Values{"item": {"desk"}}, want: []int64{p3.ID, p1.ID}},
		{name: "made by", query: url.Values{"made_by": {userID}}, want: []int64{p2.ID}},
		{name: "from a day, both ends included", query: url.Values{"from": {"2026-03-02"}, "to": {"2026-03-02"}}, want: []int64{p2.ID}},
		{name: "from only", query: url.Values{"from": {"2026-03-03"}}, want: []int64{p3.ID}},
		{name: "to only", query: url.Values{"to": {"2026-03-01"}}, want: []int64{p1.ID}},
		{name: "from after to lists nothing", query: url.Values{"from": {"2026-03-04"}, "to": {"2026-03-01"}}},
		{name: "combined", query: url.Values{"made_by": {fmt.Sprint(rootActor.UserID)}, "item": {"BLB"}, "voided": {"include"}}, want: []int64{p3.ID}},
		{name: "nothing matches", query: url.Values{"q": {"chair"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, "/purchases?"+tt.query.Encode(), nil, root)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || strings.Contains(body, toastStack) {
				t.Fatalf("got %d, toast shown = %v", rec.Code, strings.Contains(body, toastStack))
			}
			var want []string
			for _, id := range tt.want {
				want = append(want, fmt.Sprint(id))
			}
			if got := listed(body); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("lists %v, want %v", got, want)
			}
			if tt.want == nil && !strings.Contains(body, "No purchases match this filter.") {
				t.Error("an empty result does not say so")
			}
		})
	}
	t.Run("the form keeps what was asked", func(t *testing.T) {
		body := s.do(t, http.MethodGet, "/purchases?"+url.Values{
			"q": {"acme"}, "item": {"LMP-1"}, "from": {"2026-03-01"}, "to": {"2026-03-09"}, "made_by": {userID}, "voided": {"include"},
		}.Encode(), nil, root).Body.String()
		for _, want := range []string{
			`name="q" value="acme"`, `name="item" value="LMP-1"`, `name="from" value="2026-03-01"`, `name="to" value="2026-03-09"`,
			`<option value="` + userID + `" selected>clerk</option>`, `name="voided" value="include" checked`, "Showing:",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the page is missing %q", want)
			}
		}
	})
}

func TestAVoidedPurchaseIsStruckThrough(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "1")}})
	voided := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "1")}})
	s.void(t, voided.ID)

	body := s.do(t, http.MethodGet, "/purchases?voided=include", nil, root).Body.String()
	rows := regexp.MustCompile(`(?s)<tr class="row-hover[^"]*">.*?</tr>`).FindAllString(body, -1)
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2", len(rows))
	}
	for _, row := range rows {
		isVoided := strings.Contains(row, fmt.Sprintf(`href="/purchases/%d"`, voided.ID))
		if got := strings.Contains(row, "line-through"); got != isVoided {
			t.Errorf("struck through = %v, want %v: %s", got, isVoided, row)
		}
		if got := strings.Contains(row, ">Voided</span>"); got != isVoided {
			t.Errorf("says voided = %v, want %v", got, isVoided)
		}
	}
}

func TestAFilterThatCannotBeUsedIsDroppedWithAToast(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	s.addItem(t, catalog.NewItem{SKU: "BLB-2", Name: "Bulb box"})
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	for range 21 {
		s.buy(t, s.actor(t), ledger.NewPurchase{Supplier: "Acme", Lines: []ledger.NewLine{line(lamp, 1, "1")}})
	}

	tests := []struct {
		name    string
		query   url.Values
		message string
	}{
		{"a From that is not a date", url.Values{"from": {"yesterday"}}, purchasesFromUnread},
		{"a To that is not a real day", url.Values{"to": {"2026-02-30"}}, purchasesToUnread},
		{"a made-by that is not an ID", url.Values{"made_by": {"clerk"}}, purchasesMadeByUnread},
		{"an item that matches nothing", url.Values{"item": {"chair"}}, purchasesItemNone},
		{"an item that matches several", url.Values{"item": {"bul"}}, purchasesItemMany},
		{"an item over 200 characters", url.Values{"item": {strings.Repeat("a", 201)}}, purchasesItemTooLong},
		{"a search over 200 characters", url.Values{"q": {strings.Repeat("a", 201)}}, purchasesSearchTooLong},
	}
	for _, tt := range tests {
		target := "/purchases?" + tt.query.Encode()
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"page": s.do(t, http.MethodGet, target, nil, root),
			"htmx": s.getPurchasesHTMX(t, target, root),
		} {
			t.Run(tt.name+" "+name, func(t *testing.T) {
				body := rec.Body.String()
				_, toasts, ok := strings.Cut(body, toastStack)
				if rec.Code != http.StatusOK || !ok || !strings.Contains(toasts, tt.message) {
					t.Fatalf("want a toast saying %q, got %d: %s", tt.message, rec.Code, body)
				}
				if len(listed(body)) != 20 || !strings.Contains(body, "Showing 1–20 of 21") {
					t.Error("the list is not shown unfiltered")
				}
				// The pager does not carry the dropped value to the next page.
				for key := range tt.query {
					if strings.Contains(body, `href="/purchases?`+key+`=`) || strings.Contains(body, `&amp;`+key+`=`) {
						t.Errorf("a pager link carries the dropped %s", key)
					}
				}
			})
		}
	}
	t.Run("a good filter shows no toast", func(t *testing.T) {
		q := url.Values{"from": {"2026-03-01"}, "to": {"2026-12-31"}, "item": {"lmp"}, "q": {strings.Repeat("a", 200)}}
		if body := s.do(t, http.MethodGet, "/purchases?"+q.Encode(), nil, root).Body.String(); strings.Contains(body, toastStack) {
			t.Error("a usable filter was refused")
		}
	})
}

func TestThePurchasesPagerKeepsTheFilter(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	for range 21 {
		s.buy(t, s.actor(t), ledger.NewPurchase{Supplier: "Acme", Lines: []ledger.NewLine{line(item, 1, "1")}})
	}
	body := s.do(t, http.MethodGet, "/purchases?q=acme&item=LMP&voided=include", nil, root).Body.String()
	if !strings.Contains(body, `href="/purchases?item=LMP&amp;purchases.page=2&amp;q=acme&amp;voided=include"`) {
		t.Errorf("the next page's link does not keep the filter: %s", body)
	}
}

func TestAnUnfilteredPurchasesListHasNoBadgesRow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.do(t, http.MethodGet, "/purchases", nil, root).Body.String()
	if !strings.Contains(body, `<div id="purchases-badges" class="contents"></div>`) || strings.Contains(body, "Showing:") {
		t.Errorf("an unfiltered list has a badges row: %s", body)
	}
	body = s.do(t, http.MethodGet, "/purchases?q=acme", nil, root).Body.String()
	if !strings.Contains(body, "Showing:") || !strings.Contains(body, `<a href="/purchases" class="btn btn-ghost btn-sm max-md:btn-md">Clear all</a>`) {
		t.Errorf("a filtered list has no badges row: %s", body)
	}
}

// The filter bar is the audit's: the same bar, and a label chip on the search.
func TestThePurchasesFilterIsTheAuditsBar(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.do(t, http.MethodGet, "/purchases", nil, root).Body.String()
	for _, want := range []string{
		`role="search" class="flex flex-wrap items-center gap-2 px-4 py-3 border-y border-base-300 bg-base-200/40"`,
		`<label class="input input-sm max-md:input-md max-md:min-h-10 w-full sm:w-80"><span class="label">Search</span>`,
		"The two dates are days in UTC",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	if strings.Contains(body, "purchases-clear") {
		t.Error("the page still has the old Clear")
	}
}

// The two dates share one flex item, so they wrap together and never leave
// the To alone on a row; the controls stack full width on a phone. The search
// placeholder is short enough for its box and the full text stays on the
// title and the aria-label.
func TestThePurchasesFilterKeepsItsDatesTogether(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.do(t, http.MethodGet, "/purchases", nil, root).Body.String()
	for _, want := range []string{
		`<div class="flex w-full flex-col gap-2 sm:w-auto sm:flex-row" data-dates>`,
		`<label class="input input-sm max-md:input-md max-md:min-h-10 w-full sm:w-52"><span class="label">From</span>`,
		`<label class="input input-sm max-md:input-md max-md:min-h-10 w-full sm:w-52"><span class="label">To</span>`,
		`<label class="input input-sm max-md:input-md max-md:min-h-10 w-full sm:w-44"><span class="label">Item</span>`,
		`<label class="select select-sm max-md:select-md max-md:min-h-10 w-full sm:w-44"><span class="label">Made by</span>`,
		`placeholder="Note, supplier, reference or item"`,
		`title="Search note, supplier, reference or item" aria-label="Search note, supplier, reference or item"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	dates, _, _ := strings.Cut(strings.SplitN(body, "data-dates>", 2)[1], "</div>")
	if !strings.Contains(dates, `id="purchases-from"`) || !strings.Contains(dates, `id="purchases-to"`) {
		t.Errorf("the dates are not in one group: %s", dates)
	}
	css := string(embeddedFile(t, "app.css"))
	for _, want := range []string{`.sm\:w-40{`, `.sm\:w-44{`, `.sm\:w-80{`, `.sm\:w-auto{`, `.sm\:flex-row{`} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css has no %s", want)
		}
	}
}

// Each badge links to the list without its own filter, keeping the others.
func TestThePurchasesBadgesEachDropOnlyTheirFilter(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.signInClerk(t)
	s.addItem(t, catalog.NewItem{SKU: "LMP-1", Name: "Desk lamp"})
	userID := fmt.Sprint(s.userActor(t, "clerk").UserID)
	all := url.Values{
		"q": {"acme"}, "item": {"LMP-1"}, "made_by": {userID}, "from": {"2026-03-01"}, "to": {"2026-03-09"}, "voided": {"include"},
	}
	badge := func(drop, control, label, value string) string {
		rest := url.Values{}
		for k, v := range all {
			if k != drop {
				rest[k] = v
			}
		}
		return `<a href="/purchases?` + strings.ReplaceAll(rest.Encode(), "&", "&amp;") + `" data-filter-control="purchases-` + control + `" class="badge badge-soft badge-neutral h-auto py-1 gap-1.5 hover:bg-base-300" aria-label="Remove filter: ` + label + " " + value + `">`
	}
	body := s.do(t, http.MethodGet, "/purchases?"+all.Encode(), nil, root).Body.String()
	for _, want := range []string{
		"Showing:",
		badge("q", "q", "Search", "acme"), badge("item", "item", "Item", "LMP-1"), badge("made_by", "made-by", "Made by", "clerk"),
		badge("from", "from", "From", "2026-03-01"), badge("to", "to", "To", "2026-03-09"), badge("voided", "voided", "Voided", "included"),
		`<a href="/purchases" class="btn btn-ghost btn-sm max-md:btn-md">Clear all</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	if got := strings.Count(body, `aria-label="Remove filter:`); got != 6 {
		t.Errorf("%d badges, want 6", got)
	}
	// Alone, a badge links to the plain list.
	body = s.do(t, http.MethodGet, "/purchases?voided=include", nil, root).Body.String()
	if !strings.Contains(body, `<a href="/purchases" data-filter-control="purchases-voided" class="badge badge-soft`) || strings.Count(body, `aria-label="Remove filter:`) != 1 {
		t.Errorf("a lone badge does not link to the plain list: %s", body)
	}
	// A user nobody has that ID is named by the ID.
	body = s.do(t, http.MethodGet, "/purchases?made_by=77", nil, root).Body.String()
	if !strings.Contains(body, `aria-label="Remove filter: Made by user #77"`) {
		t.Errorf("an unknown user is not named by ID: %s", body)
	}
}

// The badges row follows a live search: the results htmx fetches put it in
// its place out of band while the list is filtered, and empty it when not.
func TestTheFragmentUpdatesThePurchasesBadges(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	const open = `<div id="purchases-badges" hx-swap-oob="innerHTML">`
	tests := []struct {
		name, target string
		filtered     bool
	}{
		{"a search", "/purchases?q=acme", true},
		{"voided included", "/purchases?voided=include", true},
		{"a date", "/purchases?from=2026-03-01", true},
		{"no filter", "/purchases", false},
		{"an empty filter", "/purchases?q=&item=&from=&to=&made_by=", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.getPurchasesHTMX(t, tt.target, root).Body.String()
			if !strings.Contains(body, open) {
				t.Fatalf("the fragment does not carry the badges holder: %s", body)
			}
			if tt.filtered != strings.Contains(body, "Showing:") {
				t.Errorf("\"Showing:\" shown = %v, want %v", !tt.filtered, tt.filtered)
			}
			if !tt.filtered && !strings.Contains(body, open+`</div>`) {
				t.Errorf("the holder is not empty: %s", body)
			}
		})
	}
}

func TestTheReceiptShowsThePurchase(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.signInClerk(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP-1", Name: "Desk lamp"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	made := s.buy(t, s.userActor(t, "clerk"), ledger.NewPurchase{
		Supplier: "Acme", Reference: "INV-100", Note: "Delivered late",
		Lines: []ledger.NewLine{line(lamp, 3, "10.00"), line(bulb, 5, "0.50")},
	})
	// The item shows as it is now.
	if _, err := s.db.ExecContext(t.Context(), "UPDATE items SET name = 'Floor lamp', version = version + 1 WHERE id = ?", lamp.ID); err != nil {
		t.Fatal(err)
	}

	rec := s.do(t, http.MethodGet, fmt.Sprintf("/purchases/%d", made.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET receipt = %d", rec.Code)
	}
	for _, want := range []string{
		// The brand is kept for paper; the screen shows the bare number.
		`<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
		fmt.Sprintf(`<span class="sr-only print:not-sr-only">Purchase </span>#%04d</p>`, made.ID),
		fmt.Sprintf(`aria-label="Purchase #%04d"`, made.ID), fmt.Sprintf("<li>Purchase #%04d</li>", made.ID),
		`id="receipt-print" hidden class="btn btn-primary btn-sm gap-1.5"><span class="block size-4 shrink-0"><svg `,
		fmt.Sprintf("<title>Purchase #%04d · Invend</title>", made.ID),
		"Acme", "INV-100", "Delivered late", ">clerk</bdi>", `<time datetime="`,
		"LMP-1", "Floor lamp", "BLB", "Bulb",
		"<bdi>$</bdi>&nbsp;10.00", "<bdi>$</bdi>&nbsp;30.00", "<bdi>$</bdi>&nbsp;0.50", "<bdi>$</bdi>&nbsp;2.50", "<bdi>$</bdi>&nbsp;32.50",
		`id="receipt-print"`, "Print", `href="/purchases"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the receipt is missing %q", want)
		}
	}
	// The Print button leads the header's buttons, with the printer icon.
	_, btn, _ := strings.Cut(body, `<button type="button" id="receipt-print"`)
	if i := strings.Index(btn, "Print</button>"); i < 0 || !strings.Contains(btn[:i], `<path d="M6.72 13.829`) {
		t.Errorf("the Print button is not in the header with the printer icon: %.300q", btn)
	}
	if strings.Contains(body, "Desk lamp") {
		t.Error("the receipt shows the item's old name")
	}
	if strings.Contains(body, "Voided") {
		t.Error("a live purchase is marked voided")
	}
	if !strings.Contains(body, `<script src="/static/receipt-print.`) {
		t.Error("the receipt does not load the Print script")
	}
	if strings.Contains(body, "onclick") || strings.Contains(body, "<style") {
		t.Error("the receipt has inline script or style")
	}
}

// The lines table is laid out as grids on a narrow screen, so its roles are
// spelled out, and the markup the print files style stays in place.
func TestTheReceiptKeepsItsTableRolesAndPrintHooks(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	withNote := s.buy(t, s.actor(t), ledger.NewPurchase{Note: "Back door", Lines: []ledger.NewLine{line(item, 2, "3")}})
	noNote := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "3")}})

	get := func(id int64) string {
		return s.do(t, http.MethodGet, fmt.Sprintf("/purchases/%d", id), nil, root).Body.String()
	}
	body := get(withNote.ID)
	for _, want := range []string{
		`<table class="receipt-lines table" role="table">`, `<thead class="bg-base-200/60 text-xs uppercase tracking-wide" role="rowgroup">`,
		`<tbody role="rowgroup">`, `<tfoot role="rowgroup">`, `<tr role="row">`, `<tr role="row" class="receipt-total font-semibold">`,
		`<th scope="col" role="columnheader">SKU</th>`, `<td role="cell" class="line-sku font-mono min-w-0 whitespace-normal wrap-anywhere">`, `<td role="cell" class="line-name min-w-0 whitespace-normal wrap-anywhere">`,
		`<td role="cell" class="line-qty text-right tabular-nums min-w-0 whitespace-normal wrap-anywhere">`, `<td role="cell" class="line-unit text-right tabular-nums">`,
		`<td role="cell" class="line-cost text-right tabular-nums">`, `<th role="rowheader" colspan="4" class="text-right">Total (USD)</th>`,
		`<th scope="col" role="columnheader" class="text-right">Unit cost (USD)</th>`,
		`class="receipt card`, `class="card-body gap-4"`, `class="receipt-meta `, `class="receipt-note flex`, `<bdi dir="auto">LMP</bdi>`, `<bdi dir="auto">Desk lamp</bdi>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the receipt is missing %q", want)
		}
	}
	if strings.Contains(get(noNote.ID), "receipt-note") {
		t.Error("a receipt with no note has a note box")
	}
}

// Every rule the receipt page gets for the screen sits inside a screen media
// block, so the print sheets, which style the same markup, never meet it.
func TestTheReceiptScreenRulesAreScreenOnly(t *testing.T) {
	t.Parallel()
	css := string(embeddedFile(t, "app.css"))
	var open []string // the preludes of the blocks around the scan
	start, seen := 0, 0
	for i := 0; i < len(css); i++ {
		switch css[i] {
		case '{':
			open = append(open, strings.TrimSpace(css[start:i]))
			start = i + 1
		case '}', ';':
			if css[i] == '}' && len(open) > 0 {
				open = open[:len(open)-1]
			}
			start = i + 1
		case '.':
			if !strings.HasPrefix(css[i:], ".receipt") {
				continue
			}
			seen++
			if len(open) == 0 || !strings.HasPrefix(open[0], "@media screen") {
				t.Fatalf("a receipt rule is outside a screen media block, near %q", css[i:min(len(css), i+60)])
			}
		}
	}
	if seen == 0 {
		t.Error("app.css has no receipt rules")
	}
}

// On a narrow screen the total row is a flex row of two tinted cells. They
// stretch to one height and share a line height, so the band has no step
// between the label and the amount.
func TestTheReceiptTotalIsOneBandOnANarrowScreen(t *testing.T) {
	t.Parallel()
	css := string(embeddedFile(t, "app.css"))
	_, narrow, ok := strings.Cut(css, "@media screen and (max-width:39.99rem){")
	if !ok {
		t.Fatal("app.css has no narrow receipt block")
	}
	narrow, _, _ = strings.Cut(narrow, "@media screen and (min-width:40rem)")
	row := regexp.MustCompile(`\.receipt-lines tfoot tr\{([^}]*)\}`).FindStringSubmatch(narrow)
	if row == nil || !strings.Contains(row[1], "display:flex") || !strings.Contains(row[1], "align-items:stretch") {
		t.Errorf("the narrow total row does not stretch its cells: %v", row)
	}
	label := regexp.MustCompile(`\.receipt-lines tfoot th\{([^}]*)\}`).FindStringSubmatch(narrow)
	if label == nil || !strings.Contains(label[1], "line-height:2rem") {
		t.Errorf("the narrow total label does not share the amount's line height: %v", label)
	}
}

func TestTheReceiptEscapesWhatUsersWrote(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "HOS", Name: hostile})
	made := s.buy(t, s.actor(t), ledger.NewPurchase{Supplier: hostile, Reference: hostile, Note: hostile, Lines: []ledger.NewLine{line(item, 1, "1")}})
	for _, target := range []string{fmt.Sprintf("/purchases/%d", made.ID), "/purchases"} {
		t.Run(target, func(t *testing.T) {
			body := s.do(t, http.MethodGet, target, nil, root).Body.String()
			if strings.Contains(body, "<script>alert") || strings.Contains(body, "<style>") {
				t.Error("hostile text is not escaped")
			}
			if !strings.Contains(body, `<bdi dir="auto">&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;&lt;style&gt;</bdi>`) {
				t.Error("hostile text is not isolated in <bdi dir=\"auto\">")
			}
		})
	}
}

func TestAVoidedReceiptSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	made := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "1")}})
	s.void(t, made.ID)
	if body := s.do(t, http.MethodGet, fmt.Sprintf("/purchases/%d", made.ID), nil, root).Body.String(); !strings.Contains(body, "Voided") {
		t.Error("a voided receipt does not say so")
	}
}

func TestTheReceiptWithNoMakerShowsADash(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	if _, err := s.db.ExecContext(t.Context(), "INSERT INTO purchases (id, version, created_at, updated_at) VALUES (40, 1, 5, 5)"); err != nil {
		t.Fatal(err)
	}
	body := s.do(t, http.MethodGet, "/purchases/40", nil, root).Body.String()
	if !strings.Contains(body, `<dt class="opacity-60">Made by</dt><dd class="text-right wrap-anywhere min-w-0">—</dd>`) {
		t.Error("a receipt with no maker does not show a dash")
	}
}

func TestReceiptsThatDoNotExistAreNotFound(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	for _, target := range []string{"/purchases/999", "/purchases/abc", "/purchases/007", "/purchases/0", "/purchases/-1", "/purchases/new/other", "/purchases/99999999999999999999"} {
		t.Run(target, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, target, nil, root)
			if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), noSuchPage) {
				t.Errorf("GET %s = %d, want the not-found page", target, rec.Code)
			}
		})
	}
}

func TestThePaperPicksThePrintStylesheet(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	made := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "1")}})
	base := fmt.Sprintf("/purchases/%d", made.ID)

	tests := []struct {
		name   string
		target string
		is58   bool
	}{
		{"no paper is 80 mm", base, false},
		{"paper 80 is 80 mm", base + "?paper=80", false},
		{"an unknown paper is 80 mm", base + "?paper=70", false},
		{"paper 58", base + "?paper=58", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, tt.target, nil, root).Body.String()
			if !regexp.MustCompile(`<link rel="stylesheet" media="print" href="/static/receipt-print\.[0-9a-f]{12}\.css">`).MatchString(body) {
				t.Error("the receipt does not link the print stylesheet")
			}
			if got := strings.Contains(body, `href="/static/receipt-print-58.`); got != tt.is58 {
				t.Errorf("links the 58 mm file = %v, want %v", got, tt.is58)
			}
			if i, j := strings.Index(body, "receipt-print-58."), strings.Index(body, `href="/static/receipt-print.`); tt.is58 && i < j {
				t.Error("the 58 mm file comes before the 80 mm one it overrides")
			}
		})
	}
}

// The print files are inspected, as a print preview cannot run here: each
// sets its paper, black on white, and hides everything outside the receipt.
func TestThePrintFilesSuitThermalPaper(t *testing.T) {
	t.Parallel()
	base := string(embeddedFile(t, "receipt-print.css"))
	narrow := string(embeddedFile(t, "receipt-print-58.css"))
	for _, want := range []string{"size: 80mm 297mm", "margin: 0", ".navbar", ".drawer-side", "footer", ".no-print", "display: none !important", "color: #000 !important", "background: #fff !important"} {
		if !strings.Contains(base, want) {
			t.Errorf("receipt-print.css is missing %q", want)
		}
	}
	if !strings.Contains(narrow, "size: 58mm 297mm") {
		t.Error("receipt-print-58.css does not set 58 mm paper")
	}
	for name, css := range map[string]string{"receipt-print.css": base, "receipt-print-58.css": narrow} {
		for _, banned := range []string{"@import", "url(", "@media"} {
			if strings.Contains(css, banned) {
				t.Errorf("%s uses %s", name, banned)
			}
		}
	}
	js := string(embeddedFile(t, "receipt-print.js"))
	for _, want := range []string{`getElementById("receipt-print")`, "button.hidden = false", "window.print()"} {
		if !strings.Contains(js, want) {
			t.Errorf("receipt-print.js is missing %q", want)
		}
	}
}

func TestPurchaseNumber(t *testing.T) {
	t.Parallel()
	for id, want := range map[int64]string{1: "#0001", 7: "#0007", 9999: "#9999", 12345: "#12345"} {
		if got := purchaseNumber(id); got != want {
			t.Errorf("purchaseNumber(%d) = %q, want %q", id, got, want)
		}
	}
}

// quantityCells finds the quantity cells of a receipt's lines.
func quantityCells(body string) []string {
	var cells []string
	for _, m := range regexp.MustCompile(`(?s)<td role="cell" class="line-qty[^"]*">(.*?)</td>`).FindAllStringSubmatch(body, -1) {
		cells = append(cells, m[1])
	}
	return cells
}

func TestTheReceiptShowsEachLinesUnitBesideItsQuantity(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	odd := s.addItem(t, catalog.NewItem{SKU: "ODD", Name: "Odd", Unit: `<i>"&`})
	made := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00"), line(odd, 2, "1")}})

	for _, target := range []string{"", "?paper=58"} {
		t.Run("paper"+target, func(t *testing.T) {
			body := s.do(t, http.MethodGet, fmt.Sprintf("/purchases/%d%s", made.ID, target), nil, root).Body.String()
			cells := quantityCells(body)
			if len(cells) != 2 {
				t.Fatalf("quantity cells = %q, want 2", cells)
			}
			if !strings.HasPrefix(cells[0], "3&nbsp;<span") || !strings.Contains(cells[0], `<bdi dir="auto">pcs</bdi></span>`) {
				t.Errorf("a line with a unit shows %q, want 3 then pcs", cells[0])
			}
			for _, boxed := range []string{"max-w-40", "inline-block"} {
				if strings.Contains(cells[0], boxed) {
					t.Errorf("the unit is boxed apart from its quantity by %s: %q", boxed, cells[0])
				}
			}
			if !strings.Contains(cells[1], `<bdi dir="auto">&lt;i&gt;&#34;&amp;</bdi>`) || strings.Contains(body, `<i>"&`) {
				t.Errorf("a unit with markup shows %q, want it escaped", cells[1])
			}
		})
	}
}

// Nothing on a receipt may be wider than its paper, so every text a user
// wrote (unbroken, as the longest each field allows) is in an element that
// breaks anywhere and may shrink, and that wraps though a table cell would
// not. The rules are in the stylesheet, which the receipt loads for print too.
func TestEveryTextOnTheReceiptWrapsAnywhere(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.signInClerk(t)
	sku, name, unit := strings.Repeat("S", 64), strings.Repeat("N", 200), strings.Repeat("U", 50)
	supplier, reference, note := strings.Repeat("P", 200), strings.Repeat("R", 100), strings.Repeat("T", 500)
	item := s.addItem(t, catalog.NewItem{SKU: sku, Name: name, Unit: unit})
	made := s.buy(t, s.userActor(t, "clerk"), ledger.NewPurchase{
		Supplier: supplier, Reference: reference, Note: note, Lines: []ledger.NewLine{line(item, 2, "3")},
	})

	// The class list of the cell or box that holds text.
	holder := regexp.MustCompile(`<(?:td|dd|span)[^>]* class="([^"]*)"[^>]*>(?:<bdi dir="auto">)?$`)
	classesOf := func(t *testing.T, body, text string) []string {
		t.Helper()
		// The paper layout is the one that carries the print classes.
		_, body, _ = strings.Cut(body, `<article class="receipt card`)
		i := strings.Index(body, text)
		if i < 0 {
			t.Fatalf("the receipt does not show %.10s…", text)
		}
		m := holder.FindStringSubmatch(body[max(0, i-300):i])
		if m == nil {
			t.Fatalf("no element holds %.10s…", text)
		}
		return strings.Fields(m[1])
	}
	for _, paper := range []string{"", "?paper=58"} {
		t.Run("paper"+paper, func(t *testing.T) {
			body := s.do(t, http.MethodGet, fmt.Sprintf("/purchases/%d%s", made.ID, paper), nil, root).Body.String()
			for _, c := range []struct {
				what, text string
				want       []string
			}{
				{"the SKU", sku, []string{"wrap-anywhere", "whitespace-normal", "min-w-0"}},
				{"the name", name, []string{"wrap-anywhere", "whitespace-normal", "min-w-0"}},
				{"the unit", unit, []string{"wrap-anywhere", "whitespace-normal"}},
				{"the quantity cell", "2&nbsp;", []string{"line-qty", "wrap-anywhere", "whitespace-normal", "min-w-0"}},
				{"the supplier", supplier, []string{"wrap-anywhere", "min-w-0"}},
				{"the reference", reference, []string{"wrap-anywhere", "min-w-0"}},
				{"the note", note, []string{"wrap-anywhere", "min-w-0"}},
				{"the maker", "clerk", []string{"wrap-anywhere", "min-w-0"}},
			} {
				got := classesOf(t, body, c.text)
				for _, class := range c.want {
					if !slices.Contains(got, class) {
						t.Errorf("%s lacks %s, has %v", c.what, class, got)
					}
				}
				if c.what == "the unit" && (slices.Contains(got, "inline-block") || slices.Contains(got, "max-w-40")) {
					t.Errorf("the unit is boxed apart from its quantity: %v", got)
				}
				if slices.Contains(got, "truncate") || slices.Contains(got, "whitespace-nowrap") {
					t.Errorf("%s is cut short or kept on one line: %v", c.what, got)
				}
			}
			// The stylesheet that holds the rules is loaded whatever the media.
			if !regexp.MustCompile(`<link rel="stylesheet" href="/static/app\.[0-9a-f]{12}\.css">`).MatchString(body) {
				t.Error("the receipt does not load the stylesheet for every medium")
			}
		})
	}

	css := string(embeddedFile(t, "app.css"))
	for _, rule := range []string{".wrap-anywhere{overflow-wrap:anywhere}", ".whitespace-normal{white-space:normal}", ".min-w-0{min-width:0}"} {
		if !strings.Contains(css, rule) {
			t.Errorf("app.css has no %s", rule)
		}
	}
	_, narrow, _ := strings.Cut(css, "@media screen and (max-width:39.99rem){")
	narrow, _, _ = strings.Cut(narrow, "@media screen and (min-width:40rem)")
	if cells := regexp.MustCompile(`\.receipt-lines tbody :is\(td,th\)\{([^}]*)\}`).FindStringSubmatch(narrow); cells == nil || !strings.Contains(cells[1], "min-width:0") {
		t.Errorf("a cell of the narrow layout cannot shrink: %v", cells)
	}
}

func TestThePurchasesListSaysLiveOrVoidedAndWhatWasReturned(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	plain := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "5.00")}})
	part := s.buy(t, s.actor(t), ledger.NewPurchase{Supplier: "Acme", Lines: []ledger.NewLine{line(item, 3, "10.00")}})
	s.returnGoods(t, part.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	full := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 2, "10.00")}})
	s.returnGoods(t, full.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	gone := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 4, "2.50")}})
	if _, err := s.purchases.Void(t.Context(), s.actor(t), gone.ID, gone.Version); err != nil {
		t.Fatal(err)
	}

	row := func(body string, id int64) string {
		t.Helper()
		_, rest, found := strings.Cut(body, `<td class="whitespace-nowrap"><div class="flex items-center gap-2"><a href="/purchases/`+strconv.FormatInt(id, 10)+`"`)
		if !found {
			t.Fatalf("purchase %d is not listed", id)
		}
		row, _, _ := strings.Cut(rest, "</tr>")
		return row
	}
	body := s.do(t, http.MethodGet, "/purchases?voided=include", nil, root).Body.String()
	for name, c := range map[string]struct {
		id          int64
		want, avoid []string
	}{
		"a live purchase":                     {plain.ID, []string{">Live</span>", "<bdi>$</bdi>&nbsp;5.00"}, []string{"Voided", "returned", "Fully"}},
		"a part returned purchase":            {part.ID, []string{">Live</span>", "<bdi>$</bdi>&nbsp;30.00", "&minus;&nbsp;<bdi>$</bdi>&nbsp;10.00 returned"}, []string{"Voided", "Fully returned"}},
		"a fully returned purchase":           {full.ID, []string{">Live</span>", ">Fully returned</span>", "&minus;&nbsp;<bdi>$</bdi>&nbsp;20.00 returned"}, []string{"Voided"}},
		"a voided purchase keeps its amounts": {gone.ID, []string{">Voided</span>", "line-through", `tabular-nums">1</td>`, `<div class="line-through"><bdi>$</bdi>&nbsp;10.00</div>`}, []string{">Live</span>"}},
	} {
		got := row(body, c.id)
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: the row is missing %q in %q", name, want, got)
			}
		}
		for _, avoid := range c.avoid {
			if strings.Contains(got, avoid) {
				t.Errorf("%s: the row has %q", name, avoid)
			}
		}
	}
	if !strings.Contains(body, `<ul class="divide-y divide-base-300 md:hidden">`) {
		t.Error("the list has no stacked rows for a phone")
	}
}
