package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/server"
)

func healthy(context.Context) error { return nil }

var discard = slog.New(slog.DiscardHandler)

// migrated is the bytes of a new, migrated database, built once: migrating one
// for every test is most of what the tests cost under the race detector.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "invend-template-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "invend.db")
	d, err := db.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	// Closing folds the write-ahead log into the file, so it is the whole database.
	if err := d.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

// openDB opens a copy of the migrated database that belongs to t alone.
func openDB(t *testing.T) *db.DB {
	t.Helper()
	template, err := migrated()
	if err != nil {
		t.Fatalf("build the template database: %v", err)
	}
	path := filepath.Join(t.TempDir(), "invend.db")
	if err := os.WriteFile(path, template, 0o600); err != nil {
		t.Fatalf("copy the template database: %v", err)
	}
	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// newRoutes returns the routes over d, or a fresh database if d is nil.
func newRoutes(t *testing.T, d *db.DB, check func(context.Context) error, logger *slog.Logger) http.Handler {
	t.Helper()
	if d == nil {
		d = openDB(t)
	}
	h, err := Routes(t.Context(), Options{
		Check:     check,
		Users:     auth.NewUsers(d),
		Sessions:  auth.NewSessions(d),
		Tokens:    auth.NewTokens(d),
		Currency:  catalog.NewCurrency(d),
		Items:     catalog.NewItems(d),
		Purchases: ledger.NewPurchases(d),
		Audit:     audit.NewLog(d),
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("Routes: %v", err)
	}
	return h
}

func TestHealthAnswers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		method     string
		wantStatus int
		wantBody   string
	}{
		{name: "GET says ok", method: http.MethodGet, wantStatus: http.StatusOK, wantBody: "ok"},
		{name: "HEAD succeeds with no body", method: http.MethodHead, wantStatus: http.StatusOK},
		{name: "POST is refused", method: http.MethodPost, wantStatus: http.StatusMethodNotAllowed, wantBody: "Method Not Allowed\n"},
	}

	ts := httptest.NewServer(newRoutes(t, nil, healthy, discard))
	defer ts.Close()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tt.method, ts.URL+"/health", nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}

			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if string(body) != tt.wantBody {
				t.Errorf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}
}

func TestHealthDoesNotRevealTheVersion(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(newRoutes(t, nil, healthy, discard))
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/health")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	versions := []string{runtime.Version()}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		versions = append(versions, info.Main.Version)
	}

	var seen strings.Builder
	seen.Write(body)
	for name, values := range resp.Header {
		seen.WriteString(name + ": " + strings.Join(values, ",") + "\n")
	}
	for _, version := range versions {
		if strings.Contains(seen.String(), version) {
			t.Errorf("response %q reveals version %q", seen.String(), version)
		}
	}
	if resp.Header.Get("Server") != "" {
		t.Errorf("Server header = %q, want none", resp.Header.Get("Server"))
	}
}

func TestOnlyRequestsOutsideHealthReachTheLog(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		method     string
		target     string
		wantLogged bool
	}{
		{name: "a health check", method: http.MethodGet, target: "/health"},
		{name: "a health check with a query", method: http.MethodGet, target: "/health?probe=1"},
		{name: "a HEAD probe", method: http.MethodHead, target: "/health"},
		{name: "a refused method on health", method: http.MethodPost, target: "/health", wantLogged: true},
		{name: "a path that only starts the same", method: http.MethodGet, target: "/healthy", wantLogged: true},
		{name: "a path below health", method: http.MethodGet, target: "/health/deep", wantLogged: true},
		{name: "any other request", method: http.MethodGet, target: "/items", wantLogged: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			url := "http://" + listener.Addr().String() + tt.target
			var out bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&out, nil))
			signals := make(chan os.Signal, 1)
			stopped := make(chan error, 1)
			routes := newRoutes(t, nil, healthy, logger)
			go func() {
				_, err := server.New(routes, logger).Run(listener, signals)
				stopped <- err
			}()

			req, err := http.NewRequestWithContext(t.Context(), tt.method, url, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			resp.Body.Close()
			signals <- os.Interrupt
			if err := <-stopped; err != nil {
				t.Fatalf("Run() = %v, want nil", err)
			}

			if got := strings.Contains(out.String(), "msg=request"); got != tt.wantLogged {
				t.Errorf("logged = %v, want %v, in %q", got, tt.wantLogged, out.String())
			}
		})
	}
}

func TestHealthReportsAFailedCheckWithoutTheCause(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, nil))
	broken := func(context.Context) error { return errors.New("disk on fire") }
	signals := make(chan os.Signal, 1)
	stopped := make(chan error, 1)
	routes := newRoutes(t, nil, broken, logger)
	go func() {
		_, err := server.New(routes, logger).Run(listener, signals)
		stopped <- err
	}()

	resp, err := http.Get("http://" + listener.Addr().String() + "/health")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	signals <- os.Interrupt
	if err := <-stopped; err != nil {
		t.Fatalf("Run() = %v, want nil", err)
	}

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
	}
	if string(body) != "unavailable" {
		t.Errorf("body = %q, want %q", body, "unavailable")
	}
	logs := out.String()
	for _, want := range []string{`level=ERROR msg="health check failed" error="disk on fire"`, "msg=request", "status=503"} {
		if !strings.Contains(logs, want) {
			t.Errorf("log %q is missing %q", logs, want)
		}
	}
}

func TestHealthGivesTheCheckADeadline(t *testing.T) {
	t.Parallel()
	var deadline time.Time
	var ok bool
	check := func(ctx context.Context) error {
		deadline, ok = ctx.Deadline()
		return nil
	}
	rec := httptest.NewRecorder()

	newRoutes(t, nil, check, discard).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))

	if !ok {
		t.Fatal("the check ran without a deadline")
	}
	if left := time.Until(deadline); left > healthCheckTimeout {
		t.Errorf("the check had %v left, want at most %v", left, healthCheckTimeout)
	}
}

// testSite is the routes over a fresh database, with the log kept.
type testSite struct {
	h               http.Handler
	site            *site
	db              *db.DB
	sessions        *auth.Sessions
	tokens          *auth.Tokens
	currency        *catalog.Currency
	items           *catalog.Items
	purchases       *ledger.Purchases
	sales           *ledger.Sales
	refunds         *ledger.Refunds
	purchaseReturns *ledger.PurchaseReturns
	logs            *bytes.Buffer
}

func newSite(t *testing.T) *testSite {
	t.Helper()
	return siteOver(t, openDB(t))
}

// siteOver starts the routes over d, as a restart of the server would.
func siteOver(t *testing.T, d *db.DB) *testSite {
	t.Helper()
	var logs bytes.Buffer
	sessions, tokens, cur, items := auth.NewSessions(d), auth.NewTokens(d), catalog.NewCurrency(d), catalog.NewItems(d)
	purchases, sales, refunds := ledger.NewPurchases(d), ledger.NewSales(d), ledger.NewRefunds(d)
	purchaseReturns := ledger.NewPurchaseReturns(d)
	st, err := buildSite(t.Context(), Options{
		Check:           d.Check,
		Users:           auth.NewUsers(d),
		Sessions:        sessions,
		Tokens:          tokens,
		Currency:        cur,
		Items:           items,
		Purchases:       purchases,
		Sales:           sales,
		Refunds:         refunds,
		PurchaseReturns: purchaseReturns,
		Audit:           audit.NewLog(d),
		Logger:          slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatalf("buildSite: %v", err)
	}
	return &testSite{
		h:               st.handler(),
		site:            st,
		db:              d,
		sessions:        sessions,
		tokens:          tokens,
		currency:        cur,
		items:           items,
		purchases:       purchases,
		sales:           sales,
		refunds:         refunds,
		purchaseReturns: purchaseReturns,
		logs:            &logs,
	}
}

// do sends one request. A form makes it a POST body; token is a session.
func (s *testSite) do(t *testing.T, method, target string, form url.Values, token string) *httptest.ResponseRecorder {
	t.Helper()
	var cookies []*http.Cookie
	if token != "" {
		cookies = append(cookies, &http.Cookie{Name: sessionCookie, Value: token})
	}
	return s.doWith(t, method, target, form, cookies...)
}

// doWith sends one request with cookies. A form makes it a POST body.
func (s *testSite) doWith(t *testing.T, method, target string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	if method == http.MethodPost {
		form = s.withVersion(t, target, form, cookies)
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0")
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

// userChangePath matches the routes that change a user, with the ID.
var userChangePath = regexp.MustCompile(`^/users/(\d+)/(rename|deactivate|reactivate|key)$`)

// withVersion fills in the version of the user a change form is for, as the
// page's hidden field would, unless form already has one. A user who does
// not exist gets version 1, so the request reaches the "no such user" answer.
// Requests that need no version, or whose user cannot be told, are returned
// as they are.
func (s *testSite) withVersion(t *testing.T, target string, form url.Values, cookies []*http.Cookie) url.Values {
	t.Helper()
	if _, has := form["version"]; has {
		return form
	}
	var user auth.User
	var err error
	switch m := userChangePath.FindStringSubmatch(target); {
	case m != nil:
		id, _ := strconv.ParseInt(m[1], 10, 64)
		user, err = auth.NewUsers(s.db).Get(t.Context(), id)
		if errors.Is(err, auth.ErrNoUser) {
			user, err = auth.User{Version: 1}, nil
		}
	case target == "/account/key":
		for _, c := range cookies {
			if c.Name == sessionCookie {
				user, _, err = s.sessions.Lookup(t.Context(), c.Value)
			}
		}
		if errors.Is(err, auth.ErrNoSession) {
			return form
		}
	default:
		return form
	}
	if err != nil {
		t.Fatal(err)
	}
	if user.Version == 0 {
		return form
	}
	out := url.Values{"version": {strconv.FormatInt(user.Version, 10)}}
	for k, v := range form {
		out[k] = v
	}
	return out
}

var setupCodeLine = regexp.MustCompile(`setup_code=([2-9A-Z]{20})`)

func (s *testSite) setupCode(t *testing.T) string {
	t.Helper()
	m := setupCodeLine.FindStringSubmatch(s.logs.String())
	if m == nil {
		t.Fatalf("no setup code in the log %q", s.logs.String())
	}
	return m[1]
}

const rootName = "admin"

// setUp creates root through /setup and returns its key and session token.
func (s *testSite) setUp(t *testing.T) (key, token string) {
	t.Helper()
	rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {s.setupCode(t)}, "username": {rootName}, "currency": {"USD"}}, "")
	token = tokenIn(t, rec)
	return keyIn(t, s.followToKey(t, rec, token)), token
}

// postForKey sends a POST that issues a key, as the session token, and
// returns the key page its redirect leads to.
func (s *testSite) postForKey(t *testing.T, target string, form url.Values, token string) *httptest.ResponseRecorder {
	t.Helper()
	return s.followToKey(t, s.do(t, http.MethodPost, target, form, token), token)
}

// followToKey checks rec redirects to the key page with the key cookie, and
// follows it as the session token, returning the key page.
func (s *testSite) followToKey(t *testing.T, rec *httptest.ResponseRecorder, token string) *httptest.ResponseRecorder {
	t.Helper()
	c := keyCookieIn(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/key" || c == nil {
		t.Fatalf("got %d to %q with key cookie %v, want 303 to /key with one: %s",
			rec.Code, rec.Header().Get("Location"), c, rec.Body.String())
	}
	if keyValue.MatchString(rec.Body.String()) {
		t.Error("the redirect itself carries the key")
	}
	page := s.doWith(t, http.MethodGet, "/key", nil, &http.Cookie{Name: sessionCookie, Value: token}, c)
	if page.Code != http.StatusOK {
		t.Fatalf("GET /key = %d, want 200: %s", page.Code, page.Body.String())
	}
	return page
}

// postForUserKey sends a POST that issues someone else a key, as root's
// session token, and returns the users page its redirect leads to.
func (s *testSite) postForUserKey(t *testing.T, target string, form url.Values, token string) *httptest.ResponseRecorder {
	t.Helper()
	return s.followToUsers(t, s.do(t, http.MethodPost, target, form, token), token, "/users")
}

// followToUsers checks rec redirects to the users page at to with the key
// cookie, and follows it as the session token, returning the users page.
func (s *testSite) followToUsers(t *testing.T, rec *httptest.ResponseRecorder, token, to string) *httptest.ResponseRecorder {
	t.Helper()
	c := keyCookieIn(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != to || c == nil {
		t.Fatalf("got %d to %q with key cookie %v, want 303 to %s with one: %s",
			rec.Code, rec.Header().Get("Location"), c, to, rec.Body.String())
	}
	if keyValue.MatchString(rec.Body.String()) {
		t.Error("the redirect itself carries the key")
	}
	page := s.doWith(t, http.MethodGet, to, nil, session(token), c)
	if page.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200: %s", to, page.Code, page.Body.String())
	}
	return page
}

func keyCookieIn(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == keyCookie {
			return c
		}
	}
	return nil
}

// signIn signs in again, as another device would, and returns the token.
func (s *testSite) signIn(t *testing.T, name, key string) string {
	t.Helper()
	rec := s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {name}, "key": {key}}, "")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /sign-in = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	return tokenIn(t, rec)
}

// signedInWith reports whether token still opens a page.
func (s *testSite) signedInWith(t *testing.T, token string) bool {
	t.Helper()
	return s.do(t, http.MethodGet, "/", nil, token).Code == http.StatusOK
}

var keyValue = regexp.MustCompile(`value="(inu_[0-9a-f]{64})"`)

func keyIn(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	m := keyValue.FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("no key on the page: %s", rec.Body.String())
	}
	return m[1]
}

func sessionCookieIn(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	return nil
}

func tokenIn(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	c := sessionCookieIn(rec)
	if c == nil || c.Value == "" {
		t.Fatalf("no session cookie set; headers %v", rec.Header())
	}
	return c.Value
}

func wantRedirect(t *testing.T, rec *httptest.ResponseRecorder, to string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != to {
		t.Errorf("got %d to %q, want 303 to %q", rec.Code, rec.Header().Get("Location"), to)
	}
}

func TestEveryResponseCarriesTheSecurityHeaders(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, token := s.setUp(t)
	css, err := siteStatic.url("app.css")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"Content-Security-Policy":   contentSecurityPolicy,
		"Referrer-Policy":           "no-referrer",
		"X-Content-Type-Options":    "nosniff",
		"Strict-Transport-Security": "max-age=63072000; includeSubDomains",
	}
	tests := []struct {
		name   string
		target string
		token  string
	}{
		{name: "health", target: "/health"},
		{name: "a static file", target: css},
		{name: "the sign-in page", target: "/sign-in"},
		{name: "a redirect", target: "/account"},
		{name: "an unknown page", target: "/nope"},
		{name: "a wrong method", target: "/sign-out"},
		{name: "a signed-in page", target: "/account", token: token},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, tt.target, nil, tt.token)
			for name, value := range want {
				if got := rec.Header().Get(name); got != value {
					t.Errorf("%s = %q, want %q", name, got, value)
				}
			}
		})
	}
}

// The policy is pinned word for word, so loosening it takes a deliberate edit
// here: scripts and their requests stay on this origin, and nothing is inline.
func TestContentSecurityPolicy(t *testing.T) {
	t.Parallel()
	const want = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; manifest-src 'self'; " +
		"connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
	if contentSecurityPolicy != want {
		t.Errorf("CSP = %q, want %q", contentSecurityPolicy, want)
	}
	if strings.Contains(contentSecurityPolicy, "unsafe-") {
		t.Errorf("CSP %q allows something unsafe", contentSecurityPolicy)
	}
}

func TestCrossOriginPostsAreRefused(t *testing.T) {
	t.Parallel()
	fresh := newSite(t)
	code := fresh.setupCode(t)
	s := newSite(t)
	key, token := s.setUp(t)
	other := s.signIn(t, rootName, key)

	// Every POST route, each with what would make it succeed.
	routes := []struct {
		name   string
		site   *testSite
		target string
		form   url.Values
		token  string
	}{
		{name: "setup", site: fresh, target: "/setup", form: url.Values{"code": {code}, "username": {rootName}, "currency": {"USD"}}},
		{name: "sign-in", site: s, target: "/sign-in", form: url.Values{"username": {rootName}, "key": {key}}},
		{name: "sign-out", site: s, target: "/sign-out", token: token},
		{name: "replace key", site: s, target: "/account/key", form: url.Values{"version": {"1"}}, token: token},
		{name: "end a session", site: s, target: endPath(sessionID(t, s, other)), token: token},
		{name: "end other sessions", site: s, target: "/account/sessions/end-others", token: token},
	}
	headers := []struct {
		name   string
		header string
		value  string
	}{
		{name: "a browser saying cross-site", header: "Sec-Fetch-Site", value: "cross-site"},
		{name: "an origin that isn't the host", header: "Origin", value: "https://evil.example"},
	}
	for _, route := range routes {
		for _, h := range headers {
			t.Run(route.name+" from "+h.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, route.target, strings.NewReader(route.form.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.Header.Set(h.header, h.value)
				if route.token != "" {
					req.AddCookie(&http.Cookie{Name: sessionCookie, Value: route.token})
				}
				rec := httptest.NewRecorder()
				route.site.h.ServeHTTP(rec, req)

				if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Not allowed") {
					t.Errorf("got %d, want the 403 page", rec.Code)
				}
				if sessionCookieIn(rec) != nil {
					t.Error("the refused request set the session cookie")
				}
			})
		}
	}

	// Nothing the refused requests asked for happened.
	if countUsers(t, fresh) != 0 {
		t.Error("a refused setup created root")
	}
	if !s.signedInWith(t, token) || !s.signedInWith(t, other) {
		t.Error("a refused request ended a session")
	}
	s.signIn(t, rootName, key) // the key was not replaced
}

func TestOversizedBodiesAreRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	form := url.Values{"username": {strings.Repeat("a", maxBodyBytes)}, "key": {"x"}}

	rec := s.do(t, http.MethodPost, "/sign-in", form, "")

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rec.Code)
	}
}

func TestUnknownPathsGetTheErrorPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, token := s.setUp(t)
	tests := []struct {
		name        string
		token       string
		wantSignOut bool
	}{
		{name: "signed out"},
		{name: "signed in keeps the sidebar", token: token, wantSignOut: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, "/no/such/page", nil, tt.token)
			body := rec.Body.String()
			if rec.Code != http.StatusNotFound || !strings.Contains(body, "Page not found") {
				t.Errorf("got %d %q, want the 404 page", rec.Code, body)
			}
			if got := strings.Contains(body, `action="/sign-out"`); got != tt.wantSignOut {
				t.Errorf("sidebar shown = %v, want %v", got, tt.wantSignOut)
			}
		})
	}
}

// A path not in clean form is answered as an unknown page, never redirected,
// so the answer doesn't show which of root's pages exist.
func TestPathsNotInCleanFormGetTheErrorPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerkID, clerkKey := s.addUser(t, root, "clerk")
	clerk := s.signIn(t, "clerk", clerkKey)
	tests := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/x/../users"},
		{http.MethodGet, "/x/../nope"},
		{http.MethodGet, "/users/"},
		{http.MethodGet, "//account"},
		{http.MethodPost, "/users/" + userPath(clerkID, "rename")[len("/users"):]},
		{http.MethodPost, "/users/." + userPath(clerkID, "tokens")[len("/users"):]},
		{http.MethodGet, "/static/../health"},
	}
	for _, tt := range tests {
		for name, token := range map[string]string{"root": root, "another user": clerk, "signed out": ""} {
			t.Run(tt.method+" "+tt.target+" as "+name, func(t *testing.T) {
				rec := s.do(t, tt.method, tt.target, url.Values{}, token)
				if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Page not found") {
					t.Errorf("got %d to %q, want the 404 page", rec.Code, rec.Header().Get("Location"))
				}
			})
		}
	}
}

// A page asked for with a method it does not take gets the shared error page
// as a 405, naming the methods it does take: inside the layout when signed
// in, on the standalone card when not.
func TestWrongMethodsGetTheErrorPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerkID, clerkKey := s.addUser(t, root, "clerk")
	tests := []struct {
		name       string
		method     string
		target     string
		token      string
		wantAllow  string
		wantLayout bool
	}{
		{name: "GET sign-out signed in", method: http.MethodGet, target: "/sign-out", token: root, wantAllow: "POST", wantLayout: true},
		{name: "GET sign-out signed out", method: http.MethodGet, target: "/sign-out", wantAllow: "POST"},
		{name: "GET rename signed in", method: http.MethodGet, target: userPath(clerkID, "rename"), token: root, wantAllow: "POST", wantLayout: true},
		{name: "PUT a page with both methods", method: http.MethodPut, target: "/users", token: root, wantAllow: "GET, HEAD, POST", wantLayout: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, tt.method, tt.target, nil, tt.token)
			body := rec.Body.String()
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d, want 405: %s", rec.Code, body)
			}
			if got := rec.Header().Get("Allow"); got != tt.wantAllow {
				t.Errorf("Allow = %q, want %q", got, tt.wantAllow)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q, want the error page", got)
			}
			if !strings.Contains(body, `<h2 class="card-title">Not available this way</h2>`) {
				t.Error("the answer is not the error page for a 405")
			}
			if got := strings.Contains(body, `action="/sign-out"`); got != tt.wantLayout {
				t.Errorf("in the layout = %v, want %v", got, tt.wantLayout)
			}
		})
	}
	t.Run("root's pages stay hidden from anyone else", func(t *testing.T) {
		clerk := s.signIn(t, "clerk", clerkKey)
		for _, token := range []string{"", clerk} {
			rec := s.do(t, http.MethodGet, userPath(clerkID, "rename"), nil, token)
			if rec.Code != http.StatusNotFound || rec.Header().Get("Allow") != "" {
				t.Errorf("GET rename with token %q = %d, Allow %q; want a 404 with no Allow", token, rec.Code, rec.Header().Get("Allow"))
			}
		}
	})
	t.Run("htmx loads the whole page", func(t *testing.T) {
		wantHXRedirect(t, s.doHTMX(t, http.MethodGet, "/sign-out", root, true), "/sign-out")
	})
	t.Run("health stays plain text", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/health", url.Values{}, "")
		if rec.Code != http.StatusMethodNotAllowed || strings.Contains(rec.Body.String(), "<html") {
			t.Errorf("POST /health = %d %q, want the plain 405", rec.Code, rec.Body.String())
		}
	})
	if !s.signedInWith(t, root) {
		t.Error("GET /sign-out signed root out")
	}
}

func TestRequestLogNamesTheUserAndNoSecret(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, nil))
	routes := newRoutes(t, nil, healthy, logger)
	m := setupCodeLine.FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("no setup code in the log %q", out.String())
	}
	code := m[1]
	signals := make(chan os.Signal, 1)
	stopped := make(chan error, 1)
	go func() {
		_, err := server.New(routes, logger).Run(listener, signals)
		stopped <- err
	}()
	base := "http://" + listener.Addr().String()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	resp, err := client.PostForm(base+"/setup", url.Values{"code": {code}, "username": {rootName}, "currency": {"USD"}})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	resp.Body.Close()
	var token, keyID string
	for _, c := range resp.Cookies() {
		switch c.Name {
		case sessionCookie:
			token = c.Value
		case keyCookie:
			keyID = c.Value
		}
	}
	if token == "" || keyID == "" {
		t.Fatalf("setup gave no session or key cookie: %d", resp.StatusCode)
	}
	get := func(path string) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		req.AddCookie(&http.Cookie{Name: keyCookie, Value: keyID})
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return body
	}
	key := keyValue.FindSubmatch(get("/key"))
	if key == nil {
		t.Fatal("the key page shows no key")
	}
	get("/account")
	signals <- os.Interrupt
	if err := <-stopped; err != nil {
		t.Fatalf("Run() = %v, want nil", err)
	}

	logs := out.String()
	for _, want := range []string{"path=/setup status=303", "path=/key status=200", "path=/account status=200"} {
		i := strings.Index(logs, want)
		if i < 0 {
			t.Fatalf("log %q is missing %q", logs, want)
		}
		if line, _, _ := strings.Cut(logs[i:], "\n"); !strings.Contains(line, "user_id=1") {
			t.Errorf("line %q does not name the user", line)
		}
	}
	for _, secret := range []string{token, keyID, string(key[1])} {
		if strings.Contains(logs, secret) {
			t.Errorf("log %q contains a secret", logs)
		}
	}
	if n := strings.Count(logs, code); n != 1 {
		t.Errorf("the setup code is in the log %d times, want once, at start", n)
	}
}
