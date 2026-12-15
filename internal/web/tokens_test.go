package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
)

func ownTokenPath(id int64) string {
	return "/account/tokens/" + strconv.FormatInt(id, 10) + "/revoke"
}

func userTokenPath(userID, tokenID int64) string {
	return userTokensPath(userID) + "/" + strconv.FormatInt(tokenID, 10) + "/revoke"
}

var tokenValue = regexp.MustCompile(`value="(int_[0-9a-f]{64})"`)

// userOf returns the user signed in with the session token.
func (s *testSite) userOf(t *testing.T, token string) auth.User {
	t.Helper()
	u, _, err := s.sessions.Lookup(t.Context(), token)
	if err != nil {
		t.Fatalf("look up session: %v", err)
	}
	return u
}

// makeTokens gives owner n read tokens labelled "token 01" onward, straight
// through the store, and returns them.
func (s *testSite) makeTokens(t *testing.T, owner auth.User, n int) []auth.Token {
	t.Helper()
	tokens := make([]auth.Token, 0, n)
	for i := range n {
		tok, _, err := s.tokens.Create(
			t.Context(),
			s.actor(t),
			owner,
			fmt.Sprintf("token %02d", i+1),
			auth.ScopeRead,
			auth.ExpiryNone,
		)
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		tokens = append(tokens, tok)
	}
	return tokens
}

// statusOf is the status of owner's token id, as the store lists it.
func (s *testSite) statusOf(t *testing.T, ownerID, id int64) auth.TokenStatus {
	t.Helper()
	tokens, _, err := s.tokens.List(t.Context(), ownerID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, tok := range tokens {
		if tok.ID == id {
			return tok.Status(time.Now())
		}
	}
	t.Fatalf("user %d has no token %d", ownerID, id)
	return 0
}

func tokenCookieIn(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == tokenCookie {
			return c
		}
	}
	return nil
}

// wantTokenGone checks rec is the page for a token already shown or expired,
// and that it shows no token.
func wantTokenGone(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := rec.Body.String()
	if rec.Code != http.StatusGone || !strings.Contains(body, "Token no longer available") || !strings.Contains(body, tokenGone) {
		t.Errorf("got %d, want 410 saying the token is gone: %s", rec.Code, body)
	}
	if strings.Contains(body, "int_") {
		t.Error("the page for a gone token shows a token")
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

func TestANewTokenIsShownOnce(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rootKey, root := s.setUp(t)
	rec := s.do(t, http.MethodPost, "/account/tokens", url.Values{"label": {"  sync  "}, "scope": {"read-write"}, "expiry": {"90"}}, root)
	c := tokenCookieIn(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/token" || c == nil {
		t.Fatalf("got %d to %q with token cookie %v, want 303 to /token with one", rec.Code, rec.Header().Get("Location"), c)
	}
	if strings.Contains(rec.Body.String(), "int_") {
		t.Error("the redirect itself carries the token")
	}

	if head := s.doWith(t, http.MethodHead, "/token", nil, session(root), c); head.Code != http.StatusMethodNotAllowed {
		t.Errorf("HEAD /token = %d, want 405", head.Code)
	}
	other := s.signIn(t, rootName, rootKey)
	wantTokenGone(t, s.doWith(t, http.MethodGet, "/token", nil, session(other), c))

	page := s.doWith(t, http.MethodGet, "/token", nil, session(root), c)
	m := tokenValue.FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || m == nil {
		t.Fatalf("GET /token = %d with no token: %s", page.Code, page.Body.String())
	}
	if got := page.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	body := page.Body.String()
	for _, want := range []string{"Your new API token", "sync", "Scope: Read and write.", `<button type="button" data-copy class="btn join-item">Copy</button>`} {
		if !strings.Contains(body, want) {
			t.Errorf("token page is missing %q", want)
		}
	}
	qr, err := qrSVG(m[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, string(qr)) {
		t.Error("the token page draws the token's QR code")
	}
	if tc := tokenCookieIn(page); tc == nil || tc.MaxAge >= 0 {
		t.Errorf("token cookie %v was not cleared", tc)
	}
	user, tok, err := s.tokens.Lookup(t.Context(), m[1])
	if err != nil || user.Name != rootName || tok.Label != "sync" || tok.Scope != auth.ScopeReadWrite || tok.ExpiresAt.IsZero() {
		t.Errorf("the shown token is %+v of %q (%v), want root's read-write sync token that expires", tok, user.Name, err)
	}

	wantTokenGone(t, s.doWith(t, http.MethodGet, "/token", nil, session(root), c))
	wantTokenGone(t, s.do(t, http.MethodGet, "/token", nil, root))
}

func TestTokenRefusalsAreShownOnceOnTheAccountPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	valid := url.Values{"label": {"sync"}, "scope": {"read"}, "expiry": {"30"}}
	with := func(key, value string) url.Values {
		form := url.Values{}
		for k, v := range valid {
			form[k] = v
		}
		form.Set(key, value)
		return form
	}

	// scope and expiry are the choices the refused form comes back with: as
	// sent when the form offers them, else its defaults.
	tests := []struct {
		name    string
		form    url.Values
		message string
		refill  string
		scope   string
		expiry  string
	}{
		{name: "a blank label", form: with("label", "   "), message: "A label is 1 to 64 characters", scope: "read", expiry: "30"},
		{name: "a label too long", form: with("label", strings.Repeat("x", 65)), message: "A label is 1 to 64 characters", refill: strings.Repeat("x", 65), scope: "read", expiry: "30"},
		{name: "a blank label read-write never", form: url.Values{"label": {""}, "scope": {"read-write"}, "expiry": {"never"}}, message: "A label is 1 to 64 characters", scope: "read-write", expiry: "never"},
		{name: "an unknown scope", form: url.Values{"label": {"sync"}, "scope": {"admin"}, "expiry": {"365"}}, message: "only read, or read and write", refill: "sync", scope: "read", expiry: "365"},
		{name: "an unknown expiry", form: url.Values{"label": {"sync"}, "scope": {"read-write"}, "expiry": {"7"}}, message: "how long the token lasts", refill: "sync", scope: "read-write", expiry: "90"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.wantTokenRefused(t, s.do(t, http.MethodPost, "/account/tokens", tt.form, root), root, tt.message).Body.String()
			if tt.refill != "" && !strings.Contains(body, `value="`+tt.refill+`"`) {
				t.Errorf("the label %q was not refilled", tt.refill)
			}
			selected := regexp.MustCompile(`<option value="([^"]*)" selected>`).FindAllStringSubmatch(body, -1)
			var got []string
			for _, m := range selected {
				got = append(got, m[1])
			}
			if want := []string{tt.scope, tt.expiry}; strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("the form chose %q, want %q", got, want)
			}
			if strings.Contains(body, `"admin"`) || strings.Contains(body, `value="7"`) {
				t.Error("the page echoes a choice the form does not offer")
			}
		})
	}

	t.Run("too many tokens", func(t *testing.T) {
		owner := s.userOf(t, root)
		s.makeTokens(t, owner, 50)
		s.wantTokenRefused(t, s.do(t, http.MethodPost, "/account/tokens", valid, root), root, "Revoke one to make another.")
		if _, total, err := s.tokens.List(t.Context(), owner.ID, 0, 1); err != nil || total != 50 {
			t.Errorf("%d tokens (%v), want %d", total, err, 50)
		}
	})

	t.Run("not taken by the users page", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/account/tokens", with("label", ""), root)
		c := refusalCookieIn(rec)
		if users := s.doWith(t, http.MethodGet, "/users", nil, session(root), c); strings.Contains(users.Body.String(), toastStack) {
			t.Error("the users page showed the account page's refusal")
		}
		s.wantTokenRefused(t, rec, root, "A label is 1 to 64 characters")
	})
}

// wantTokenRefused checks rec redirects to the account page with the
// refusal cookie, and that the page says message once in an error toast.
func (s *testSite) wantTokenRefused(t *testing.T, rec *httptest.ResponseRecorder, token, message string) *httptest.ResponseRecorder {
	t.Helper()
	c := refusalCookieIn(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account" || c == nil || tokenCookieIn(rec) != nil {
		t.Fatalf("got %d to %q with refusal cookie %v, want 303 to /account with one and no token", rec.Code, rec.Header().Get("Location"), c)
	}
	page := s.doWith(t, http.MethodGet, "/account", nil, session(token), c)
	body := page.Body.String()
	_, toasts, ok := strings.Cut(body, toastStack)
	if page.Code != http.StatusOK || !ok || !strings.Contains(toasts, `role="alert"`) || !strings.Contains(toasts, message) || !strings.Contains(body, `id="table-tokens"`) {
		t.Errorf("want the account page saying %q in a toast, got %d: %s", message, page.Code, body)
	}
	if !strings.Contains(body, `<script src="/static/toast-close.`) {
		t.Error("the page showing the refusal does not load toast-close.js")
	}
	if again := s.doWith(t, http.MethodGet, "/account", nil, session(token), c); strings.Contains(again.Body.String(), toastStack) {
		t.Error("a reload shows the refusal again")
	}
	return page
}

func TestRevokingYourOwnToken(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	owner := s.userOf(t, root)
	tok := s.makeTokens(t, owner, 1)[0]

	rec := s.do(t, http.MethodPost, ownTokenPath(tok.ID), url.Values{"tokens.page": {"2"}}, root)
	wantRedirect(t, rec, "/account?tokens.page=2")
	if got := s.statusOf(t, owner.ID, tok.ID); got != auth.TokenRevoked {
		t.Errorf("status = %v, want revoked", got)
	}
	body := s.do(t, http.MethodGet, "/account", nil, root).Body.String()
	if !strings.Contains(body, `<td><span class="badge badge-soft badge-neutral">Revoked</span></td>`) || strings.Contains(body, `action="`+ownTokenPath(tok.ID)+`"`) {
		t.Error("the revoked token is not listed as revoked, or can still be revoked")
	}

	t.Run("again", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, ownTokenPath(tok.ID), url.Values{}, root), "/account")
	})
	t.Run("a malformed id", func(t *testing.T) {
		wantNotFound(t, s.do(t, http.MethodPost, "/account/tokens/x/revoke", url.Values{}, root))
	})
}

func TestYouCannotRevokeAnotherUsersToken(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerkID, clerkKey := s.addUser(t, root, "clerk")
	clerk := s.signIn(t, "clerk", clerkKey)
	rootsToken := s.makeTokens(t, s.userOf(t, root), 1)[0]
	clerksToken := s.makeTokens(t, s.userOf(t, clerk), 1)[0]

	tests := []struct {
		name   string
		target string
		token  string
	}{
		{name: "root from the account page", target: ownTokenPath(clerksToken.ID), token: root},
		{name: "clerk from the account page", target: ownTokenPath(rootsToken.ID), token: clerk},
		{name: "root under the wrong user", target: userTokenPath(clerkID, rootsToken.ID), token: root},
		{name: "a token that does not exist", target: ownTokenPath(9999), token: root},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantNotFound(t, s.do(t, http.MethodPost, tt.target, url.Values{}, tt.token))
		})
	}
	if s.statusOf(t, clerkID, clerksToken.ID) != auth.TokenLive || s.statusOf(t, rootsToken.UserID, rootsToken.ID) != auth.TokenLive {
		t.Error("a token was revoked")
	}
}

func TestRootListsAndRevokesAUsersTokens(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerkID, clerkKey := s.addUser(t, root, "clerk")
	clerk := s.userOf(t, s.signIn(t, "clerk", clerkKey))
	tokens := s.makeTokens(t, clerk, 2)
	s.makeTokens(t, s.userOf(t, root), 1)

	if !strings.Contains(s.do(t, http.MethodGet, "/users", nil, root).Body.String(), `href="`+userTokensPath(clerkID)+`"`) {
		t.Error("the users page has no link to clerk's tokens")
	}
	page := s.do(t, http.MethodGet, userTokensPath(clerkID), nil, root)
	body := page.Body.String()
	if page.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", userTokensPath(clerkID), page.Code)
	}
	for _, want := range []string{"API tokens of clerk", "token 01", "token 02", `action="` + userTokenPath(clerkID, tokens[0].ID) + `"`, ", a token of clerk,"} {
		if !strings.Contains(body, want) {
			t.Errorf("clerk's tokens page is missing %q", want)
		}
	}
	if strings.Count(body, "token 01") != strings.Count(body, "token 02") {
		t.Error("the page lists root's own token among clerk's")
	}
	if strings.Contains(body, `name="label"`) || strings.Contains(body, `action="/account/tokens"`) {
		t.Error("root is offered to make a token for clerk")
	}

	rec := s.do(t, http.MethodPost, userTokenPath(clerkID, tokens[0].ID), url.Values{"tokens.page": {"3"}}, root)
	wantRedirect(t, rec, userTokensPath(clerkID)+"?tokens.page=3")
	if s.statusOf(t, clerkID, tokens[0].ID) != auth.TokenRevoked || s.statusOf(t, clerkID, tokens[1].ID) != auth.TokenLive {
		t.Error("want only the first token revoked")
	}

	t.Run("an unknown user", func(t *testing.T) {
		wantNotFound(t, s.do(t, http.MethodGet, userTokensPath(9999), nil, root))
		wantNotFound(t, s.do(t, http.MethodPost, userTokenPath(9999, tokens[1].ID), url.Values{}, root))
		wantNotFound(t, s.do(t, http.MethodGet, "/users/x/tokens", nil, root))
	})
	t.Run("deactivating revokes the rest", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, userPath(clerkID, "deactivate"), url.Values{}, root), "/users")
		if s.statusOf(t, clerkID, tokens[1].ID) != auth.TokenRevoked {
			t.Error("clerk's token survived the deactivation")
		}
	})
}

func TestTokenRoutesForRootAreRootOnly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	rootID := s.userOf(t, root).ID
	_, clerkKey := s.addUser(t, root, "clerk")
	clerk := s.signIn(t, "clerk", clerkKey)
	tok := s.makeTokens(t, s.userOf(t, root), 1)[0]

	routes := []struct {
		method string
		target string
	}{
		{method: http.MethodGet, target: userTokensPath(rootID)},
		{method: http.MethodGet, target: userTokensPath(9999)},
		{method: http.MethodPost, target: userTokenPath(rootID, tok.ID)},
		{method: http.MethodPost, target: userTokensPath(rootID)},
	}
	for _, route := range routes {
		t.Run(route.method+" "+route.target, func(t *testing.T) {
			s.wantUnknownPage(t, s.do(t, route.method, route.target, url.Values{}, clerk), clerk)
		})
	}
	if s.statusOf(t, rootID, tok.ID) != auth.TokenLive {
		t.Error("clerk revoked root's token")
	}
}

func TestRootCannotMakeATokenForAnotherUser(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	rootID := s.userOf(t, root).ID
	clerkID, _ := s.addUser(t, root, "clerk")
	form := url.Values{"label": {"sync"}, "scope": {"read-write"}, "expiry": {"90"}}
	countOf := func(id int64) int {
		t.Helper()
		_, total, err := s.tokens.List(t.Context(), id, 0, 1)
		if err != nil {
			t.Fatal(err)
		}
		return total
	}

	if rec := s.do(t, http.MethodPost, userTokensPath(clerkID), form, root); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST %s = %d, want 404 or 405", userTokensPath(clerkID), rec.Code)
	}
	if n := countOf(rootID); n != 0 {
		t.Errorf("root has %d tokens after the refused post, want none", n)
	}

	withUser := url.Values{"user_id": {strconv.FormatInt(clerkID, 10)}}
	for name, values := range form {
		withUser[name] = values
	}
	rec := s.do(t, http.MethodPost, "/account/tokens", withUser, root)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/token" {
		t.Fatalf("POST /account/tokens = %d to %q, want 303 to /token", rec.Code, rec.Header().Get("Location"))
	}
	if n := countOf(rootID); n != 1 {
		t.Errorf("root has %d tokens, want the one just made", n)
	}

	if n := countOf(clerkID); n != 0 {
		t.Errorf("clerk has %d tokens, want none", n)
	}
}

func TestTokenTablesPageIndependently(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rootKey, root := s.setUp(t)
	s.signIn(t, rootName, rootKey)
	s.makeTokens(t, s.userOf(t, root), tablePageSize+5)
	clerkID, clerkKey := s.addUser(t, root, "clerk")
	s.makeTokens(t, s.userOf(t, s.signIn(t, "clerk", clerkKey)), 3)

	t.Run("the account page", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, "/account?tokens.page=2&other.page=4", nil, root)
		body := rec.Body.String()
		// The history beside it names every token made, so only the table
		// itself is checked for which tokens it lists.
		table := tokensTableIn(t, body)
		if !strings.Contains(table, "token 21") || strings.Contains(table, "token 20") || !strings.Contains(body, "Showing 21–25 of 25") {
			t.Errorf("page 2 does not show tokens 21 to 25: %s", body)
		}
		// The sessions table is still on the page beside it.
		if strings.Count(body, "Firefox on Linux") < 2 || !strings.Contains(body, "This device") {
			t.Error("the account page lost its sessions")
		}
		if !strings.Contains(body, `href="/account?other.page=4"`) {
			t.Error("the tokens pager does not keep the other table's page")
		}
		if !strings.Contains(body, `value="2"`) || !strings.Contains(body, `name="tokens.page"`) {
			t.Error("revoking does not send the table's page")
		}
		vary := rec.Header().Values("Vary")
		if !strings.Contains(strings.Join(vary, ","), "HX-Request") || !strings.Contains(strings.Join(vary, ","), "HX-Target") {
			t.Errorf("Vary = %v, want HX-Request and HX-Target", vary)
		}
	})
	t.Run("htmx turning the account page's tokens", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/account?tokens.page=2", nil)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", "table-tokens")
		req.AddCookie(session(root))
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, req)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Contains(body, "<html") || strings.Contains(body, "This device") || !strings.Contains(body, "token 21") {
			t.Errorf("want only the tokens table, got %d: %s", rec.Code, body)
		}
	})
	t.Run("root's page of a user's tokens", func(t *testing.T) {
		body := s.do(t, http.MethodGet, userTokensPath(clerkID)+"?tokens.page=2", nil, root).Body.String()
		if !strings.Contains(body, "Showing 1–3 of 3") || strings.Contains(body, "token 21") {
			t.Error("clerk's tokens page shows root's tokens or a page past the end")
		}
	})
}

// Revoking a token is confirmed in a modal dialog, on the account page and
// on root's page of a user's tokens; only live tokens offer it.
func TestTokenRevokesAreConfirmedInADialog(t *testing.T) {
	t.Parallel()
	rows := []tokenRow{
		{ID: 5, Label: "sync", Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenLive},
		{ID: 6, Label: "backup", Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenExpired},
		{ID: 7, Label: "old", Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenRevoked},
	}
	pg := pager{Table: "tokens", Page: 1, Last: 1, Total: 3, From: 1, To: 3}
	tests := []struct {
		name   string
		page   page
		dialog confirmDialog
	}{
		{name: "your own", page: accountPage{viewer: viewer{Username: "clerk"}, Tokens: tokenList{Rows: rows, Pager: pg, Base: "/account/tokens"}}, dialog: confirmDialog{
			id: "confirm-revoke-5", trigger: "Revoke", title: "Revoke token",
			says: "sync stops working at once", action: ownTokenPath(5), confirm: "btn-error",
		}},
		{name: "a user's", page: userTokensPage{viewer: viewer{Username: rootName, IsRoot: true}, User: auth.User{ID: 3, Name: "clerk"},
			Tokens: tokenList{Rows: rows, Pager: pg, Base: userTokensPath(3), Owner: "clerk"}}, dialog: confirmDialog{
			id: "confirm-revoke-5", trigger: "Revoke", title: "Revoke token",
			says: "sync, a token of clerk, stops working at once", action: userTokenPath(3, 5), confirm: "btn-error",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := renderPage(t, tt.page).Body.String()
			wantConfirmDialog(t, body, tt.dialog)
			if strings.Contains(body, `id="confirm-revoke-6"`) || strings.Contains(body, `id="confirm-revoke-7"`) {
				t.Error("a token that no longer works offers Revoke")
			}
		})
	}
}

var (
	tableHeader = regexp.MustCompile(`(?s)<th[^>]*>(.*?)</th>`)
	anyTag      = regexp.MustCompile(`<[^>]*>`)
	setWidth    = regexp.MustCompile(`class="[^"]*\bw-\d+\b`)
)

// tokensTableIn is the tokens table in body: from its holder to the end of
// the table.
func tokensTableIn(t *testing.T, body string) string {
	t.Helper()
	_, after, ok := strings.Cut(body, `id="table-tokens"`)
	if !ok {
		t.Fatal("the page has no tokens table")
	}
	table, _, ok := strings.Cut(after, "</table>")
	if !ok {
		t.Fatal("the tokens table is not closed")
	}
	return table
}

// The tokens table puts status right after the label, so a phone, which
// hides the scope and times and stacks them under the label, still shows
// the status and the Revoke button without scrolling sideways.
func TestTokenTablesShowStatusAfterTheLabel(t *testing.T) {
	t.Parallel()
	rows := []tokenRow{{ID: 5, Label: "sync", Scope: auth.ScopeReadWrite, Created: signedIn, Status: auth.TokenLive}}
	pg := pager{Table: "tokens", Page: 1, Last: 1, Total: 1, From: 1, To: 1}
	tests := []struct {
		name string
		page page
	}{
		{name: "your own", page: accountPage{viewer: viewer{Username: "clerk"}, Tokens: tokenList{Rows: rows, Pager: pg, Base: "/account/tokens"}}},
		{name: "a user's", page: userTokensPage{viewer: viewer{Username: rootName, IsRoot: true}, User: auth.User{ID: 3, Name: "clerk"},
			Tokens: tokenList{Rows: rows, Pager: pg, Base: userTokensPath(3), Owner: "clerk"}}},
	}
	want := []string{"Label", "Status", "Scope", "Created", "Expires", "Last used", "Actions"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			table := tokensTableIn(t, renderPage(t, tt.page).Body.String())
			var got []string
			for _, m := range tableHeader.FindAllStringSubmatch(table, -1) {
				got = append(got, strings.TrimSpace(anyTag.ReplaceAllString(m[1], "")))
			}
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("columns = %q, want %q", got, want)
			}
			if !strings.Contains(table, `<th scope="col" class="hidden sm:table-cell`) || !strings.Contains(table, `<div class="sm:hidden">Read and write</div>`) {
				t.Error("a phone does not stack the scope under the label")
			}
			_, row, _ := strings.Cut(table, "<tbody>")
			label, status := strings.Index(row, ">sync</span>"), strings.Index(row, ">Live</span></td>")
			if label < 0 || status < 0 || status < label || strings.Index(row, `<td class="hidden sm:table-cell">Read and write</td>`) < status {
				t.Error("a row does not put the status right after the label")
			}
		})
	}
}

// The tokens table keeps its columns and rows the same size whatever the
// page or statuses: it lays out fixed, every column but the label has a set
// width, the label truncates, and a token with no Revoke button holds an
// invisible stand-in of one.
func TestTokenTablesKeepTheirSize(t *testing.T) {
	t.Parallel()
	rows := []tokenRow{
		{ID: 5, Label: strings.Repeat("long label ", 10), Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenLive},
		{ID: 6, Label: "backup", Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenExpired},
		{ID: 7, Label: "old", Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenRevoked},
	}
	pg := pager{Table: "tokens", Page: 1, Last: 1, Total: 3, From: 1, To: 3}
	table := tokensTableIn(t, renderPage(t, accountPage{viewer: viewer{Username: "clerk"}, Tokens: tokenList{Rows: rows, Pager: pg, Base: "/account/tokens"}}).Body.String())

	if !strings.Contains(table, `<table class="table table-fixed">`) {
		t.Error("the tokens table does not lay out fixed")
	}
	headers := tableHeader.FindAllString(table, -1)
	if len(headers) == 0 || setWidth.MatchString(headers[0]) {
		t.Fatalf("the label column has a set width, or no column has: %q", headers)
	}
	for _, h := range headers[1:] {
		if !setWidth.MatchString(h) {
			t.Errorf("column %s has no set width", h)
		}
	}
	if !strings.Contains(table, `<span class="block truncate" title="`) {
		t.Error("the label does not truncate")
	}
	stand := `<span class="btn btn-sm max-md:btn-md invisible" aria-hidden="true">Revoke</span>`
	if got := strings.Count(table, stand); got != 2 {
		t.Errorf("%d rows hold a stand-in for Revoke, want the 2 that cannot be revoked", got)
	}
}

func TestShowingATokenNeedsItsOwnCookie(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	// A waiting key's cookie does not show a token, and leaves the key.
	keyC := keyCookieIn(s.do(t, http.MethodPost, "/account/key", url.Values{}, root))
	wantTokenGone(t, s.doWith(t, http.MethodGet, "/token", nil, session(root), &http.Cookie{Name: tokenCookie, Value: keyC.Value}))
	if page := s.doWith(t, http.MethodGet, "/key", nil, session(root), keyC); page.Code != http.StatusOK {
		t.Errorf("GET /key = %d after a token page, want the key still waiting", page.Code)
	}
}
