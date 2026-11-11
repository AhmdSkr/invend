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
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/server"
)

func healthy(context.Context) error { return nil }

var discard = slog.New(slog.DiscardHandler)

func openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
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
	h, err := Routes(t.Context(), Options{Check: check, Users: auth.NewUsers(d), Sessions: auth.NewSessions(d), Logger: logger})
	if err != nil {
		t.Fatalf("Routes: %v", err)
	}
	return h
}

func TestHealthAnswers(t *testing.T) {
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
	h        http.Handler
	site     *site
	db       *db.DB
	sessions *auth.Sessions
	logs     *bytes.Buffer
}

func newSite(t *testing.T) *testSite {
	t.Helper()
	return siteOver(t, openDB(t))
}

// siteOver starts the routes over d, as a restart of the server would.
func siteOver(t *testing.T, d *db.DB) *testSite {
	t.Helper()
	var logs bytes.Buffer
	sessions := auth.NewSessions(d)
	st, err := buildSite(t.Context(), Options{Check: d.Check, Users: auth.NewUsers(d), Sessions: sessions, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatalf("buildSite: %v", err)
	}
	return &testSite{
		h:        st.handler(),
		site:     st,
		db:       d,
		sessions: sessions,
		logs:     &logs,
	}
}

// do sends one request. A form makes it a POST body; token is a session.
func (s *testSite) do(t *testing.T, method, target string, form url.Values, token string) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0")
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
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
	rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {s.setupCode(t)}, "username": {rootName}}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /setup = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	return keyIn(t, rec), tokenIn(t, rec)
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

func TestCrossOriginPostsAreRefused(t *testing.T) {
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
		{name: "setup", site: fresh, target: "/setup", form: url.Values{"code": {code}, "username": {rootName}}},
		{name: "sign-in", site: s, target: "/sign-in", form: url.Values{"username": {rootName}, "key": {key}}},
		{name: "sign-out", site: s, target: "/sign-out", token: token},
		{name: "replace key", site: s, target: "/account/key", token: token},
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

				if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Error 403") {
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
	s := newSite(t)
	s.setUp(t)
	form := url.Values{"username": {strings.Repeat("a", maxBodyBytes)}, "key": {"x"}}

	rec := s.do(t, http.MethodPost, "/sign-in", form, "")

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rec.Code)
	}
}

func TestUnknownPathsGetTheErrorPage(t *testing.T) {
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
			if rec.Code != http.StatusNotFound || !strings.Contains(body, "Error 404") {
				t.Errorf("got %d %q, want the 404 page", rec.Code, body)
			}
			if got := strings.Contains(body, `action="/sign-out"`); got != tt.wantSignOut {
				t.Errorf("sidebar shown = %v, want %v", got, tt.wantSignOut)
			}
		})
	}
}

func TestRequestLogNamesTheUserAndNoSecret(t *testing.T) {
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

	resp, err := client.PostForm(base+"/setup", url.Values{"code": {code}, "username": {rootName}})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	page, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read setup page: %v", err)
	}
	var token string
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			token = c.Value
		}
	}
	key := keyValue.FindStringSubmatch(string(page))
	if token == "" || key == nil {
		t.Fatalf("setup gave no session or key: %d %s", resp.StatusCode, page)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/account", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("account: %v", err)
	}
	resp.Body.Close()
	signals <- os.Interrupt
	if err := <-stopped; err != nil {
		t.Fatalf("Run() = %v, want nil", err)
	}

	logs := out.String()
	for _, want := range []string{"path=/setup status=200", "path=/account status=200"} {
		i := strings.Index(logs, want)
		if i < 0 {
			t.Fatalf("log %q is missing %q", logs, want)
		}
		if line, _, _ := strings.Cut(logs[i:], "\n"); !strings.Contains(line, "user_id=1") {
			t.Errorf("line %q does not name the user", line)
		}
	}
	for _, secret := range []string{token, key[1]} {
		if strings.Contains(logs, secret) {
			t.Errorf("log %q contains a secret", logs)
		}
	}
	if n := strings.Count(logs, code); n != 1 {
		t.Errorf("the setup code is in the log %d times, want once, at start", n)
	}
}
