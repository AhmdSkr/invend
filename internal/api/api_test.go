package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/problem"
)

// fixture is an API on a fresh database, logging to a buffer.
type fixture struct {
	t               *testing.T
	users           *auth.Users
	tokens          *auth.Tokens
	db              *db.DB
	items           *catalog.Items
	currency        *catalog.Currency
	purchases       *ledger.Purchases
	sales           *ledger.Sales
	refunds         *ledger.Refunds
	purchaseReturns *ledger.PurchaseReturns
	wastes          *ledger.Wastes
	stocktakes      *ledger.Stocktakes
	audit           *audit.Log
	log             *bytes.Buffer
	api             *api
	rootUser        auth.User
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	f := &fixture{
		t:               t,
		db:              d,
		users:           auth.NewUsers(d),
		tokens:          auth.NewTokens(d),
		items:           catalog.NewItems(d),
		currency:        catalog.NewCurrency(d),
		purchases:       ledger.NewPurchases(d),
		sales:           ledger.NewSales(d),
		refunds:         ledger.NewRefunds(d),
		purchaseReturns: ledger.NewPurchaseReturns(d),
		wastes:          ledger.NewWastes(d),
		stocktakes:      ledger.NewStocktakes(d),
		audit:           audit.NewLog(d),
		log:             &bytes.Buffer{},
	}
	f.api = newAPI(Options{
		Users:           f.users,
		Tokens:          f.tokens,
		Items:           f.items,
		Currency:        f.currency,
		Purchases:       f.purchases,
		Sales:           f.sales,
		Refunds:         f.refunds,
		PurchaseReturns: f.purchaseReturns,
		Wastes:          f.wastes,
		Stocktakes:      f.stocktakes,
		Audit:           f.audit,
		Logger:          slog.New(slog.NewJSONHandler(f.log, nil)),
	})
	return f
}

// root creates root the first time it is asked for and returns it every time.
func (f *fixture) root() auth.User {
	f.t.Helper()
	if f.rootUser.ID != 0 {
		return f.rootUser
	}
	user, _, err := f.users.CreateRoot(f.t.Context(), "root")
	if err != nil {
		f.t.Fatalf("create root: %v", err)
	}
	f.rootUser = user
	return user
}

// actor is who the catalog writes made straight from a test are made as.
func (f *fixture) actor() audit.Actor {
	session := int64(1)
	return audit.Actor{UserID: f.root().ID, Via: audit.ViaSession, SessionID: &session}
}

func (f *fixture) user(name string) auth.User {
	f.t.Helper()
	user, _, err := f.users.Add(f.t.Context(), f.actor(), name)
	if err != nil {
		f.t.Fatalf("add user: %v", err)
	}
	return user
}

// token makes a token for owner that never expires.
func (f *fixture) token(owner auth.User, scope auth.Scope) (string, auth.Token) {
	f.t.Helper()
	tok, secret, err := f.tokens.Create(f.t.Context(), f.actor(), owner, "test", scope, auth.ExpiryNone)
	if err != nil {
		f.t.Fatalf("create token: %v", err)
	}
	return secret, tok
}

// get sends a GET with secret as a bearer token, or with no Authorization
// header if secret is empty.
func (f *fixture) get(target, secret string) *httptest.ResponseRecorder {
	return f.send(http.MethodGet, target, secret, nil)
}

func (f *fixture) send(method, target, secret string, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, body)
	if secret != "" {
		r.Header.Set("Authorization", "Bearer "+secret)
	}
	return f.serve(r)
}

func (f *fixture) serve(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.api.ServeHTTP(rec, r)
	return rec
}

// readProblem checks rec is a problem with status and returns it.
func readProblem(t *testing.T, rec *httptest.ResponseRecorder, status int) problem.Body {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, status, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type = %q, want application/problem+json", ct)
	}
	var p problem.Body
	dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		t.Fatalf("body %q is not a problem: %v", rec.Body.String(), err)
	}
	isWanted := p.Type == "about:blank" && p.Title == http.StatusText(status) && p.Status == status
	if !isWanted || p.Detail == "" {
		t.Errorf("problem = %+v, want type, title and status for %d and a detail", p, status)
	}
	return p
}

// withTestRoute registers a route only tests have.
func (f *fixture) withTestRoute(pattern string, h handlerFunc) {
	f.api.handle(pattern, route{}, h)
}

func TestUsersAndTokensAreOnlyRead(t *testing.T) {
	for pattern := range newAPI(Options{}).routes {
		_, path, _ := strings.Cut(pattern, " ")
		isAccount := path == "/api/v1/me" || strings.HasPrefix(path, "/api/v1/users") ||
			strings.HasPrefix(path, "/api/v1/tokens")
		if isAccount && !strings.HasPrefix(pattern, "GET /") {
			t.Errorf("route %q writes users or tokens", pattern)
		}
	}
}

func TestEveryResponseCarriesTheSecurityHeaders(t *testing.T) {
	f := newFixture(t)
	root := f.root()
	ann := f.user("ann")
	rootRW, _ := f.token(root, auth.ScopeReadWrite)
	annRead, _ := f.token(ann, auth.ScopeRead)
	f.withTestRoute("POST /api/v1/test-write", func(w http.ResponseWriter, r *http.Request) error {
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	f.withTestRoute("GET /api/v1/test-fail", func(w http.ResponseWriter, r *http.Request) error {
		return errors.New("broken")
	})

	tests := []struct {
		name   string
		method string
		target string
		secret string
		want   int
	}{
		{"the document", http.MethodGet, "/api/v1/openapi.json", "", http.StatusOK},
		{"a resource", http.MethodGet, "/api/v1/me", rootRW, http.StatusOK},
		{"a write", http.MethodPost, "/api/v1/test-write", rootRW, http.StatusNoContent},
		{"no token", http.MethodGet, "/api/v1/me", "", http.StatusUnauthorized},
		{"a bad token", http.MethodGet, "/api/v1/me", "int_nope", http.StatusUnauthorized},
		{"a token in the query", http.MethodGet, "/api/v1/me?token=x", rootRW, http.StatusUnauthorized},
		{"the wrong scope", http.MethodPost, "/api/v1/test-write", annRead, http.StatusForbidden},
		{"an unknown path", http.MethodGet, "/api/v1/nope", rootRW, http.StatusNotFound},
		{"a root-only path", http.MethodGet, "/api/v1/users", annRead, http.StatusNotFound},
		{"the wrong method", http.MethodDelete, "/api/v1/me", rootRW, http.StatusMethodNotAllowed},
		{"a server error", http.MethodGet, "/api/v1/test-fail", rootRW, http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, tt.target, nil)
			r.Header.Set("Origin", "https://elsewhere.example")
			if tt.secret != "" {
				r.Header.Set("Authorization", "Bearer "+tt.secret)
			}
			rec := f.serve(r)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
			h := rec.Header()
			for name, want := range map[string]string{
				"Cache-Control":           "no-store",
				"X-Content-Type-Options":  "nosniff",
				"Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'",
			} {
				if got := h.Get(name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			for name := range h {
				if strings.HasPrefix(name, "Access-Control-") {
					t.Errorf("CORS header %s sent", name)
				}
			}
		})
	}
}

func TestUnknownPathsGetAProblem404(t *testing.T) {
	f := newFixture(t)
	root := f.root()
	secret, _ := f.token(root, auth.ScopeRead)

	for _, target := range []string{
		"/api/v1/nope",
		"/api/nope",
		"/api/v2/me",
		"/api/v1/me/",
		"/api/v1//me",
		"/api/v1/./me",
		"/api/v1/users/abc",
		"/api/v1/users/0",
		"/api/v1/users/01",
		"/api/v1/users/+1",
		"/api/v1/users/999",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, f.get(target, secret), http.StatusNotFound)
		})
	}
}

func TestWrongMethodsGetAProblem405WithAllow(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)

	tests := []struct {
		name   string
		method string
		target string
		secret string
	}{
		{"a resource", http.MethodPost, "/api/v1/me", secret},
		{"a root-only resource to root", http.MethodDelete, "/api/v1/users/1", secret},
		{"the document, without a token", http.MethodPut, "/api/v1/openapi.json", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.send(tt.method, tt.target, tt.secret, nil)
			readProblem(t, rec, http.StatusMethodNotAllowed)
			if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
				t.Errorf("Allow = %q, want %q", got, "GET, HEAD")
			}
		})
	}
}

func TestRootOnlyResourcesAnswerOtherTokensAsAnUnknownPath(t *testing.T) {
	f := newFixture(t)
	root := f.root()
	ann := f.user("ann")
	secret, _ := f.token(ann, auth.ScopeReadWrite)

	unknown := f.get("/api/v1/nope", secret)
	readProblem(t, unknown, http.StatusNotFound)

	for _, tt := range []struct{ method, target string }{
		{http.MethodGet, "/api/v1/users"},
		{http.MethodGet, "/api/v1/users?limit=bad"},
		{http.MethodGet, "/api/v1/users/1"},
		{http.MethodGet, "/api/v1/users/" + itoa(root.ID)},
		{http.MethodGet, "/api/v1/users/" + itoa(ann.ID)},
		{http.MethodDelete, "/api/v1/users"},
		{http.MethodPost, "/api/v1/users/1"},
	} {
		t.Run(tt.method+" "+tt.target, func(t *testing.T) {
			rec := f.send(tt.method, tt.target, secret, nil)
			if rec.Code != unknown.Code || rec.Body.String() != unknown.Body.String() {
				t.Errorf("answer = %d %q, want %d %q", rec.Code, rec.Body, unknown.Code, unknown.Body)
			}
			if !headersEqual(rec.Header(), unknown.Header()) {
				t.Errorf("headers = %v, want %v", rec.Header(), unknown.Header())
			}
		})
	}
}

func TestWritesNeedAReadWriteToken(t *testing.T) {
	f := newFixture(t)
	root := f.root()
	readOnly, _ := f.token(root, auth.ScopeRead)
	readWrite, _ := f.token(root, auth.ScopeReadWrite)
	ran := map[string]int{}
	for _, method := range []string{
		http.MethodGet,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
	} {
		f.withTestRoute(method+" /api/v1/test-"+strings.ToLower(method), func(w http.ResponseWriter, r *http.Request) error {
			ran[r.Method]++
			w.WriteHeader(http.StatusOK)
			return nil
		})
	}

	tests := []struct {
		method string
		target string
		writes bool
	}{
		{http.MethodGet, "/api/v1/test-get", false},
		{http.MethodHead, "/api/v1/test-get", false},
		{http.MethodPost, "/api/v1/test-post", true},
		{http.MethodPut, "/api/v1/test-put", true},
		{http.MethodPatch, "/api/v1/test-patch", true},
		{http.MethodDelete, "/api/v1/test-delete", true},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			ran[tt.method] = 0
			rec := f.send(tt.method, tt.target, readOnly, nil)
			if !tt.writes {
				if rec.Code != http.StatusOK || ran[tt.method] != 1 {
					t.Fatalf("read token: status = %d, ran %d times; want 200, once", rec.Code, ran[tt.method])
				}
				return
			}
			readProblem(t, rec, http.StatusForbidden)
			want := `Bearer realm="invend", error="insufficient_scope"`
			if got := rec.Header().Get("WWW-Authenticate"); got != want {
				t.Errorf("WWW-Authenticate = %q, want %q", got, want)
			}
			if ran[tt.method] != 0 {
				t.Error("the write ran for a read token")
			}

			if rec := f.send(tt.method, tt.target, readWrite, nil); rec.Code != http.StatusOK || ran[tt.method] != 1 {
				t.Errorf("read-write token: status = %d, ran %d times; want 200, once", rec.Code, ran[tt.method])
			}
		})
	}
}

func TestServerErrorsNeverShowTheirCause(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	const cause = "disk on fire at /var/lib/invend"
	f.withTestRoute("GET /api/v1/test-fail", func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Content-Length", "999")
		return errors.New(cause)
	})
	f.withTestRoute("GET /api/v1/test-panic", func(w http.ResponseWriter, r *http.Request) error {
		panic(cause)
	})

	for _, target := range []string{"/api/v1/test-fail", "/api/v1/test-panic"} {
		t.Run(target, func(t *testing.T) {
			f.log.Reset()
			rec := f.get(target, secret)
			readProblem(t, rec, http.StatusInternalServerError)
			if strings.Contains(rec.Body.String(), "fire") {
				t.Errorf("body %q shows the cause", rec.Body)
			}
			if !strings.Contains(f.log.String(), cause) {
				t.Errorf("log %q is missing the cause", f.log)
			}
		})
	}
}

func TestAnErrorAfterTheResponseStartedAbortsIt(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	const cause = "disk on fire at /var/lib/invend"
	f.withTestRoute("GET /api/v1/test-half", func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[`))
		return errors.New(cause)
	})

	rec := httptest.NewRecorder()
	func() {
		defer func() {
			if got := recover(); got != http.ErrAbortHandler {
				t.Errorf("panic = %v, want http.ErrAbortHandler", got)
			}
		}()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/test-half", nil)
		r.Header.Set("Authorization", "Bearer "+secret)
		f.api.ServeHTTP(rec, r)
	}()

	if body := rec.Body.String(); body != `{"items":[` {
		t.Errorf("body = %q, want only what the handler wrote", body)
	}
	if !strings.Contains(f.log.String(), cause) {
		t.Errorf("log %q is missing the cause", f.log)
	}
}

func TestBodiesOverTheLimitAreRefused(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	f.withTestRoute("POST /api/v1/test-decode", func(w http.ResponseWriter, r *http.Request) error {
		var v struct{ Note string }
		if err := decodeJSON(r, &v); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	const limit = 1 << 20
	post := func(size int) *httptest.ResponseRecorder {
		body := `{"Note":"` + strings.Repeat("x", size-len(`{"Note":""}`)) + `"}`
		r := httptest.NewRequest(http.MethodPost, "/api/v1/test-decode", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set("Content-Type", "application/json")
		return f.serve(r)
	}

	if rec := post(limit); rec.Code != http.StatusNoContent {
		t.Errorf("a body of exactly the limit: status = %d, want 204 (body %q)", rec.Code, rec.Body)
	}
	readProblem(t, post(limit+1), http.StatusRequestEntityTooLarge)
}

func headersEqual(a, b http.Header) bool {
	if len(a) != len(b) {
		return false
	}
	for name, values := range a {
		if strings.Join(values, "\n") != strings.Join(b[name], "\n") {
			return false
		}
	}
	return true
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}

func TestHandlerRefusesOptionsMissingAStore(t *testing.T) {
	f := newFixture(t)
	full := f.api.o
	tests := []struct {
		name string
		drop func(*Options)
	}{
		{"users", func(o *Options) { o.Users = nil }},
		{"tokens", func(o *Options) { o.Tokens = nil }},
		{"items", func(o *Options) { o.Items = nil }},
		{"currency", func(o *Options) { o.Currency = nil }},
		{"purchases", func(o *Options) { o.Purchases = nil }},
		{"sales", func(o *Options) { o.Sales = nil }},
		{"refunds", func(o *Options) { o.Refunds = nil }},
		{"purchase returns", func(o *Options) { o.PurchaseReturns = nil }},
		{"wastes", func(o *Options) { o.Wastes = nil }},
		{"stocktakes", func(o *Options) { o.Stocktakes = nil }},
		{"audit", func(o *Options) { o.Audit = nil }},
		{"logger", func(o *Options) { o.Logger = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := full
			tt.drop(&o)
			defer func() {
				if recover() == nil {
					t.Error("Handler accepted options without it")
				}
			}()
			Handler(o)
		})
	}

	secret, _ := f.token(f.root(), auth.ScopeRead)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/audit", nil)
	r.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	Handler(full).ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/v1/audit with every store = %d, want 200 (body %q)", rec.Code, rec.Body)
	}
}
