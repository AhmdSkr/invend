package web

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
)

// hostile is markup a user could put in a field. Every page renders it, so the
// no-<script> check below also proves it is escaped.
const hostile = `"><script>alert(1)</script><style>`

var signedIn = time.Date(2026, 3, 1, 9, 30, 0, 0, time.UTC)

// samplePages holds one of every page, with the data that exercises it.
var samplePages = []struct {
	name string
	page page
	want []string
}{
	{name: "sign-in", page: signInPage{}, want: []string{`action="/sign-in"`, `name="username"`, `name="key"`, "<title>Sign in · Invend</title>"}},
	{name: "sign-in after a failure", page: signInPage{Username: hostile, Error: hostile}, want: []string{`role="alert"`, "&lt;script&gt;"}},
	{name: "setup", page: setupPage{Error: hostile}, want: []string{`action="/setup"`, `name="code"`, `name="username"`}},
	{name: "own key", page: keyPage{
		viewer: viewer{Username: hostile}, newKey: newKey{Owner: hostile, Key: "inu_" + strings.Repeat("cd", 32), IsOwn: true}, Next: "/account",
	}, want: []string{
		`value="inu_cdcd`, "readonly", "It will not be shown again", "Your new access key", "Sign in with it from now on.",
		`<a href="/account" class="btn btn-primary btn-sm">Continue</a>`, `<svg xmlns="http://www.w3.org/2000/svg"`, `role="img"`,
		`<button type="button" data-copy class="btn join-item">Copy</button>`, "Account · Invend",
	}},
	{name: "key gone", page: errorPage{viewer: viewer{Username: hostile, IsRoot: true}, Status: http.StatusGone, Message: keyGone}, want: []string{
		"Key no longer available", "already shown or has expired", `class="problem-icon tone-warning`,
		`<a href="/account" class="btn btn-sm btn-primary">Go to Account</a>`, `<a href="/users" class="btn btn-sm">Go to Users</a>`,
	}},
	{name: "home", page: homePage{viewer: viewer{Username: hostile}}, want: []string{`action="/sign-out"`, `href="/account"`, "menu-active", "Home · Invend"}},
	{name: "account", page: accountPage{viewer: viewer{Username: hostile}, Sessions: []sessionRow{
		{ID: 1, Device: hostile, Started: signedIn, LastUsed: signedIn, Current: true},
		{ID: 42, Device: "Firefox on Linux", Started: signedIn, LastUsed: signedIn.Add(time.Hour)},
	}}, want: []string{
		`action="/sign-out"`, `href="/account"`, "This device", `action="/account/sessions/42/end"`,
		`action="/account/sessions/end-others"`, `action="/account/key"`, "1 Mar 2026, 10:30 UTC", `datetime="2026-03-01T09:30:00Z"`,
	}},
	{name: "account with tokens", page: accountPage{
		viewer:     viewer{Username: "clerk"},
		Sessions:   []sessionRow{{ID: 1, Device: "Firefox on Linux", Started: signedIn, LastUsed: signedIn, Current: true}},
		Toasts:     []toast{{Text: hostile, IsError: true}},
		TokenLabel: hostile,
		Tokens: tokenList{Base: "/account/tokens", Pager: pager{Table: "tokens", Page: 1, Last: 1, Total: 3, From: 1, To: 3}, Rows: []tokenRow{
			{ID: 5, Label: hostile, Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenLive},
			{ID: 6, Label: "backup", Scope: auth.ScopeReadWrite, Created: signedIn, Expires: signedIn.Add(30 * 24 * time.Hour), LastUsed: signedIn.Add(time.Hour), Status: auth.TokenExpired},
			{ID: 7, Label: "old", Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenRevoked},
		}},
	}, want: []string{
		`action="/account/tokens"`, `name="label"`, `name="scope"`, `name="expiry"`, `<option value="never">Never</option>`,
		`id="table-tokens"`, `action="/account/tokens/5/revoke"`, `<td class="cell-tint cell-success">Live</td>`,
		`<td class="cell-tint cell-warning">Expired</td>`, `<td class="cell-tint cell-neutral">Revoked</td>`, "Read and write",
		`datetime="2026-03-31T09:30:00Z"`, "Showing 1–3 of 3", `<div class="toast toast-bottom toast-end page-toasts">`,
	}},
	{name: "account with no tokens", page: accountPage{viewer: viewer{Username: "clerk"}, Tokens: tokenList{Base: "/account/tokens", Pager: pager{Table: "tokens", Page: 1, Last: 1}}},
		want: []string{`id="table-tokens"`, "No API tokens yet."}},
	{name: "new token", page: tokenPage{viewer: viewer{Username: hostile}, Label: hostile, Scope: auth.ScopeReadWrite, Secret: "int_" + strings.Repeat("ef", 32)}, want: []string{
		`value="int_efef`, "readonly", "Your new API token", "It will not be shown again", "Scope: Read and write.",
		`<a href="/account" class="btn btn-primary btn-sm">Continue</a>`, `<button type="button" data-copy class="btn join-item">Copy</button>`, "Account · Invend",
	}},
	{name: "token gone", page: errorPage{viewer: viewer{Username: "clerk"}, Status: http.StatusGone, custom: &goneToken}, want: []string{
		"Token no longer available", "revoke it and make a new one", `class="problem-icon tone-warning`,
		`<a href="/account" class="btn btn-sm btn-primary">Go to Account</a>`,
	}},
	{name: "user tokens", page: userTokensPage{
		viewer: viewer{Username: "root", IsRoot: true},
		User:   auth.User{ID: 2, Name: hostile},
		Tokens: tokenList{Base: "/users/2/tokens", Owner: hostile, Pager: pager{Table: "tokens", Page: 1, Last: 1, Total: 1, From: 1, To: 1}, Rows: []tokenRow{
			{ID: 9, Label: "sync", Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenLive},
		}},
	}, want: []string{
		`id="table-tokens"`, `action="/users/2/tokens/9/revoke"`, "API tokens of &#34;&gt;&lt;script&gt;", `href="/users"`, "menu-active",
	}},
	{name: "users", page: usersPage{
		viewer: viewer{Username: hostile, IsRoot: true}, AddName: hostile,
		Toasts: []toast{{Text: hostile, IsError: true}, {Text: "Second message.", IsError: true}},
		Users: []auth.User{
			{ID: 1, Name: "admin", IsRoot: true, CreatedAt: signedIn, KeyIssuedAt: signedIn},
			{ID: 2, Name: hostile, CreatedAt: signedIn, KeyIssuedAt: signedIn},
			{ID: 3, Name: "gone", CreatedAt: signedIn, KeyIssuedAt: signedIn, DeactivatedAt: signedIn},
		},
		Pager: pager{Table: "users", Page: 1, Last: 1, Total: 3, From: 1, To: 3},
	}, want: []string{
		`href="/users"`, `id="table-users"`, `action="/users"`, `action="/users/2/rename"`, `action="/users/2/key"`,
		`action="/users/2/deactivate"`, `action="/users/3/reactivate"`, ">Root<",
		`<td class="cell-tint cell-neutral"><span class="tooltip"><span tabindex="0">Deactivated</span>` +
			`<span class="tooltip-content">Since <time datetime="2026-03-01T09:30:00Z">1 Mar 2026, 09:30 UTC</time></span></span></td>`, "Showing 1–3 of 3", "Add User",
		`<div class="toast toast-bottom toast-end page-toasts">`, "Second message.",
	}},
	{name: "users with a new key", page: usersPage{
		viewer: viewer{Username: "root", IsRoot: true},
		NewKey: &newKey{Owner: hostile, Key: "inu_" + strings.Repeat("ab", 32)},
		Users:  []auth.User{{ID: 1, Name: "admin", IsRoot: true, CreatedAt: signedIn, KeyIssuedAt: signedIn}},
		Pager:  pager{Table: "users", Page: 1, Last: 1, Total: 1, From: 1, To: 1},
	}, want: []string{
		`value="inu_abab`, "readonly", "It will not be shown again", `<svg xmlns="http://www.w3.org/2000/svg"`, `role="img"`,
		"Access key for &#34;&gt;&lt;script&gt;", "Give it to &#34;&gt;&lt;script&gt;",
		`<button type="button" data-copy class="btn join-item">Copy</button>`, `id="table-users"`, "Users · Invend",
	}},
	{name: "error, signed in", page: errorPage{viewer: viewer{Username: "root"}, Status: http.StatusNotFound, Message: hostile}, want: []string{
		"Page not found", `action="/sign-out"`, "&lt;script&gt;", "Page not found · Invend",
	}},
	{name: "error, signed out", page: errorPage{Status: http.StatusForbidden, Message: "Forbidden"}, want: []string{
		"Not allowed", "<title>Not allowed · Invend</title>", `<a href="/sign-in" class="btn btn-sm btn-primary">Sign in</a>`,
	}},
}

func renderPage(t *testing.T, p page) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := sitePages.render(rec, http.StatusOK, p); err != nil {
		t.Fatalf("render: %v", err)
	}
	return rec
}

func TestEveryTemplateHasASample(t *testing.T) {
	sampled := map[string]bool{}
	for _, s := range samplePages {
		sampled[s.page.templateName()] = true
	}
	for name := range sitePages.pages {
		if !sampled[name] {
			t.Errorf("template %q has no sample page", name)
		}
	}
}

// scriptTag is the only form of script tag a page may have: a file from its
// hashed static URL, deferred, with nothing inline. The group is the file's
// name without its hash.
var scriptTag = regexp.MustCompile(`<script src="/static/([a-z.-]+)\.[0-9a-f]{12}\.js" defer></script>`)

// pageScripts lists the scripts each page loads, in order. Every page in the
// layout loads htmx; a page loads a script of its own only if it uses it.
// sampleScripts overrides it for a sample that uses more than its page's usual.
var pageScripts = map[string][]string{
	"home":        {"htmx.min.js"},
	"error":       {"htmx.min.js"},
	"key":         {"htmx.min.js", "copy-key.js"},
	"account":     {"htmx.min.js", "local-time.js", "dialog-commands.js"},
	"users":       {"htmx.min.js", "local-time.js", "dialog-commands.js"},
	"token":       {"htmx.min.js", "copy-key.js"},
	"user-tokens": {"htmx.min.js", "local-time.js", "dialog-commands.js"},
}

var sampleScripts = map[string][]string{
	"account with tokens":  {"htmx.min.js", "local-time.js", "dialog-commands.js", "toast-close.js"},
	"users":                {"htmx.min.js", "local-time.js", "dialog-commands.js", "toast-close.js"},
	"error, signed out":    {},
	"users with a new key": {"htmx.min.js", "local-time.js", "dialog-commands.js", "copy-key.js"},
}

// eventHandler finds an on*= attribute, such as onclick, inside a tag.
var eventHandler = regexp.MustCompile(`(?i)<[^>]*\son[a-z]+\s*=`)

// confirmDialog is a change asked for by a button that opens a modal dialog,
// where Cancel closes it and only Confirm posts.
type confirmDialog struct {
	id      string // the dialog's id, unique on the page
	trigger string // the label of the button that opens it
	title   string
	says    string // text the dialog's sentence must hold, such as the user's name
	action  string // the route Confirm posts to
	confirm string // Confirm's colour class
}

// wantConfirmDialog checks body has d's trigger and d's dialog, each once.
func wantConfirmDialog(t *testing.T, body string, d confirmDialog) {
	t.Helper()
	id := regexp.QuoteMeta(d.id)
	trigger := regexp.MustCompile(`<button type="button" command="show-modal" commandfor="` + id + `" class="btn [^"]*">` +
		regexp.QuoteMeta(d.trigger) + `</button>`)
	if n := len(trigger.FindAllString(body, -1)); n != 1 {
		t.Errorf("%d buttons %q open #%s, want 1", n, d.trigger, d.id)
	}
	dialog := regexp.MustCompile(`<dialog id="` + id + `" class="modal" aria-labelledby="` + id + `-title">\s*` +
		`<div class="modal-box[^"]*">\s*` +
		`<h3 id="` + id + `-title" class="[^"]*">` + regexp.QuoteMeta(d.title) + `</h3>\s*` +
		`<p class="[^"]*">((?:[^<]|<time datetime="[^"]+">[^<]*</time>)+)</p>\s*` +
		`<div class="modal-action">\s*` +
		`<button type="button" command="close" commandfor="` + id + `" class="btn[^"]*">Cancel</button>\s*` +
		`<form method="post" action="` + regexp.QuoteMeta(d.action) + `">` +
		`(?:<input type="hidden" name="[a-z]+\.page" value="\d+">)?` +
		`<button type="submit" class="btn ` + regexp.QuoteMeta(d.confirm) + ` btn-sm">Confirm</button></form>\s*` +
		`</div>\s*</div>\s*` +
		`<form method="dialog" class="modal-backdrop"><button>Close</button></form>\s*</dialog>`)
	m := dialog.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no dialog #%s titled %q whose Confirm (%s) posts to %s", d.id, d.title, d.confirm, d.action)
	}
	if !strings.Contains(m[1], d.says) {
		t.Errorf("dialog #%s says %q, want it to mention %q", d.id, m[1], d.says)
	}
	if n := strings.Count(body, `id="`+d.id+`"`); n != 1 {
		t.Errorf("id %q appears %d times, want 1", d.id, n)
	}
}

func TestPagesRender(t *testing.T) {
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			rec := renderPage(t, tt.page)
			body := rec.Body.String()

			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			// The pages must work under a CSP that allows no inline script or
			// style. Scripts load from files only, and only on the pages that
			// use them; the card pages, where keys are typed, run none.
			got := []string{}
			for _, m := range scriptTag.FindAllStringSubmatch(body, -1) {
				got = append(got, m[1]+".js")
			}
			want, ok := sampleScripts[tt.name]
			if !ok {
				want = pageScripts[tt.page.templateName()]
			}
			if !slices.Equal(got, want) {
				t.Errorf("page loads scripts %v, want %v", got, want)
			}
			rest := strings.ToLower(scriptTag.ReplaceAllString(body, ""))
			for _, banned := range []string{"<script", "style=", "<style", "javascript:"} {
				if strings.Contains(rest, banned) {
					t.Errorf("page contains %q", banned)
				}
			}
			if m := eventHandler.FindString(body); m != "" {
				t.Errorf("page has an event handler attribute: %q", m)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
		})
	}
}

// Times are written in UTC whatever zone they come in, both in the datetime
// attribute local-time.js reads and in the text shown without script.
func TestTimesRenderInUTC(t *testing.T) {
	at := time.Date(2026, 3, 1, 11, 30, 0, 0, time.FixedZone("UTC+2", 2*60*60))
	const want = `<time datetime="2026-03-01T09:30:00Z">1 Mar 2026, 09:30 UTC</time>`
	pages := []page{
		accountPage{viewer: viewer{Username: rootName}, Sessions: []sessionRow{{ID: 1, Device: "Firefox", Started: at, LastUsed: at}}},
		usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Users: []auth.User{{ID: 2, Name: "ann", CreatedAt: at, KeyIssuedAt: at, DeactivatedAt: at}}},
	}
	for _, p := range pages {
		if body := renderPage(t, p).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s page has no %s", p.templateName(), want)
		}
	}
}

func TestSignedOutErrorHasNoNavigation(t *testing.T) {
	body := renderPage(t, errorPage{Status: 404, Message: "Not found"}).Body.String()
	for _, absent := range []string{"drawer", "/sign-out", "/account"} {
		if strings.Contains(body, absent) {
			t.Errorf("signed-out page contains %q", absent)
		}
	}
}

// iconPaths holds the start of each error icon's path, which tells the icons
// apart in a rendered page.
var iconPaths = map[string]string{
	"search":  `<path d="m21 21-5.197-5.197`,
	"key":     `<path d="M15.75 5.25a3 3 0 0 1 3 3`,
	"clock":   `<path d="M12 6v6h4.5`,
	"warning": `<path d="M12 9v3.75m-9.303`,
	"alert":   `<path d="M12 9v3.75m9-.75`,
	"blocked": `<path d="M18.364 18.364`,
	"lock":    `<path d="M16.5 10.5V6.75`,
}

// errorAction finds the buttons of the error page.
var errorAction = regexp.MustCompile(`<a href="([^"]+)" class="btn btn-sm( btn-primary)?">([^<]+)</a>`)

// Every status the error page shows gets its own heading, icon and tint, and
// the buttons that lead on from it: home when signed in, the account page
// (and the users page for root) for a gone key, and only signing in when
// signed out, inside the standalone card with no navigation.
func TestErrorPageForEachStatus(t *testing.T) {
	home := action{Label: "Back to home", Href: "/", IsPrimary: true}
	signIn := []action{{Label: "Sign in", Href: "/sign-in", IsPrimary: true}}
	tests := []struct {
		name        string
		page        errorPage
		wantTitle   string
		wantIcon    string
		wantTone    string
		wantActions []action
	}{
		{name: "400 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 400}, wantTitle: "Request not understood", wantIcon: "alert", wantTone: "warning", wantActions: []action{home}},
		{name: "401 signed out", page: errorPage{Status: 401}, wantTitle: "Sign in needed", wantIcon: "lock", wantTone: "primary", wantActions: signIn},
		{name: "403 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 403}, wantTitle: "Not allowed", wantIcon: "blocked", wantTone: "error", wantActions: []action{home}},
		{name: "403 signed out", page: errorPage{Status: 403}, wantTitle: "Not allowed", wantIcon: "blocked", wantTone: "error", wantActions: signIn},
		{name: "404 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 404}, wantTitle: "Page not found", wantIcon: "search", wantTone: "primary", wantActions: []action{home}},
		{name: "404 signed out", page: errorPage{Status: 404}, wantTitle: "Page not found", wantIcon: "search", wantTone: "primary", wantActions: signIn},
		{name: "405 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 405}, wantTitle: "Not available this way", wantIcon: "alert", wantTone: "warning", wantActions: []action{home}},
		{name: "410 for a user", page: errorPage{viewer: viewer{Username: "ann"}, Status: 410}, wantTitle: "Key no longer available", wantIcon: "key", wantTone: "warning", wantActions: []action{
			{Label: "Go to Account", Href: "/account", IsPrimary: true}, {Label: "Back to home", Href: "/"},
		}},
		{name: "410 for root", page: errorPage{viewer: viewer{Username: "root", IsRoot: true}, Status: 410}, wantTitle: "Key no longer available", wantIcon: "key", wantTone: "warning", wantActions: []action{
			{Label: "Go to Account", Href: "/account", IsPrimary: true}, {Label: "Go to Users", Href: "/users"}, {Label: "Back to home", Href: "/"},
		}},
		{name: "413 signed out", page: errorPage{Status: 413}, wantTitle: "Request too large", wantIcon: "alert", wantTone: "warning", wantActions: signIn},
		{name: "429 signed out", page: errorPage{Status: 429}, wantTitle: "Too many attempts", wantIcon: "clock", wantTone: "warning", wantActions: signIn},
		{name: "500 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 500}, wantTitle: "Something went wrong", wantIcon: "warning", wantTone: "error", wantActions: []action{home}},
		{name: "500 signed out", page: errorPage{Status: 500}, wantTitle: "Something went wrong", wantIcon: "warning", wantTone: "error", wantActions: signIn},
		{name: "another server error", page: errorPage{Status: 503}, wantTitle: "Something went wrong", wantIcon: "warning", wantTone: "error", wantActions: signIn},
		{name: "another refusal", page: errorPage{viewer: viewer{Username: "ann"}, Status: 418}, wantTitle: "Request not completed", wantIcon: "alert", wantTone: "warning", wantActions: []action{home}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			body := renderPage(t, tt.page).Body.String()

			for _, want := range []string{
				`<h2 class="card-title">` + tt.wantTitle + `</h2>`,
				`class="problem-icon tone-` + tt.wantTone + ` `,
				iconPaths[tt.wantIcon],
				`tabular-nums text-base-content/30">` + strconv.Itoa(tt.page.Status) + `</p>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			for name, path := range iconPaths {
				if name != tt.wantIcon && strings.Contains(body, path) {
					t.Errorf("page also shows the %q icon", name)
				}
			}

			got := []action{}
			for _, m := range errorAction.FindAllStringSubmatch(body, -1) {
				got = append(got, action{Label: m[3], Href: m[1], IsPrimary: m[2] != ""})
			}
			if !slices.Equal(got, tt.wantActions) {
				t.Errorf("actions = %v, want %v", got, tt.wantActions)
			}

			isSignedIn := tt.page.Username != ""
			inLayout := strings.Contains(body, tt.wantTitle+" · Invend</title>") && strings.Contains(body, `action="/sign-out"`)
			inCard := strings.Contains(body, "<title>"+tt.wantTitle+" · Invend</title>") && !strings.Contains(body, "drawer")
			if isSignedIn && !inLayout {
				t.Error("signed in, the page is not inside the app layout")
			}
			if !isSignedIn && !inCard {
				t.Error("signed out, the page is not on the standalone card")
			}
		})
	}
}

// A server error never shows what went wrong, whatever message it was given.
func TestServerErrorPageHidesTheCause(t *testing.T) {
	const cause = "pq: relation users does not exist at /srv/invend/db.go:42"
	for _, p := range []errorPage{
		{Status: http.StatusInternalServerError, Message: cause},
		{viewer: viewer{Username: "ann"}, Status: http.StatusServiceUnavailable, Message: cause},
	} {
		body := renderPage(t, p).Body.String()
		if strings.Contains(body, "pq:") || strings.Contains(body, "db.go") {
			t.Errorf("%d page shows the cause", p.Status)
		}
		if !strings.Contains(body, serverFault) {
			t.Errorf("%d page does not say the server could not finish", p.Status)
		}
	}
}

// A refusal shows the handler's own sentence in place of the status's.
func TestErrorPageShowsTheHandlersMessage(t *testing.T) {
	body := renderPage(t, errorPage{Status: http.StatusMethodNotAllowed, Message: "Open this page in a browser."}).Body.String()
	if !strings.Contains(body, "Open this page in a browser.") || strings.Contains(body, "cannot be opened this way") {
		t.Error("the page does not show the handler's message in place of its own")
	}
}

// Signed in, the top bar shows a short form of the error's heading, so it
// fits beside the menu button and the viewer's name on a phone; the card and
// the tab keep the full heading.
func TestErrorPageTopBarShowsTheShortTitle(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		wantTitle string
		wantBar   string
	}{
		{name: "400", status: http.StatusBadRequest, wantTitle: "Request not understood", wantBar: "Bad request"},
		{name: "403", status: http.StatusForbidden, wantTitle: "Not allowed", wantBar: "Not allowed"},
		{name: "404", status: http.StatusNotFound, wantTitle: "Page not found", wantBar: "Not found"},
		{name: "405", status: http.StatusMethodNotAllowed, wantTitle: "Not available this way", wantBar: "Not available"},
		{name: "410", status: http.StatusGone, wantTitle: "Key no longer available", wantBar: "Key gone"},
		{name: "413", status: http.StatusRequestEntityTooLarge, wantTitle: "Request too large", wantBar: "Too large"},
		{name: "429", status: http.StatusTooManyRequests, wantTitle: "Too many attempts", wantBar: "Too many tries"},
		{name: "500", status: http.StatusInternalServerError, wantTitle: "Something went wrong", wantBar: "Server error"},
		{name: "another refusal", status: http.StatusTeapot, wantTitle: "Request not completed", wantBar: "Not completed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			body := renderPage(t, errorPage{viewer: viewer{Username: "ann"}, Status: tt.status}).Body.String()
			// The bar shows the status's icon before its title, as other
			// pages show their section's.
			_, bar, _ := strings.Cut(body, `<div class="flex items-center gap-2 min-w-0">`)
			bar, _, _ = strings.Cut(bar, "<h1")
			if !strings.Contains(bar, `<span class="size-7 shrink-0"><svg`) {
				t.Errorf("the top bar shows no icon: %q", bar)
			}
			for _, want := range []string{
				`<h1 class="text-xl font-bold truncate">` + tt.wantBar + `</h1>`,
				`<h2 class="card-title">` + tt.wantTitle + `</h2>`,
				"<title>" + tt.wantTitle + " · Invend</title>",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
		})
	}
	// Other pages keep their one title in the bar.
	if body := renderPage(t, homePage{viewer: viewer{Username: "ann"}}).Body.String(); !strings.Contains(body, `<h1 class="text-xl font-bold truncate">Home</h1>`) {
		t.Error("the home page's top bar does not show its title")
	}
}

// pageTitle is the one format every page's title takes, inside the app and
// on the standalone card alike.
var pageTitle = regexp.MustCompile(`<title>[^<·—]+ · Invend</title>`)

func TestEveryPageTitleEndsWithInvend(t *testing.T) {
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			body := renderPage(t, tt.page).Body.String()
			if n := len(pageTitle.FindAllString(body, -1)); n != 1 || strings.Count(body, "<title>") != 1 {
				t.Errorf("page has %d titles in the form \"<Title> · Invend\", want its only one", n)
			}
		})
	}
}

// dotGridSamples are the sample pages that show the animated dot grid in
// place of the floating blobs: the users page, with or without a new key,
// and root's page of a user's tokens.
var dotGridSamples = map[string]bool{"users": true, "users with a new key": true, "user tokens": true}

// A page opts into the dot grid by holding it, and the stylesheet then hides
// the blobs, which only the layout draws.
func TestDotGridReplacesTheBlobs(t *testing.T) {
	const grid = `<div class="dot-grid" aria-hidden="true"></div>`
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			body := renderPage(t, tt.page).Body.String()
			want := 0
			if dotGridSamples[tt.name] {
				want = 1
			}
			if got := strings.Count(body, grid); got != want {
				t.Errorf("page holds the dot grid %d times, want %d", got, want)
			}
		})
	}
	if css := string(embeddedFile(t, "app.css")); !strings.Contains(css, "body:has(.dot-grid) .bg-blobs{display:none}") {
		t.Error("the stylesheet does not hide the blobs on a page with the dot grid")
	}
}

// Page messages show as toasts: one fixed stack holding each message with a
// close button that works without script. A page with no message renders no
// stack at all, so its layout is as it was.
func TestPageMessagesShowAsToasts(t *testing.T) {
	const stack = `<div class="toast toast-bottom toast-end page-toasts">`
	t.Run("several messages stack", func(t *testing.T) {
		p := usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Toasts: []toast{
			{Text: "First.", IsError: true}, {Text: "Second."},
		}}
		body := renderPage(t, p).Body.String()
		if n := strings.Count(body, stack); n != 1 {
			t.Fatalf("%d toast stacks, want 1", n)
		}
		toasts := body[strings.Index(body, stack):]
		for _, want := range []string{
			`<div role="alert" class="alert alert-error max-w-sm shadow-lg">`, "<span>First.</span>",
			`<div role="status" class="alert alert-success max-w-sm shadow-lg">`, "<span>Second.</span>",
		} {
			if !strings.Contains(toasts, want) {
				t.Errorf("toast stack is missing %q", want)
			}
		}
		closer := `<label class="toast-close btn btn-ghost btn-xs btn-square">
      <input type="checkbox" class="sr-only" aria-label="Close message">`
		if n := strings.Count(toasts, closer); n != 2 {
			t.Errorf("%d close buttons, want one per toast", n)
		}
		// The script that closes them after a while loads with them.
		if !strings.Contains(body, `<script src="/static/toast-close.`) {
			t.Error("a page with toasts does not load toast-close.js")
		}
	})
	t.Run("no message, no stack", func(t *testing.T) {
		for _, p := range []page{
			homePage{viewer: viewer{Username: rootName}},
			accountPage{viewer: viewer{Username: rootName}},
			usersPage{viewer: viewer{Username: rootName, IsRoot: true}},
		} {
			if body := renderPage(t, p).Body.String(); strings.Contains(body, "toast") || strings.Contains(body, `role="alert"`) {
				t.Errorf("%s page without a message shows a toast", p.templateName())
			}
		}
	})
	t.Run("the stylesheet places and closes them", func(t *testing.T) {
		css := string(embeddedFile(t, "app.css"))
		for _, want := range []string{".toast{", ".toast-bottom{", ".toast-end{", ".page-toasts>:has(>.toast-close :checked){display:none}"} {
			if !strings.Contains(css, want) {
				t.Errorf("app.css is missing %q", want)
			}
		}
		// The stack sits above the bottom safe area, with a 1rem gutter at
		// either side measured from the viewport without its scrollbar.
		rule := regexp.MustCompile(`\.toast\.page-toasts\{([^}]*)\}`).FindStringSubmatch(css)
		if rule == nil {
			t.Fatal("app.css does not place the page's toast stack")
		}
		for _, want := range []string{
			"bottom:calc(1rem + env(safe-area-inset-bottom,0px))",
			"inset-inline-end:calc(1rem + env(safe-area-inset-right,0px))",
			"max-width:calc(100% - 2rem - env(safe-area-inset-left,0px) - env(safe-area-inset-right,0px))",
		} {
			if !strings.Contains(rule[1], want) {
				t.Errorf("the toast stack's rule %q is missing %q", rule[1], want)
			}
		}
		if strings.Contains(rule[1], "top:") {
			t.Errorf("the toast stack's rule %q still sets a top", rule[1])
		}
	})
}

var staticRef = regexp.MustCompile(`(?:href|src)="(/static/[^"]+)"`)

func TestPageAssetsResolve(t *testing.T) {
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			refs := staticRef.FindAllStringSubmatch(renderPage(t, tt.page).Body.String(), -1)
			if len(refs) == 0 {
				t.Fatal("page links no static files")
			}
			for _, ref := range refs {
				if rec := serveStatic(t, ref[1], ""); rec.Code != http.StatusOK {
					t.Errorf("GET %s = %d, want 200", ref[1], rec.Code)
				}
			}
		})
	}
}

// wrongData pairs a template with data it cannot render.
type wrongData struct{}

func (wrongData) templateName() string { return "account" }

type unknownPage struct{}

func (unknownPage) templateName() string { return "nothing" }

func TestRenderFailureSendsNoPartialPage(t *testing.T) {
	for _, p := range []page{wrongData{}, unknownPage{}} {
		rec := httptest.NewRecorder()
		if err := sitePages.render(rec, http.StatusOK, p); err == nil {
			t.Errorf("render(%T) succeeded, want an error", p)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("render(%T) status = %d, want 500", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<") {
			t.Errorf("render(%T) sent markup: %q", p, rec.Body.String())
		}
	}
}

func TestRenderSendsTheStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := sitePages.render(rec, http.StatusUnauthorized, signInPage{Error: "Wrong username or key."}); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

var htmxConfigMeta = regexp.MustCompile(`<meta name="htmx-config" content='([^']*)'>`)

// htmx reads its settings from a meta tag. They keep it inside the CSP (no
// injected <style>, no eval, no <script> run from a swap) and keep pages out
// of the browser's storage. A misspelt key would be silently ignored, so each
// must also be one htmx itself defines.
func TestLayoutConfiguresHTMX(t *testing.T) {
	m := htmxConfigMeta.FindStringSubmatch(renderPage(t, homePage{viewer: viewer{Username: "root"}}).Body.String())
	if m == nil {
		t.Fatal("no htmx-config meta tag")
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(m[1]), &got); err != nil {
		t.Fatalf("htmx-config is not JSON: %v", err)
	}
	want := map[string]any{
		"includeIndicatorStyles": false,
		"allowEval":              false,
		"allowScriptTags":        false,
		"historyCacheSize":       float64(0),
		"refreshOnHistoryMiss":   true,
	}
	if !maps.Equal(got, want) {
		t.Errorf("htmx-config = %v, want %v", got, want)
	}
	htmx := string(embeddedFile(t, "htmx.min.js"))
	for key := range want {
		if !strings.Contains(htmx, key+":") {
			t.Errorf("htmx defines no setting %q", key)
		}
	}
}
