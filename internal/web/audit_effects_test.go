package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// addDeactivation records root deactivating a new user named name, with n
// ended sessions, #120 on, as its effects, and returns the action's ID.
func (s *testSite) addDeactivation(t *testing.T, rootToken, name string, n int) int64 {
	t.Helper()
	userID, _ := s.addUser(t, rootToken, name)
	res, err := s.db.ExecContext(t.Context(), `INSERT INTO action_audit
		(at, user_id, via, session_id, address, action, resource, resource_id)
		VALUES (?, ?, 'session', 94, '192.0.2.9', 'user.deactivate', 'users', ?)`, time.Now().UnixMilli(), s.rootID(t), userID)
	if err != nil {
		t.Fatal(err)
	}
	action, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		s.addEffect(t, action, "session.ended", "sessions", int64(120+i))
	}
	return action
}

// addEffect records an effect of action on resource #id.
func (s *testSite) addEffect(t *testing.T, action int64, name, resource string, id int64) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO system_audit (action_id, at, effect, resource, resource_id)
		VALUES (?, 0, ?, ?, ?)`, action, name, resource, id); err != nil {
		t.Fatal(err)
	}
}

// effectRows counts the rows of the effects table in body.
func effectRows(body string) int { return strings.Count(body, `<tr class="row-hover">`) }

// effectsTableOf is the effects table in a whole page, without the action's
// row above it.
func effectsTableOf(t *testing.T, body string) string {
	t.Helper()
	_, rest, ok := strings.Cut(body, `id="table-effects"`)
	if !ok {
		t.Fatal("the page has no effects table")
	}
	table, _, _ := strings.Cut(rest, "</table>")
	return table
}

func effectsPath(action int64) string { return "/audit/" + strconv.FormatInt(action, 10) + "/effects" }

func TestAuditEffectsListsTwentyOldestFirstAndHTMXTheRest(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	action := s.addDeactivation(t, root, "temp", 25)

	rec := s.do(t, http.MethodGet, effectsPath(action), nil, root)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rec.Code)
	}
	first := rec.Body.String()
	if got := effectRows(first); got != 20 {
		t.Errorf("first page lists %d effects, want 20", got)
	}
	for _, want := range []string{
		"Effects of action <span class=\"font-mono\">#" + strconv.FormatInt(action, 10) + "</span>",
		`<li><a href="/audit">Audit</a></li>`, "deactivated user", "data-feed-list",
		"25</span> effects", "Showing 1–20 of 25", "Sessions ended", "#120", "#139",
		`href="` + effectsPath(action) + `?effects.page=2"`,
	} {
		if !strings.Contains(first, want) {
			t.Errorf("first page is missing %q", want)
		}
	}
	if strings.Contains(first, "#140") {
		t.Error("first page lists an effect past the first 20")
	}
	if strings.Contains(first, "All 25 effects") {
		t.Error("the action's row links to the page it is on")
	}
	if table := effectsTableOf(t, first); strings.Index(table, "#120") > strings.Index(table, "#139") {
		t.Error("effects are not oldest first")
	}

	req := httptest.NewRequest(http.MethodGet, effectsPath(action)+"?effects.page=2", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-effects")
	req.AddCookie(session(root))
	htmx := httptest.NewRecorder()
	s.h.ServeHTTP(htmx, req)
	body := htmx.Body.String()
	if got := effectRows(body); got != 5 {
		t.Errorf("htmx answer lists %d effects, want 5", got)
	}
	for _, absent := range []string{"<html", "data-feed-list", `id="table-effects"`, "#139"} {
		if strings.Contains(body, absent) {
			t.Errorf("htmx answer holds %q", absent)
		}
	}
	for _, want := range []string{"#140", "#144", `hx-target="#table-effects"`} {
		if !strings.Contains(body, want) {
			t.Errorf("htmx answer is missing %q", want)
		}
	}
}

func TestAuditEffectsFiltersByResourceAndID(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	action := s.addDeactivation(t, root, "temp", 25)
	for _, id := range []int64{7, 8, 9} {
		s.addEffect(t, action, "token.revoked", "tokens", id)
	}
	tests := []struct {
		name    string
		query   string
		rows    int
		want    []string
		absents []string
	}{
		{
			name: "a resource", query: "resource=tokens", rows: 3,
			want:    []string{"Tokens revoked", "#7", "#9", `<option value="tokens" selected>Tokens</option>`, "Showing:"},
			absents: []string{"Sessions ended"},
		},
		{
			name: "a resource and an ID", query: "resource=sessions&resource_id=130", rows: 1,
			want:    []string{"#130", `value="130"`, "sessions #130"},
			absents: []string{"#129", "Tokens revoked"},
		},
		{
			name: "an ID matching nothing", query: "resource=tokens&resource_id=130", rows: 0,
			want: []string{"No effects match this filter."},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, effectsPath(action)+"?"+tt.query, nil, root).Body.String()
			if got := effectRows(body); got != tt.rows {
				t.Errorf("lists %d effects, want %d", got, tt.rows)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			table := effectsTableOf(t, body)
			for _, absent := range tt.absents {
				if strings.Contains(table, absent) {
					t.Errorf("table shows %q", absent)
				}
			}
		})
	}
}

func TestAuditEffectsDropsAnUnreadableFilterWithAToast(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		query   string
		message string
		dropped string
	}{
		{name: "an ID that is not one", query: "resource=sessions&resource_id=x", message: auditIDUnreadable, dropped: "resource_id=x"},
		{name: "an ID without a resource", query: "resource_id=130", message: auditIDNeedsResource, dropped: "resource_id=130"},
		{name: "a resource never recorded", query: "resource=widgets", message: auditResourceUnknown, dropped: "widgets"},
	}
	s := newSite(t)
	_, root := s.setUp(t)
	action := s.addDeactivation(t, root, "temp", 25)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, effectsPath(action)+"?"+tt.query, nil, root)
			if rec.Code != http.StatusOK {
				t.Fatalf("got %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(body, toastStack) || !strings.Contains(body, html.EscapeString(tt.message)) {
				t.Errorf("no toast saying %q", tt.message)
			}
			if strings.Contains(body, tt.dropped) {
				t.Errorf("the page still carries %q", tt.dropped)
			}
			if got := effectRows(body); got != 20 {
				t.Errorf("lists %d effects, want 20 unfiltered", got)
			}
		})
	}
}

func TestAuditEffectsIsNotFound(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	action := s.addDeactivation(t, root, "temp", 25)
	clerk := s.signInClerk(t)
	tests := []struct {
		name  string
		path  string
		token string
	}{
		{name: "for a user who is not root", path: effectsPath(action), token: clerk},
		{name: "for an unknown action", path: effectsPath(action + 1000), token: root},
		{name: "for an ID not in canonical form", path: "/audit/0" + strconv.FormatInt(action, 10) + "/effects", token: root},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, tt.path, nil, tt.token)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("got %d, want 404", rec.Code)
			}
			if body := rec.Body.String(); strings.Contains(body, "#120") || strings.Contains(body, "Effects of action") {
				t.Error("the answer shows the action's effects")
			}
		})
	}
}

// recostThreeSales stores 3 lamps bought at 10.00, then 4 at 11.00, then
// three sales of one, and has who void the second purchase, which re-costs
// every sale to its version 2. It returns the void's action ID.
func (s *testSite) recostThreeSales(t *testing.T, who audit.Actor) int64 {
	t.Helper()
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	p2 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "11.00")}})
	for range 3 {
		s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
	}
	if _, err := s.purchases.Void(t.Context(), who, p2.ID, p2.Version); err != nil {
		t.Fatal(err)
	}
	return int64(s.queryCount(t, "SELECT max(id) FROM action_audit"))
}

func TestRecostedSalesAreNamedAndLinkToTheirVersions(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	action := s.recostThreeSales(t, s.userActor(t, "clerk"))

	tests := []struct {
		name   string
		target string
		token  string
	}{
		{name: "the audit", target: "/audit", token: root},
		{name: "the effects page", target: effectsPath(action), token: root},
		{name: "the account of who voided", target: "/account", token: clerk},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, tt.target, nil, tt.token).Body.String()
			for _, want := range []string{
				"Sales re-costed",
				`<a href="/sales/1/history/2" class="link link-hover">#1</a>`,
				`<a href="/sales/2/history/2" class="link link-hover">#2</a>`,
				`<a href="/sales/3/history/2" class="link link-hover">#3</a>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("the page is missing %q", want)
				}
			}
			if strings.Contains(body, recostedEffect) {
				t.Errorf("the page names the effect %q", recostedEffect)
			}
		})
	}
	t.Run("the effects table names each sale", func(t *testing.T) {
		table := effectsTableOf(t, s.do(t, http.MethodGet, effectsPath(action), nil, root).Body.String())
		if got := strings.Count(table, `<td class="wrap-anywhere">Sales re-costed</td>`); got != 3 {
			t.Errorf("the table names %d effects Sales re-costed, want 3", got)
		}
		if !strings.Contains(table, `<a href="/sales/2/history/2" class="link link-hover">#2</a>`) {
			t.Error("the table does not link sale 2's re-costed version")
		}
	})
	t.Run("the row's hint counts them", func(t *testing.T) {
		if body := s.do(t, http.MethodGet, "/audit", nil, root).Body.String(); !strings.Contains(body, "3 sales re-costed") {
			t.Error("the audit row's hint does not say 3 sales re-costed")
		}
	})
}

// Inside the breadcrumbs, a li lays out its children as flex items, where the
// space before a child collapses; the number sits in a span of its own with
// the word before it, which the breadcrumbs space apart.
func TestTheEffectsBreadcrumbSpacesTheActionNumber(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	action := s.addDeactivation(t, root, "ann", 1)
	body := s.do(t, http.MethodGet, effectsPath(action), nil, root).Body.String()
	want := `<li><span>Action <span class="font-mono">#` + strconv.FormatInt(action, 10) + `</span></span></li>`
	if !strings.Contains(body, want) {
		t.Errorf("the breadcrumb does not hold %q", want)
	}
}

// recostSaleWasteAndCount stores 10 lamps bought at 10.00, then a sale, a
// waste and a stocktake of lamps, and has who raise the purchase's unit cost,
// which re-costs all three. It returns the edit's action ID.
func (s *testSite) recostSaleWasteAndCount(t *testing.T, who audit.Actor) int64 {
	t.Helper()
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "30.00")}})
	time.Sleep(2 * time.Millisecond)
	s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1})
	time.Sleep(2 * time.Millisecond)
	s.countStock(t, lamp, 7, 6)
	_, err := s.purchases.Edit(t.Context(), who, p.ID, ledger.PurchaseEdit{
		Version:  p.Version,
		Purchase: ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "12.00")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return int64(s.queryCount(t, "SELECT max(id) FROM action_audit"))
}

func TestRecostedWastesAndStocktakesAreNamedByTheirOwnKind(t *testing.T) {
	t.Parallel()
	s := newSite(t).withWastes().withStocktakes()
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	action := s.recostSaleWasteAndCount(t, s.userActor(t, "clerk"))

	tests := []struct {
		name   string
		target string
		token  string
	}{
		{name: "the audit", target: "/audit", token: root},
		{name: "the effects page", target: effectsPath(action), token: root},
		{name: "the account of who edited", target: "/account", token: clerk},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, tt.target, nil, tt.token).Body.String()
			for _, want := range []string{
				"Sales re-costed",
				"Wastes re-costed",
				"Stocktakes re-costed",
				`<a href="/sales/1/history/2" class="link link-hover">#1</a>`,
				`<a href="/waste/1/history/2" class="link link-hover">#1</a>`,
				`<a href="/stocktakes/1/history/2" class="link link-hover">#1</a>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("the page is missing %q", want)
				}
			}
			for _, absent := range []string{"/sales/2/", "/sales/3/"} {
				if strings.Contains(body, absent) {
					t.Errorf("the page links %q, a sale that was not re-costed", absent)
				}
			}
		})
	}
	t.Run("the row's hint counts each kind", func(t *testing.T) {
		for _, token := range []string{root, clerk} {
			target := "/audit"
			if token == clerk {
				target = "/account"
			}
			body := s.do(t, http.MethodGet, target, nil, token).Body.String()
			if !strings.Contains(body, "1 sale, 1 waste and 1 stocktake re-costed") {
				t.Errorf("%s does not count each kind in its hint", target)
			}
		}
	})
	t.Run("the effects table names each kind", func(t *testing.T) {
		table := effectsTableOf(t, s.do(t, http.MethodGet, effectsPath(action), nil, root).Body.String())
		for _, want := range []string{"Sales re-costed", "Wastes re-costed", "Stocktakes re-costed"} {
			if got := strings.Count(table, `<td class="wrap-anywhere">`+want+`</td>`); got != 1 {
				t.Errorf("the table names %d effects %s, want 1", got, want)
			}
		}
	})
}
