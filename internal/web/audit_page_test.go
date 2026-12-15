package web

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// rootID is the ID of the root account.
func (s *testSite) rootID(t *testing.T) int64 {
	t.Helper()
	return int64(s.queryCount(t, "SELECT id FROM users WHERE is_root = 1"))
}

// addSignIns records n sign-ins by root from 192.0.2.9, a millisecond
// apart, as if each had been made through the sign-in page.
func (s *testSite) addSignIns(t *testing.T, n int) {
	t.Helper()
	root := s.rootID(t)
	at := time.Now().UnixMilli()
	for i := range n {
		_, err := s.db.ExecContext(t.Context(), `INSERT INTO action_audit
			(at, user_id, via, session_id, address, action, resource, resource_id)
			VALUES (?, ?, 'session', ?, '192.0.2.9', 'session.sign_in', 'sessions', ?)`,
			at+int64(i), root, 1000+i, 1000+i)
		if err != nil {
			t.Fatal(err)
		}
	}
}

// actionCount is how many actions are recorded.
func (s *testSite) actionCount(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM action_audit")
}

// getAuditHTMX asks for the audit list as the pager's links do with htmx.
func (s *testSite) getAuditHTMX(t *testing.T, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-audit")
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

var feedRowID = regexp.MustCompile(`<div id="feed-a(\d+)"`)

// rowIDs are the IDs of the actions a page lists, in order.
func rowIDs(t *testing.T, body string) []int64 {
	t.Helper()
	ids := []int64{}
	for _, m := range feedRowID.FindAllStringSubmatch(body, -1) {
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestAuditIsNotFoundForOtherUsers(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	s.addSignIns(t, 1)
	clerk := s.signInClerk(t)
	before := s.actionCount(t)
	rec := s.do(t, http.MethodGet, "/audit?user=1", nil, clerk)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("clerk got %d, want 404", rec.Code)
	}
	body := rec.Body.String()
	for _, absent := range []string{"Every action", "192.0.2.9", "data-feed-list"} {
		if strings.Contains(body, absent) {
			t.Errorf("clerk's answer shows %q", absent)
		}
	}
	if got := s.actionCount(t); got != before {
		t.Errorf("%d actions after the request, want %d", got, before)
	}
}

func TestTheSidebarOffersAuditOnlyToRoot(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	if body := s.do(t, http.MethodGet, "/items", nil, root).Body.String(); !strings.Contains(body, `<li><a href="/audit"`) {
		t.Error("root's sidebar has no Audit entry")
	}
	if body := s.do(t, http.MethodGet, "/items", nil, clerk).Body.String(); strings.Contains(body, `href="/audit"`) {
		t.Error("clerk's sidebar links to the audit")
	}
	body := s.do(t, http.MethodGet, "/audit", nil, root).Body.String()
	if !regexp.MustCompile(`<a href="/audit" class="[^"]*menu-active[^"]*" data-tip="Audit">`).MatchString(body) {
		t.Error("the audit page does not mark its sidebar entry")
	}
}

func TestAuditPagesTwentyActionsNewestFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addSignIns(t, 25)
	total := s.actionCount(t)
	newest := int64(s.queryCount(t, "SELECT max(id) FROM action_audit"))

	first := s.do(t, http.MethodGet, "/audit", nil, root).Body.String()
	ids := rowIDs(t, first)
	if len(ids) != 20 {
		t.Fatalf("first page lists %d actions, want 20", len(ids))
	}
	if ids[0] != newest {
		t.Errorf("first row is action %d, want the newest, %d", ids[0], newest)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] >= ids[i-1] {
			t.Fatalf("rows %v are not newest first", ids)
		}
	}
	for _, want := range []string{
		"Showing 1–20 of " + strconv.Itoa(total), strconv.Itoa(total) + "</span> actions", "latest 0 min ago",
		`href="/audit?audit.page=2"`,
	} {
		if !strings.Contains(first, want) {
			t.Errorf("first page is missing %q", want)
		}
	}
	second := rowIDs(t, s.do(t, http.MethodGet, "/audit?audit.page=2", nil, root).Body.String())
	if len(second) != total-20 || second[0] >= ids[19] {
		t.Errorf("second page lists %v, want the %d actions after %d", second, total-20, ids[19])
	}
}

func TestAuditFilterKeepsItsParametersAcrossPages(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addSignIns(t, 25)
	rootID := strconv.FormatInt(s.rootID(t), 10)
	body := s.do(t, http.MethodGet, "/audit?user="+rootID+"&resource=sessions", nil, root).Body.String()
	if got := len(rowIDs(t, body)); got != 20 {
		t.Errorf("first page lists %d actions, want 20", got)
	}
	for _, want := range []string{
		`href="/audit?audit.page=2&amp;resource=sessions&amp;user=` + rootID + `"`,
		`<option value="` + rootID + `" selected>`, `<option value="sessions" selected>Sessions</option>`,
		"Showing:", `href="/audit?resource=sessions" data-filter-control="audit-user"`, `href="/audit?user=` + rootID + `" data-filter-control="audit-resource"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("filtered page is missing %q", want)
		}
	}
	// The form starts the filter afresh: it carries no page number.
	form := regexp.MustCompile(`(?s)<form method="get" action="/audit".*?</form>`).FindString(body)
	if strings.Contains(form, "audit.page") {
		t.Error("the filter form sends a page number")
	}
	second := s.do(t, http.MethodGet, "/audit?user="+rootID+"&resource=sessions&audit.page=2", nil, root).Body.String()
	if !strings.Contains(second, `href="/audit?resource=sessions&amp;user=`+rootID+`"`) {
		t.Error("page 2's link back to page 1 drops the filter")
	}
}

func TestAuditDropsAnUnreadableFilterWithAToast(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		query   string
		message string
		dropped string
	}{
		{name: "a user that is not an ID", query: "user=abc", message: auditUserUnreadable, dropped: "user=abc"},
		{name: "a user below 1", query: "user=0", message: auditUserUnreadable, dropped: "user=0"},
		{name: "a resource never recorded", query: "resource=widgets", message: auditResourceUnknown, dropped: "widgets"},
		{name: "an ID that is not one", query: "resource=items&resource_id=x", message: auditIDUnreadable, dropped: "resource_id=x"},
		{name: "an ID without a resource", query: "resource_id=5", message: auditIDNeedsResource, dropped: "resource_id=5"},
	}
	s := newSite(t)
	_, root := s.setUp(t)
	s.addSignIns(t, 25)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, "/audit?"+tt.query, nil, root)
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
		})
	}
}

func TestAuditShowsAnEmptyStateWithNoPager(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.do(t, http.MethodGet, "/audit?user=1&resource=items&resource_id=9999", nil, root).Body.String()
	for _, want := range []string{"No actions match these filters", "Clear all filters", "0</span> actions"} {
		if !strings.Contains(body, want) {
			t.Errorf("empty page is missing %q", want)
		}
	}
	for _, absent := range []string{`aria-label="Pagination"`, "data-feed-list", "latest"} {
		if strings.Contains(body, absent) {
			t.Errorf("empty page shows %q", absent)
		}
	}
}

func TestAuditAnswersHTMXWithTheListAlone(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addSignIns(t, 25)
	rec := s.getAuditHTMX(t, "/audit?resource=sessions&audit.page=2", root)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, absent := range []string{"<html", `role="search"`, "Every action", `id="table-audit"`} {
		if strings.Contains(body, absent) {
			t.Errorf("htmx answer holds %q", absent)
		}
	}
	if got := len(rowIDs(t, body)); got != 5 {
		t.Errorf("htmx answer lists %d actions, want 5", got)
	}
	if !strings.Contains(body, "data-feed-list") || !strings.Contains(body, `hx-target="#table-audit"`) {
		t.Error("htmx answer has no list and pager")
	}
}

func TestAuditShowsTheAddressToRootOnlyOnThisPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addSignIns(t, 1)
	clerk := s.signInClerk(t)
	if body := s.do(t, http.MethodGet, "/audit", nil, root).Body.String(); !strings.Contains(body, `<span class="font-mono wrap-anywhere">192.0.2.9</span>`) {
		t.Error("root's audit does not show the address")
	}
	for _, path := range []string{"/audit", "/items", "/account"} {
		if body := s.do(t, http.MethodGet, path, nil, clerk).Body.String(); strings.Contains(body, "192.0.2.9") {
			t.Errorf("clerk's %s shows root's address", path)
		}
	}
}

func TestTheAuditPageCarriesNoInlineScriptOrStyle(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addSignIns(t, 3)
	body := s.do(t, http.MethodGet, "/audit", nil, root).Body.String()
	rest := strings.ToLower(scriptTag.ReplaceAllString(body, ""))
	for _, banned := range []string{"<script", "style=", "<style", "javascript:"} {
		if strings.Contains(rest, banned) {
			t.Errorf("audit page contains %q", banned)
		}
	}
	if m := eventHandler.FindString(body); m != "" {
		t.Errorf("audit page has an event handler attribute: %q", m)
	}
}

// addItemEdit records an edit of a new item named name, at version, with the
// version before it kept, and returns the item's ID.
func (s *testSite) addItemEdit(t *testing.T, sku, name, description string, version int64) int64 {
	t.Helper()
	ctx := t.Context()
	res, err := s.db.ExecContext(ctx, `INSERT INTO items (sku, name, description, version, created_at, updated_at)
		VALUES (?, ?, ?, ?, 0, 0)`, sku, name, description, version)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO items_history
		(id, sku, name, description, version, created_at, updated_at, tags) VALUES (?, ?, 'Claw hammer', 'Plain.', ?, 0, 0, '')`,
		id, sku, version-1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO action_audit
		(at, user_id, via, session_id, address, action, resource, resource_id, version)
		VALUES (?, ?, 'session', 94, '192.0.2.9', 'item.edit', 'items', ?, ?)`,
		time.Now().UnixMilli(), s.rootID(t), id, version); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFeedCutsLongNamesToOneLineWithTheWholeNameInTheTitle(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	name := strings.Repeat("Heavy duty forged claw hammer ", 7)[:200]
	id := s.addItemEdit(t, "LONG-1", name, "Plain.", 23417)
	body := s.do(t, http.MethodGet, "/audit?resource=items&resource_id="+strconv.FormatInt(id, 10), nil, root).Body.String()
	link := regexp.MustCompile(`<a href="/items/` + strconv.FormatInt(id, 10) + `" class="([^"]*)" title="` +
		regexp.QuoteMeta(name) + `"><bdi dir="auto">` + regexp.QuoteMeta(name) + `</bdi></a>`).FindStringSubmatch(body)
	if link == nil {
		t.Fatal("the item's name is not one link with the whole name in its title")
	}
	for _, class := range []string{"truncate", "inline-block", "max-w-48"} {
		if !strings.Contains(link[1], class) {
			t.Errorf("the name's link has class %q, want %s", link[1], class)
		}
	}
	for _, want := range []string{"v23417", "Changes from v23416"} {
		if !strings.Contains(body, want) {
			t.Errorf("the row is missing %q", want)
		}
	}
}

func TestFeedIsolatesAndWrapsUserText(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	const arabic = "مطرقة حديد ثقيلة"
	unbroken := strings.Repeat("ABCDEFGHIJ", 18)
	description := "<script>alert(1)</script> & \"quoted\" " + unbroken
	s.addItemEdit(t, "RTL-1", arabic, description, 4)
	body := s.do(t, http.MethodGet, "/audit", nil, root).Body.String()
	for _, want := range []string{
		`<bdi dir="auto">` + arabic + `</bdi>`, `<p class="text-[0.9375rem] leading-snug wrap-anywhere">`,
		`<p dir="auto" class="mt-0.5 wrap-anywhere leading-relaxed data-clamped:line-clamp-3" data-clamp>`,
		"&lt;script&gt;alert(1)&lt;/script&gt; &amp; &#34;quoted&#34;", unbroken,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("audit page is missing %q", want)
		}
	}
	if strings.Contains(body, "<script>alert(1)") {
		t.Error("the description is written unescaped")
	}
}

func TestAuditGroupsFortyEndedSessionsOnOneLine(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerkID, _ := s.addUser(t, root, "clerk")
	res, err := s.db.ExecContext(t.Context(), `INSERT INTO action_audit
		(at, user_id, via, session_id, address, action, resource, resource_id)
		VALUES (?, ?, 'session', 94, '192.0.2.9', 'user.deactivate', 'users', ?)`, time.Now().UnixMilli(), s.rootID(t), clerkID)
	if err != nil {
		t.Fatal(err)
	}
	action, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if _, err := s.db.ExecContext(t.Context(), `INSERT INTO system_audit (action_id, at, effect, resource, resource_id)
			VALUES (?, 0, 'session.ended', 'sessions', ?)`, action, 120+i); err != nil {
			t.Fatal(err)
		}
	}
	body := s.do(t, http.MethodGet, "/audit", nil, root).Body.String()
	for _, want := range []string{"40 sessions ended", "Sessions ended <span class=\"text-base-content/60\">(40)</span>", "#120, #121", "#139</p>"} {
		if !strings.Contains(body, want) {
			t.Errorf("audit page is missing %q", want)
		}
	}
	if strings.Contains(body, "#140") {
		t.Error("audit page lists an effect past the first 20")
	}
}

func TestAuditNamesASaleAndDrawsItsTile(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, item, 5)
	made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 2, "25.00")}})

	body := s.do(t, http.MethodGet, "/audit", nil, root).Body.String()
	for _, want := range []string{
		fmt.Sprintf("sales #%04d", made.ID),
		fmt.Sprintf(`<a href="/sales/%d"`, made.ID),
		`bg-success/10 text-success" aria-hidden="true"><span class="block size-5 [&_svg]:stroke-[1.5]"><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="size-full shrink-0" aria-hidden="true"><path d="M15.75 10.5V6a3.75`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the audit page is missing %q", want)
		}
	}
}

func TestAuditLinksToAllEffectsOnlyPastTwenty(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		effects int
		link    bool
	}{
		{name: "twenty-one effects", effects: 21, link: true},
		{name: "twenty effects", effects: 20, link: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			_, root := s.setUp(t)
			action := s.addDeactivation(t, root, "temp", tt.effects)
			body := s.do(t, http.MethodGet, "/audit", nil, root).Body.String()
			link := `<a href="/audit/` + strconv.FormatInt(action, 10) + `/effects" class="link link-hover inline-block mt-2 text-sm">All ` +
				strconv.Itoa(tt.effects) + " effects</a>"
			if got := strings.Contains(body, link); got != tt.link {
				t.Errorf("link shown = %v, want %v", got, tt.link)
			}
			if !tt.link && strings.Contains(body, "/effects") {
				t.Error("audit page links to an effects page")
			}
		})
	}
}

func TestTheAccountFeedHasNoLinkToAllEffects(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addDeactivation(t, root, "temp", 21)
	body := s.do(t, http.MethodGet, "/account", nil, root).Body.String()
	if !strings.Contains(body, "Sessions ended") {
		t.Fatal("root's account history does not show the deactivation's effects")
	}
	if strings.Contains(body, "All 21 effects") || strings.Contains(body, "/effects") {
		t.Error("the account feed links to all the effects")
	}
}
