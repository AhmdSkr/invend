package web

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
)

func userPath(id int64, action string) string {
	return "/users/" + strconv.FormatInt(id, 10) + "/" + action
}

// userID returns the ID of the user that name and key sign in as.
func (s *testSite) userID(t *testing.T, name, key string) int64 {
	t.Helper()
	user, err := s.site.users.Authenticate(t.Context(), name, key)
	if err != nil {
		t.Fatalf("authenticate %s: %v", name, err)
	}
	return user.ID
}

// addUser adds name through the users page as root and returns the user's
// ID and key.
func (s *testSite) addUser(t *testing.T, rootToken, name string) (int64, string) {
	t.Helper()
	key := keyIn(t, s.postForUserKey(t, "/users", url.Values{"username": {name}}, rootToken))
	return s.userID(t, name, key), key
}

// signInFails reports whether name and key are refused at sign-in.
func (s *testSite) signInFails(t *testing.T, name, key string) bool {
	t.Helper()
	rec := s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {name}, "key": {key}}, "")
	return rec.Code == http.StatusUnauthorized
}

// wantUserKeyCard checks the answer is the users page showing a new key for
// name in a card above the table, with its QR code and Copy button, never
// kept by a cache, and returns the key.
func wantUserKeyCard(t *testing.T, rec *httptest.ResponseRecorder, name string) string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Access key for " + name, "Give it to " + name + " to sign in with.", "It will not be shown again.",
		`class="drawer`, `<button type="button" data-copy class="btn join-item">Copy</button>`, `src="/static/copy-key.`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("users page is missing %q", want)
		}
	}
	card, table := strings.Index(body, "Access key for "+name), strings.Index(body, `id="table-users"`)
	if table < 0 || card > table {
		t.Error("the key card is not above the users table")
	}
	key := keyIn(t, rec)
	svg, err := qrSVG(key)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, string(svg)) {
		t.Error("users page does not show the key's QR code")
	}
	return key
}

// toastStack opens the stack of a page's toasts.
const toastStack = `<div class="toast toast-bottom toast-end page-toasts">`

// wantRefused checks rec redirects to the users page at to with the refusal
// cookie, as a refused change does, and follows it as the session token: the
// page says message in an error toast and clears the cookie, and a reload
// with the same cookie says nothing. It returns the page.
func (s *testSite) wantRefused(t *testing.T, rec *httptest.ResponseRecorder, token, to, message string) *httptest.ResponseRecorder {
	t.Helper()
	c := refusalCookieIn(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != to || c == nil {
		t.Fatalf("got %d to %q with refusal cookie %v, want 303 to %s with one: %s",
			rec.Code, rec.Header().Get("Location"), c, to, rec.Body.String())
	}
	page := s.doWith(t, http.MethodGet, to, nil, session(token), c)
	body := page.Body.String()
	_, toasts, ok := strings.Cut(body, toastStack)
	if page.Code != http.StatusOK || !ok || !strings.Contains(toasts, `role="alert"`) || !strings.Contains(toasts, message) || !strings.Contains(body, `id="table-users"`) {
		t.Errorf("want the users page saying %q in a toast, got %d: %s", message, page.Code, body)
	}
	if rc := refusalCookieIn(page); rc == nil || rc.MaxAge >= 0 {
		t.Errorf("refusal cookie %v was not cleared", rc)
	}
	if again := s.doWith(t, http.MethodGet, to, nil, session(token), c); strings.Contains(again.Body.String(), toastStack) {
		t.Error("a reload shows the refusal again")
	}
	return page
}

func refusalCookieIn(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == refusalCookie {
			return c
		}
	}
	return nil
}

func wantNotFound(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Page not found") {
		t.Errorf("got %d, want the 404 page", rec.Code)
	}
}

// wantUnknownPage checks rec is the 404 page exactly as an unknown page is
// answered in the session token, so it doesn't show that the page exists.
func (s *testSite) wantUnknownPage(t *testing.T, rec *httptest.ResponseRecorder, token string) {
	t.Helper()
	wantNotFound(t, rec)
	unknown := s.do(t, http.MethodGet, "/no/such/page", nil, token)
	if rec.Body.String() != unknown.Body.String() {
		t.Errorf("the 404 differs from an unknown page's:\n%s\n---\n%s", rec.Body, unknown.Body)
	}
}

func TestUsersPageListsAndPagesForRoot(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rootKey, root := s.setUp(t)
	rootID := s.userID(t, rootName, rootKey)
	for i := range 22 {
		if _, _, err := s.site.users.Add(t.Context(), s.actor(t), fmt.Sprintf("user%02d", i)); err != nil {
			t.Fatal(err)
		}
	}

	rec := s.do(t, http.MethodGet, "/users", nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /users = %d", rec.Code)
	}
	for _, want := range []string{"<html", `href="/users"`, "Showing 1–20 of 23", rootName, ">Root<", `href="/account"`, "user18", `action="/users"`} {
		if !strings.Contains(body, want) {
			t.Errorf("first page is missing %q", want)
		}
	}
	if strings.Contains(body, "user19") {
		t.Error("first page shows a row of the second")
	}
	if strings.Contains(body, `action="/users/`+strconv.FormatInt(rootID, 10)+`/`) {
		t.Error("root's row offers an action")
	}

	t.Run("second page", func(t *testing.T) {
		body := s.do(t, http.MethodGet, "/users?users.page=2", nil, root).Body.String()
		if !strings.Contains(body, "Showing 21–23 of 23") || !strings.Contains(body, "user21") || strings.Contains(body, "user05") {
			t.Error("the second page shows the wrong rows")
		}
	})
	t.Run("htmx gets only the table", func(t *testing.T) {
		rec := s.doHTMX(t, http.MethodGet, "/users?users.page=2", root, true)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Contains(body, "<html") || strings.Contains(body, `id="table-users"`) {
			t.Errorf("got %d %q, want the table alone", rec.Code, body)
		}
		if !strings.Contains(body, "user21") || !strings.Contains(body, `hx-target="#table-users"`) {
			t.Error("the fragment is missing the rows or the pager")
		}
	})
}

func TestUsersPageListsUsersByID(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	for _, name := range []string{"zed", "Bea", "amy"} {
		if _, _, err := s.site.users.Add(t.Context(), s.actor(t), name); err != nil {
			t.Fatal(err)
		}
	}

	body := s.do(t, http.MethodGet, "/users", nil, root).Body.String()

	last := -1
	for _, name := range []string{rootName, "zed", "Bea", "amy"} {
		at := strings.Index(body, `title="`+name+`"`)
		if at <= last {
			t.Fatalf("%s is listed at %d, not after the user added before it (%d)", name, at, last)
		}
		last = at
	}
}

// The status column has a fixed width that fits "Deactivated" and its
// tooltip, so whether a page holds deactivated users never changes the
// widths of the table's columns.
func TestUsersStatusColumnHasAFixedWidth(t *testing.T) {
	t.Parallel()
	for _, users := range [][]auth.User{
		{{ID: 2, Name: "alice", CreatedAt: signedIn, KeyIssuedAt: signedIn}},
		{{ID: 3, Name: "carol", CreatedAt: signedIn, KeyIssuedAt: signedIn, DeactivatedAt: signedIn}},
	} {
		body := renderPage(t, usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Users: users}).Body.String()
		if !strings.Contains(body, `<th scope="col" class="w-36">Status</th>`) {
			t.Errorf("the status column of a page with %s has no fixed width", users[0].Name)
		}
	}
	if css := string(embeddedFile(t, "app.css")); !strings.Contains(css, ".w-36{width:calc(var(--spacing) * 36)}") {
		t.Error("app.css does not size w-36")
	}
}

// renameDialog matches a row's rename dialog: the button that opens it, then
// the dialog holding the form that posts the new name, its field filled with
// the current one, with Cancel closing the dialog and Save submitting.
var renameDialog = regexp.MustCompile(
	`<dialog id="rename-(\d+)" class="modal" aria-labelledby="rename-(\d+)-title">\s*` +
		`<div class="modal-box[^"]*">\s*` +
		`<h3 id="rename-\d+-title" class="[^"]*">Rename user</h3>\s*` +
		`<form method="post" action="/users/(\d+)/rename"[^>]*><input type="hidden" name="users\.page" value="\d+"><input type="hidden" name="version" value="\d+">\s*` +
		`<label for="rename-(\d+)-name" class="[^"]*">New name for ([^<]+)</label>\s*` +
		`<input type="text" id="rename-(\d+)-name" name="username" value="([^"]*)"[^>]*required[^>]*>\s*` +
		`<div class="modal-action">\s*` +
		`<button type="button" command="close" commandfor="rename-(\d+)" class="btn[^"]*">Cancel</button>\s*` +
		`<button type="submit" class="btn btn-primary btn-sm">Save</button>\s*` +
		`</div>\s*</form>\s*</div>\s*` +
		`<form method="dialog" class="modal-backdrop"><button>Close</button></form>\s*</dialog>`)

// Renaming opens a modal dialog of the row's own, like every other change:
// no dropdown is left, and a dialog opens above the page, so the table no
// longer keeps extra height for one.
func TestRenamingOpensADialog(t *testing.T) {
	t.Parallel()
	body := renderPage(t, usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Users: []auth.User{
		{ID: 1, Name: rootName, IsRoot: true, CreatedAt: signedIn, KeyIssuedAt: signedIn},
		{ID: 7, Name: "alice", CreatedAt: signedIn, KeyIssuedAt: signedIn},
		{ID: 9, Name: "carol", CreatedAt: signedIn, KeyIssuedAt: signedIn, DeactivatedAt: signedIn},
	}}).Body.String()

	got := map[string]string{}
	for _, m := range renameDialog.FindAllStringSubmatch(body, -1) {
		id := m[1]
		for _, same := range []string{m[2], m[3], m[4], m[6], m[8]} {
			if same != id {
				t.Errorf("rename dialog for #%s mixes in #%s", id, same)
			}
		}
		if m[5] != m[7] {
			t.Errorf("rename dialog for #%s is labelled for %q but filled with %q", id, m[5], m[7])
		}
		got[id] = m[7]
	}
	want := map[string]string{"7": "alice", "9": "carol"}
	if !maps.Equal(got, want) {
		t.Errorf("rename dialogs = %v, want %v: one per user but root", got, want)
	}
	if strings.Contains(body, "min-h-[") {
		t.Error("the users page keeps extra height for a dropdown")
	}
	for _, id := range []string{"7", "9"} {
		if !strings.Contains(body, `<button type="button" command="show-modal" commandfor="rename-`+id+`" class="btn btn-sm btn-ghost">Rename</button>`) {
			t.Errorf("user %s has no full-size Rename button", id)
		}
	}
}

// Below md each row's actions fold into one Actions menu whose buttons open the
// same dialogs, so the Actions column never runs off a phone, and no id repeats.
func TestUserActionsFoldIntoAMenuOnPhones(t *testing.T) {
	t.Parallel()
	body := renderPage(t, usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Users: []auth.User{
		{ID: 1, Name: rootName, IsRoot: true, CreatedAt: signedIn, KeyIssuedAt: signedIn},
		{ID: 7, Name: "alice", CreatedAt: signedIn, KeyIssuedAt: signedIn},
	}}).Body.String()
	if n := strings.Count(body, `<summary class="btn btn-sm max-md:btn-md">Actions</summary>`); n != 2 {
		t.Errorf("%d Actions menus, want 2 (root and alice)", n)
	}
	for _, want := range []string{
		`<li><button type="button" command="show-modal" commandfor="rename-7">Rename</button></li>`,
		`<li><button type="button" command="show-modal" commandfor="confirm-deactivate-7" class="text-error">Deactivate</button></li>`,
		`<li><a href="/users/7/tokens">Tokens</a></li>`,
		`hidden md:flex`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the users page lacks %q", want)
		}
	}
	if n := strings.Count(body, `id="rename-7"`); n != 1 {
		t.Errorf("rename-7 appears %d times, want once", n)
	}
}

// Each change to a user other than renaming takes two steps: its button opens
// a modal dialog of that row's own, and only the Confirm there posts, to the
// same route as before.
func TestUserChangesAreConfirmedInADialog(t *testing.T) {
	t.Parallel()
	body := renderPage(t, usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Users: []auth.User{
		{ID: 1, Name: rootName, IsRoot: true, CreatedAt: signedIn, KeyIssuedAt: signedIn},
		{ID: 7, Name: "alice", CreatedAt: signedIn, KeyIssuedAt: signedIn},
		{ID: 8, Name: "bob", CreatedAt: signedIn, KeyIssuedAt: signedIn},
		{ID: 9, Name: "carol", CreatedAt: signedIn, KeyIssuedAt: signedIn, DeactivatedAt: signedIn},
	}}).Body.String()

	tests := []struct {
		name   string
		dialog confirmDialog
	}{
		{name: "new key", dialog: confirmDialog{
			id: "confirm-new-key-7", trigger: "New key", title: "Issue a new key",
			says: "signs them out everywhere. Their API tokens are revoked.", action: userPath(7, "key"), confirm: "btn-primary",
		}},
		{name: "deactivate", dialog: confirmDialog{
			id: "confirm-deactivate-7", trigger: "Deactivate", title: "Deactivate user",
			says: "alice is signed out everywhere, their API tokens are revoked", action: userPath(7, "deactivate"), confirm: "btn-error",
		}},
		{name: "new key in another row", dialog: confirmDialog{
			id: "confirm-new-key-8", trigger: "New key", title: "Issue a new key",
			says: "bob", action: userPath(8, "key"), confirm: "btn-primary",
		}},
		{name: "deactivate in another row", dialog: confirmDialog{
			id: "confirm-deactivate-8", trigger: "Deactivate", title: "Deactivate user",
			says: "bob is signed out everywhere", action: userPath(8, "deactivate"), confirm: "btn-error",
		}},
		{name: "reactivate", dialog: confirmDialog{
			id: "confirm-reactivate-9", trigger: "Reactivate", title: "Reactivate user",
			says: "carol gets a new key to sign in with. Their old key and their API tokens stay invalid.", action: userPath(9, "reactivate"), confirm: "btn-primary",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantConfirmDialog(t, body, tt.dialog)
		})
	}
	// Besides these, each user but root has a rename dialog: alice, bob, carol.
	if n := strings.Count(body, "<dialog "); n != len(tests)+3 {
		t.Errorf("%d dialogs, want %d: one per change, none for root", n, len(tests)+3)
	}
	if strings.Contains(body, `id="confirm-reactivate-7"`) || strings.Contains(body, `id="confirm-deactivate-9"`) {
		t.Error("a user is offered the change that does not fit their state")
	}
	// Every user, root too, has a link to their tokens.
	for _, id := range []int64{1, 7, 8, 9} {
		if !strings.Contains(body, `<a href="`+userTokensPath(id)+`" class="btn btn-sm btn-ghost">Tokens</a>`) {
			t.Errorf("user %d has no Tokens link", id)
		}
	}
}

func TestUsersRoutesAreRootOnly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, clerkKey := s.addUser(t, root, "clerk")
	otherID, otherKey := s.addUser(t, root, "other")
	clerk := s.signIn(t, "clerk", clerkKey)
	before := countUsers(t, s)

	routes := []struct {
		method string
		target string
		form   url.Values
	}{
		{method: http.MethodGet, target: "/users"},
		{method: http.MethodGet, target: "/users?users.page=2"},
		{method: http.MethodPost, target: "/users", form: url.Values{"username": {"intruder"}}},
		{method: http.MethodPost, target: userPath(otherID, "rename"), form: url.Values{"username": {"renamed"}}},
		{method: http.MethodPost, target: userPath(otherID, "deactivate"), form: url.Values{}},
		{method: http.MethodPost, target: userPath(otherID, "reactivate"), form: url.Values{}},
		{method: http.MethodPost, target: userPath(otherID, "key"), form: url.Values{}},
	}
	for _, route := range routes {
		t.Run(route.method+" "+route.target, func(t *testing.T) {
			rec := s.do(t, route.method, route.target, route.form, clerk)
			s.wantUnknownPage(t, rec, clerk)
			if !strings.Contains(rec.Body.String(), `action="/sign-out"`) {
				t.Error("the 404 lost the sidebar")
			}
		})
	}
	t.Run("htmx", func(t *testing.T) {
		wantHXRedirect(t, s.doHTMX(t, http.MethodGet, "/users", clerk, true), "/users")
	})

	if got := countUsers(t, s); got != before {
		t.Errorf("%d users, want %d", got, before)
	}
	// other's key, name and sessions are untouched.
	s.signIn(t, "other", otherKey)
	if !s.signedInWith(t, clerk) {
		t.Error("clerk's session ended")
	}

	for _, target := range []string{"/", "/account", "/no/such/page"} {
		if strings.Contains(s.do(t, http.MethodGet, target, nil, clerk).Body.String(), `href="/users"`) {
			t.Errorf("GET %s shows a non-root user the Users entry", target)
		}
		if !strings.Contains(s.do(t, http.MethodGet, target, nil, root).Body.String(), `href="/users"`) {
			t.Errorf("GET %s hides the Users entry from root", target)
		}
	}
}

func TestAddingAUser(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)

	key := wantUserKeyCard(t, s.postForUserKey(t, "/users", url.Values{"username": {" clerk "}}, root), "clerk")
	s.signIn(t, "clerk", key)

	tests := []struct {
		name    string
		input   string
		message string
	}{
		{name: "a bad name", input: "has space", message: invalidUsername},
		{name: "no name", input: "", message: invalidUsername},
		{name: "a taken name, ignoring case", input: "CLERK", message: "That username is taken."},
		{name: "root's name", input: rootName, message: "That username is taken."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := countUsers(t, s)
			rec := s.do(t, http.MethodPost, "/users", url.Values{"username": {tt.input}}, root)
			page := s.wantRefused(t, rec, root, "/users", tt.message)
			if !strings.Contains(page.Body.String(), `name="username" value="`+tt.input+`"`) {
				t.Error("the refused name was not refilled")
			}
			if got := countUsers(t, s); got != before {
				t.Errorf("%d users, want %d", got, before)
			}
		})
	}
}

// A key root issues to someone is shown once, above the users table, to the
// full-page GET that follows the redirect. htmx turning a page of the table
// and a HEAD leave it waiting; a reload shows the table alone.
func TestANewUserKeyIsShownOnceAboveTheUsersTable(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	c := keyCookieIn(s.do(t, http.MethodPost, "/users", url.Values{"username": {"clerk"}}, root))

	htmx := httptest.NewRequest(http.MethodGet, "/users", nil)
	htmx.Header.Set("HX-Request", "true")
	htmx.Header.Set("HX-Target", "table-users")
	htmx.AddCookie(session(root))
	htmx.AddCookie(c)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, htmx)
	if body := rec.Body.String(); rec.Code != http.StatusOK || keyValue.MatchString(body) || !strings.Contains(body, `title="clerk"`) {
		t.Errorf("htmx got %d %q, want the table without the key", rec.Code, body)
	}
	if kc := keyCookieIn(rec); kc != nil {
		t.Errorf("htmx turning a page set the key cookie %v", kc)
	}
	if head := s.doWith(t, http.MethodHead, "/users", nil, session(root), c); keyCookieIn(head) != nil {
		t.Error("a HEAD request cleared the key cookie")
	}

	first := s.doWith(t, http.MethodGet, "/users", nil, session(root), c)
	key := wantUserKeyCard(t, first, "clerk")
	if kc := keyCookieIn(first); kc == nil || kc.MaxAge >= 0 {
		t.Errorf("key cookie %v was not cleared", kc)
	}
	s.signIn(t, "clerk", key)

	reload := s.doWith(t, http.MethodGet, "/users", nil, session(root), c)
	body := reload.Body.String()
	if reload.Code != http.StatusOK || keyValue.MatchString(body) || strings.Contains(body, "Access key for") || !strings.Contains(body, `id="table-users"`) {
		t.Errorf("a reload got %d, want the table alone: %s", reload.Code, body)
	}
	if strings.Contains(body, "copy-key.") {
		t.Error("the users page without a key loads the copy script")
	}
	if got := reload.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

// A refused change redirects like a successful one, so a reload never sends
// the form again. Why it was refused waits server-side for the session that
// sent it, named by a short-lived cookie, and is shown once, by the
// full-page GET that follows: htmx turning a page of the table, a HEAD, or
// another session leave it waiting.
func TestARefusalIsShownOnceOnTheUsersPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rootKey, root := s.setUp(t)
	rec := s.do(t, http.MethodPost, "/users", url.Values{"username": {"has space"}}, root)
	c := refusalCookieIn(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/users" || c == nil {
		t.Fatalf("got %d to %q with refusal cookie %v, want 303 to /users with one", rec.Code, rec.Header().Get("Location"), c)
	}
	if strings.Contains(rec.Header().Get("Location"), "space") || strings.Contains(c.Value, "space") {
		t.Error("the refusal travels in the address or the cookie")
	}
	raw := ""
	for _, line := range rec.Header().Values("Set-Cookie") {
		if strings.HasPrefix(line, refusalCookie+"=") {
			raw = line
		}
	}
	for _, want := range []string{"Path=/", "Max-Age=60", "HttpOnly", "Secure", "SameSite=Lax"} {
		if !strings.Contains(raw, want) {
			t.Errorf("Set-Cookie %q is missing %q", raw, want)
		}
	}

	htmx := httptest.NewRequest(http.MethodGet, "/users", nil)
	htmx.Header.Set("HX-Request", "true")
	htmx.Header.Set("HX-Target", "table-users")
	htmx.AddCookie(session(root))
	htmx.AddCookie(c)
	turned := httptest.NewRecorder()
	s.h.ServeHTTP(turned, htmx)
	if strings.Contains(turned.Body.String(), "toast") || refusalCookieIn(turned) != nil {
		t.Error("htmx turning a page of the table took the refusal")
	}
	if head := s.doWith(t, http.MethodHead, "/users", nil, session(root), c); refusalCookieIn(head) != nil {
		t.Error("a HEAD request took the refusal")
	}
	other := s.signIn(t, rootName, rootKey)
	if body := s.doWith(t, http.MethodGet, "/users", nil, session(other), c).Body.String(); strings.Contains(body, toastStack) {
		t.Error("another session was shown the refusal")
	}

	page := s.wantRefused(t, rec, root, "/users", invalidUsername)
	if !strings.Contains(page.Body.String(), `<script src="/static/toast-close.`) {
		t.Error("the page showing the refusal does not load toast-close.js")
	}

	t.Run("a name too long to have been typed is not refilled", func(t *testing.T) {
		long := strings.Repeat("a", maxRefilledName+1)
		page := s.wantRefused(t, s.do(t, http.MethodPost, "/users", url.Values{"username": {long}}, root), root, "/users", invalidUsername)
		if strings.Contains(page.Body.String(), long) {
			t.Error("the long name was refilled")
		}
	})
}

func TestRenamingAUser(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rootKey, root := s.setUp(t)
	rootID := s.userID(t, rootName, rootKey)
	clerkID, clerkKey := s.addUser(t, root, "clerk")
	clerk := s.signIn(t, "clerk", clerkKey)

	wantRedirect(t, s.do(t, http.MethodPost, userPath(clerkID, "rename"), url.Values{"username": {"cashier"}}, root), "/users")
	s.signIn(t, "cashier", clerkKey)
	if !s.signedInWith(t, clerk) {
		t.Error("renaming ended the user's session")
	}

	tests := []struct {
		name    string
		target  string
		input   string
		message string
	}{
		{name: "root", target: userPath(rootID, "rename"), input: "boss", message: "Root cannot be changed here."},
		{name: "a taken name", target: userPath(clerkID, "rename"), input: rootName, message: "That username is taken."},
		{name: "a bad name", target: userPath(clerkID, "rename"), input: "no/slash", message: invalidUsername},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s.wantRefused(t, s.do(t, http.MethodPost, tt.target, url.Values{"username": {tt.input}}, root), root, "/users", tt.message)
		})
	}
	for _, target := range []string{userPath(9999, "rename"), "/users/x/rename", "/users/0/rename"} {
		t.Run(target, func(t *testing.T) {
			wantNotFound(t, s.do(t, http.MethodPost, target, url.Values{"username": {"someone"}}, root))
		})
	}
	s.signIn(t, rootName, rootKey)
}

func TestDeactivatingAndReactivatingAUser(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rootKey, root := s.setUp(t)
	rootID := s.userID(t, rootName, rootKey)
	clerkID, oldKey := s.addUser(t, root, "clerk")
	clerk := s.signIn(t, "clerk", oldKey)

	wantRedirect(t, s.do(t, http.MethodPost, userPath(clerkID, "deactivate"), url.Values{}, root), "/users")
	if s.signedInWith(t, clerk) {
		t.Error("the deactivated user is still signed in")
	}
	if !s.signInFails(t, "clerk", oldKey) {
		t.Error("the deactivated user can still sign in")
	}
	if body := s.do(t, http.MethodGet, "/users", nil, root).Body.String(); !strings.Contains(body, "Deactivated") || !strings.Contains(body, `action="`+userPath(clerkID, "reactivate")+`"`) {
		t.Error("the users page does not show the user deactivated")
	}
	s.wantRefused(t, s.do(t, http.MethodPost, userPath(clerkID, "key"), url.Values{}, root), root, "/users", "That user is deactivated.")

	newKey := wantUserKeyCard(t, s.postForUserKey(t, userPath(clerkID, "reactivate"), url.Values{}, root), "clerk")
	if !s.signInFails(t, "clerk", oldKey) {
		t.Error("the old key works again")
	}
	s.signIn(t, "clerk", newKey)
	s.wantRefused(t, s.do(t, http.MethodPost, userPath(clerkID, "reactivate"), url.Values{}, root), root, "/users", "That user is already active.")

	for _, action := range []string{"deactivate", "reactivate"} {
		t.Run(action+" root", func(t *testing.T) {
			s.wantRefused(t, s.do(t, http.MethodPost, userPath(rootID, action), url.Values{}, root), root, "/users", "Root cannot be changed here.")
			wantNotFound(t, s.do(t, http.MethodPost, userPath(9999, action), url.Values{}, root))
		})
	}
	if !s.signedInWith(t, root) {
		t.Error("root's session ended")
	}
}

func TestIssuingAUserANewKey(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rootKey, root := s.setUp(t)
	rootID := s.userID(t, rootName, rootKey)
	clerkID, oldKey := s.addUser(t, root, "clerk")
	clerk := s.signIn(t, "clerk", oldKey)
	_, secret, err := s.tokens.Create(
		t.Context(),
		s.actor(t),
		s.userOf(t, clerk),
		"sync",
		auth.ScopeRead,
		auth.ExpiryNone,
	)
	if err != nil {
		t.Fatal(err)
	}

	newKey := wantUserKeyCard(t, s.postForUserKey(t, userPath(clerkID, "key"), url.Values{}, root), "clerk")
	if s.signedInWith(t, clerk) {
		t.Error("the user's session survived the new key")
	}
	if _, _, err := s.tokens.Lookup(t.Context(), secret); !errors.Is(err, auth.ErrNoToken) {
		t.Errorf("the user's token after the new key: %v, want it revoked", err)
	}
	if !s.signInFails(t, "clerk", oldKey) {
		t.Error("the old key still works")
	}
	s.signIn(t, "clerk", newKey)

	s.wantRefused(t, s.do(t, http.MethodPost, userPath(rootID, "key"), url.Values{}, root), root, "/users", "Root cannot be changed here.")
	wantNotFound(t, s.do(t, http.MethodPost, userPath(9999, "key"), url.Values{}, root))
	wantNotFound(t, s.do(t, http.MethodPost, "/users/-1/key", url.Values{}, root))
	if !s.signedInWith(t, root) {
		t.Error("root's key changed")
	}
	s.signIn(t, rootName, rootKey)
}

func TestAUserWhoIsNotRootManagesTheirOwnAccount(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, oldKey := s.addUser(t, root, "clerk")
	here := s.signIn(t, "clerk", oldKey)
	other := s.signIn(t, "clerk", oldKey)

	if rec := s.do(t, http.MethodGet, "/account", nil, here); rec.Code != http.StatusOK || strings.Count(rec.Body.String(), "This device") != 1 {
		t.Fatalf("GET /account = %d, want the account page", rec.Code)
	}
	wantRedirect(t, s.do(t, http.MethodPost, endPath(sessionID(t, s, other)), url.Values{}, here), "/account")
	if s.signedInWith(t, other) || !s.signedInWith(t, here) {
		t.Error("the wrong session ended")
	}

	another := s.signIn(t, "clerk", oldKey)
	rec := s.postForKey(t, "/account/key", url.Values{}, here)
	newKey := keyIn(t, rec)
	if !strings.Contains(rec.Body.String(), `href="/account"`) {
		t.Error("Continue does not lead back to the account")
	}
	if !s.signedInWith(t, here) || s.signedInWith(t, another) {
		t.Error("want this session kept and the other ended")
	}
	if !s.signInFails(t, "clerk", oldKey) {
		t.Error("the old key still works")
	}
	s.signIn(t, "clerk", newKey)
}

// Every change on the users page carries the table's page in its form, so
// the answer returns there. Only a whole number above 1 is kept; anything
// else, including an address, leads to the first page.
func TestUserChangesReturnToTheirPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	for i := range 22 {
		if _, _, err := s.site.users.Add(t.Context(), s.actor(t), fmt.Sprintf("user%02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	page2 := s.do(t, http.MethodGet, "/users?users.page=2", nil, root).Body.String()
	for _, action := range []string{"rename", "deactivate", "key"} {
		form := regexp.MustCompile(`<form method="post" action="/users/\d+/` + action + `"[^>]*><input type="hidden" name="users\.page" value="2">`)
		if n := len(form.FindAllString(page2, -1)); n != 3 {
			t.Errorf("%d %s forms on page 2 carry the page, want one per row (3)", n, action)
		}
	}
	id := func(name string) int64 {
		users, _, err := s.site.users.List(t.Context(), 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range users {
			if u.Name == name {
				return u.ID
			}
		}
		t.Fatalf("no user %s", name)
		return 0
	}

	t.Run("rename", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, userPath(id("user20"), "rename"), url.Values{"username": {"renamed20"}, "users.page": {"2"}}, root)
		wantRedirect(t, rec, "/users?users.page=2")
	})
	t.Run("deactivate", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, userPath(id("user21"), "deactivate"), url.Values{"users.page": {"2"}}, root)
		wantRedirect(t, rec, "/users?users.page=2")
	})
	t.Run("reactivate shows the key on that page", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, userPath(id("user21"), "reactivate"), url.Values{"users.page": {"2"}}, root)
		wantUserKeyCard(t, s.followToUsers(t, rec, root, "/users?users.page=2"), "user21")
	})
	t.Run("a new key shows on that page", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, userPath(id("renamed20"), "key"), url.Values{"users.page": {"2"}}, root)
		page := s.followToUsers(t, rec, root, "/users?users.page=2")
		wantUserKeyCard(t, page, "renamed20")
		if !strings.Contains(page.Body.String(), "Showing 21–23 of 23") {
			t.Error("the key card is not shown on page 2 of the table")
		}
	})
	t.Run("a refused change shows that page", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, userPath(id("renamed20"), "rename"), url.Values{"username": {rootName}, "users.page": {"2"}}, root)
		page := s.wantRefused(t, rec, root, "/users?users.page=2", "That username is taken.")
		if !strings.Contains(page.Body.String(), "Showing 21–23 of 23") {
			t.Error("the refusal does not show page 2 of the table")
		}
	})
	for _, value := range []string{"", "1", "0", "-2", "two", "2x", "//evil.example", "/users?users.page=2", "99999999999999999999"} {
		t.Run("page "+strconv.Quote(value)+" is dropped", func(t *testing.T) {
			rec := s.do(t, http.MethodPost, userPath(id("user00"), "rename"), url.Values{"username": {"user00"}, "users.page": {value}}, root)
			wantRedirect(t, rec, "/users")
		})
	}
}

// serveFailing sends a GET for target to h as the session token with
// cookies, after the session is looked up, on a context already cancelled,
// so every read the handler makes fails.
func (s *testSite) serveFailing(t *testing.T, h http.HandlerFunc, target, token string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.AddCookie(session(token))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	who, ok, err := s.site.lookup(req)
	if err != nil || !ok {
		t.Fatalf("lookup = %v, %v", ok, err)
	}
	ctx, cancel := context.WithCancel(context.WithValue(req.Context(), currentUserKey{}, who))
	cancel()
	rec := httptest.NewRecorder()
	h(rec, req.WithContext(ctx))
	return rec
}

func TestAFailedUsersPageLeavesTheKeyWaiting(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerkID, _ := s.addUser(t, root, "clerk")
	issued := s.do(t, http.MethodPost, userPath(clerkID, "key"), url.Values{}, root)
	c := keyCookieIn(issued)
	if c == nil {
		t.Fatal("no key cookie")
	}

	failed := s.serveFailing(t, s.site.listUsers, "/users", root, c)
	if failed.Code != http.StatusInternalServerError || keyValue.MatchString(failed.Body.String()) {
		t.Fatalf("got %d, want a 500 with no key", failed.Code)
	}
	if got := keyCookieIn(failed); got != nil {
		t.Errorf("the failed page set the key cookie %v", got)
	}

	wantUserKeyCard(t, s.doWith(t, http.MethodGet, "/users", nil, session(root), c), "clerk")
}

// Opening Rename puts the cursor in the name field in every browser: the
// field says so with autofocus instead of leaving it to the dialog's pick.
func TestRenameFocusesTheName(t *testing.T) {
	t.Parallel()
	body := renderPage(t, usersPage{
		viewer: viewer{Username: rootName, IsRoot: true},
		Users:  []auth.User{{ID: 2, Name: "clerk"}},
		Pager:  pager{Table: "users", Page: 1, Last: 1, Total: 1, From: 1, To: 1},
	}).Body.String()
	field := regexp.MustCompile(`<input type="text" id="rename-2-name"[^>]*>`).FindString(body)
	if field == "" {
		t.Fatal("no rename field")
	}
	if !regexp.MustCompile(`\sautofocus[\s>]`).MatchString(field) {
		t.Errorf("rename field %s has no autofocus", field)
	}
	if n := strings.Count(body, "autofocus"); n != 1 {
		t.Errorf("%d autofocus attributes, want only the rename field's", n)
	}
}

// Every form that changes a user sends the version the page was read at.
func TestUserFormsCarryTheUsersVersion(t *testing.T) {
	t.Parallel()
	body := renderPage(t, usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Users: []auth.User{
		{ID: 1, Name: rootName, IsRoot: true, CreatedAt: signedIn, KeyIssuedAt: signedIn, Version: 11},
		{ID: 7, Name: "alice", CreatedAt: signedIn, KeyIssuedAt: signedIn, Version: 5},
		{ID: 9, Name: "carol", CreatedAt: signedIn, KeyIssuedAt: signedIn, DeactivatedAt: signedIn, Version: 8},
	}}).Body.String()

	tests := []struct {
		name   string
		action string
		want   string
	}{
		{name: "rename", action: userPath(7, "rename"), want: "5"},
		{name: "new key", action: userPath(7, "key"), want: "5"},
		{name: "deactivate", action: userPath(7, "deactivate"), want: "5"},
		{name: "reactivate", action: userPath(9, "reactivate"), want: "8"},
		{name: "rename of another row", action: userPath(9, "rename"), want: "8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			form := regexp.MustCompile(`(?s)<form method="post" action="` + regexp.QuoteMeta(tt.action) + `"[^>]*>(.*?)</form>`)
			m := form.FindStringSubmatch(body)
			if m == nil {
				t.Fatalf("no form posting to %s", tt.action)
			}
			if !strings.Contains(m[1], `<input type="hidden" name="version" value="`+tt.want+`">`) {
				t.Errorf("form %s = %s, want a hidden version %s", tt.action, m[1], tt.want)
			}
		})
	}
	// Root's row has none of these forms.
	if strings.Contains(body, `action="/users/1/`) {
		t.Error("root has a change form")
	}
}

// A form read before another change is refused with a toast and changes
// nothing, whichever change it asks for.
func TestAStaleUserFormIsRefusedAndChangesNothing(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerkID, clerkKey := s.addUser(t, root, "clerk")
	stale := s.storedUser(t, clerkID).Version
	// Someone else renames the user after the page was read.
	if err := s.site.users.Rename(t.Context(), s.actor(t), clerkID, "cashier", stale); err != nil {
		t.Fatal(err)
	}
	now := s.storedUser(t, clerkID)

	tests := []struct {
		name   string
		action string
		form   url.Values
	}{
		{name: "rename", action: "rename", form: url.Values{"username": {"teller"}}},
		{name: "new key", action: "key", form: url.Values{}},
		{name: "deactivate", action: "deactivate", form: url.Values{}},
		{name: "reactivate", action: "reactivate", form: url.Values{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.form.Set("version", strconv.FormatInt(stale, 10))
			rec := s.do(t, http.MethodPost, userPath(clerkID, tt.action), tt.form, root)

			s.wantRefused(t, rec, root, "/users", userStale)
			if got := s.storedUser(t, clerkID); got != now {
				t.Errorf("user = %+v, want it unchanged at %+v", got, now)
			}
			s.signIn(t, "cashier", clerkKey) // the key was not replaced
		})
	}
}

// A form with no version, or one no page could have sent, is not read.
func TestAUserFormWithoutAVersionIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerkID, _ := s.addUser(t, root, "clerk")

	for _, version := range []string{"", "x", "0", "-1"} {
		t.Run("version "+version, func(t *testing.T) {
			form := url.Values{"username": {"cashier"}, "version": {version}}
			if rec := s.do(t, http.MethodPost, userPath(clerkID, "rename"), form, root); rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
		})
	}
	if got := s.storedUser(t, clerkID).Name; got != "clerk" {
		t.Errorf("name = %q, want it unchanged", got)
	}
}

// storedUser reads user id as it is stored now.
func (s *testSite) storedUser(t *testing.T, id int64) auth.User {
	t.Helper()
	user, err := s.site.users.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return user
}
