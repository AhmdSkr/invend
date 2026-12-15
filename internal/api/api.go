// Package api serves Invend's REST API under /api/v1. It speaks JSON,
// authenticates every request but the one for its own description with a
// bearer token, and answers every error as an RFC 9457 problem.
package api

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"path"
	"runtime/debug"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/problem"
	"github.com/AhmdSkr/invend/internal/server"
)

// Options is what the API needs from the rest of the program.
type Options struct {
	Users           *auth.Users
	Tokens          *auth.Tokens
	Items           *catalog.Items
	Currency        *catalog.Currency
	Purchases       *ledger.Purchases
	Sales           *ledger.Sales
	Refunds         *ledger.Refunds
	PurchaseReturns *ledger.PurchaseReturns
	Wastes          *ledger.Wastes
	Stocktakes      *ledger.Stocktakes
	Audit           *audit.Log
	Logger          *slog.Logger
	// TrustedProxies are the proxies whose X-Forwarded-For names the client
	// when a refused token is logged.
	TrustedProxies []netip.Prefix
}

// maxBodyBytes bounds a request body, as the site does.
const maxBodyBytes = 1 << 20

// route says who may reach a registered pattern.
type route struct {
	// isPublic routes are served without a token.
	isPublic bool
	// isRootOnly routes answer every token but root's as an unknown path
	// would, so they don't reveal that they exist.
	isRootOnly bool
}

type api struct {
	o      Options
	mux    *http.ServeMux
	routes map[string]route
}

// handlerFunc is a route's handler. An error it returns is answered for it:
// a *problem.Problem as itself, anything else as a 500 whose cause is only logged.
type handlerFunc func(w http.ResponseWriter, r *http.Request) error

// Handler returns the API. Mount it at /api/: it answers every path under
// there, unknown ones included, so none of them reach the site's pages. It
// panics when o lacks a store or the logger, so a server missing one fails
// as it starts rather than on the first request that needs it.
func Handler(o Options) http.Handler {
	if err := o.validate(); err != nil {
		panic(err)
	}
	return newAPI(o)
}

// validate reports the first store, or the logger, that o lacks.
func (o Options) validate() error {
	for _, field := range []struct {
		name      string
		isMissing bool
	}{
		{"Users", o.Users == nil},
		{"Tokens", o.Tokens == nil},
		{"Items", o.Items == nil},
		{"Currency", o.Currency == nil},
		{"Purchases", o.Purchases == nil},
		{"Sales", o.Sales == nil},
		{"Refunds", o.Refunds == nil},
		{"PurchaseReturns", o.PurchaseReturns == nil},
		{"Wastes", o.Wastes == nil},
		{"Stocktakes", o.Stocktakes == nil},
		{"Audit", o.Audit == nil},
		{"Logger", o.Logger == nil},
	} {
		if field.isMissing {
			return fmt.Errorf("api: Options.%s is nil", field.name)
		}
	}
	return nil
}

func newAPI(o Options) *api {
	a := &api{o: o, mux: http.NewServeMux(), routes: map[string]route{}}
	a.handle("GET /api/v1/openapi.json", route{isPublic: true}, serveOpenAPI)
	a.handle("GET /api/v1/me", route{}, a.me)
	a.handle("GET /api/v1/users", route{isRootOnly: true}, a.listUsers)
	a.handle("GET /api/v1/users/{id}", route{isRootOnly: true}, a.getUser)
	a.handle("GET /api/v1/items", route{}, a.listItems)
	a.handle("POST /api/v1/items", route{}, a.createItem)
	a.handle("GET /api/v1/items/{id}", route{}, a.getItem)
	a.handle("PATCH /api/v1/items/{id}", route{}, a.patchItem)
	a.handle("POST /api/v1/items/{id}/archive", route{}, a.archiveItem)
	a.handle("POST /api/v1/items/{id}/unarchive", route{}, a.unarchiveItem)
	a.handle("GET /api/v1/items/{id}/versions", route{}, a.listItemVersions)
	a.handle("GET /api/v1/items/{id}/versions/{n}", route{}, a.getItemVersion)
	a.handle("GET /api/v1/items/{id}/image", route{}, a.getItemImage)
	a.handle("GET /api/v1/images/{id}", route{}, a.getImage)
	a.handle("PUT /api/v1/items/{id}/image", route{}, a.putItemImage)
	a.handle("DELETE /api/v1/items/{id}/image", route{}, a.deleteItemImage)
	a.handle("GET /api/v1/currency", route{}, a.getCurrency)
	a.handle("POST /api/v1/purchases", route{}, a.createPurchase)
	a.handle("GET /api/v1/purchases", route{}, a.listPurchases)
	a.handle("GET /api/v1/purchases/{id}", route{}, a.getPurchase)
	a.handle("PUT /api/v1/purchases/{id}", route{}, a.putPurchase)
	a.handle("POST /api/v1/purchases/{id}/void", route{}, a.voidPurchase)
	a.handle("POST /api/v1/purchases/{id}/restore", route{}, a.restorePurchase)
	a.handle("GET /api/v1/purchases/{id}/versions", route{}, a.listPurchaseVersions)
	a.handle("GET /api/v1/purchases/{id}/versions/{n}", route{}, a.getPurchaseVersion)
	a.handle("GET /api/v1/purchases/{id}/returns", route{}, a.listPurchaseReturnsOfPurchase)
	a.handle("POST /api/v1/purchase-returns", route{}, a.createPurchaseReturn)
	a.handle("GET /api/v1/purchase-returns", route{}, a.listPurchaseReturns)
	a.handle("GET /api/v1/purchase-returns/{id}", route{}, a.getPurchaseReturn)
	a.handle("PUT /api/v1/purchase-returns/{id}", route{}, a.putPurchaseReturn)
	a.handle("POST /api/v1/purchase-returns/{id}/void", route{}, a.voidPurchaseReturn)
	a.handle("GET /api/v1/purchase-returns/{id}/versions", route{}, a.listPurchaseReturnVersions)
	a.handle("GET /api/v1/purchase-returns/{id}/versions/{n}", route{}, a.getPurchaseReturnVersion)
	a.handle("POST /api/v1/sales", route{}, a.createSale)
	a.handle("GET /api/v1/sales", route{}, a.listSales)
	a.handle("GET /api/v1/sales/{id}", route{}, a.getSale)
	a.handle("PUT /api/v1/sales/{id}", route{}, a.putSale)
	a.handle("POST /api/v1/sales/{id}/void", route{}, a.voidSale)
	a.handle("POST /api/v1/sales/{id}/restore", route{}, a.restoreSale)
	a.handle("GET /api/v1/sales/{id}/versions", route{}, a.listSaleVersions)
	a.handle("GET /api/v1/sales/{id}/versions/{n}", route{}, a.getSaleVersion)
	a.handle("GET /api/v1/sales/{id}/refunds", route{}, a.listSaleRefunds)
	a.handle("POST /api/v1/refunds", route{}, a.createRefund)
	a.handle("GET /api/v1/refunds", route{}, a.listRefunds)
	a.handle("GET /api/v1/refunds/{id}", route{}, a.getRefund)
	a.handle("PUT /api/v1/refunds/{id}", route{}, a.putRefund)
	a.handle("POST /api/v1/refunds/{id}/void", route{}, a.voidRefund)
	a.handle("GET /api/v1/refunds/{id}/versions", route{}, a.listRefundVersions)
	a.handle("GET /api/v1/refunds/{id}/versions/{n}", route{}, a.getRefundVersion)
	a.handle("POST /api/v1/waste", route{}, a.createWaste)
	a.handle("GET /api/v1/waste", route{}, a.listWaste)
	a.handle("GET /api/v1/waste/{id}", route{}, a.getWaste)
	a.handle("PUT /api/v1/waste/{id}", route{}, a.putWaste)
	a.handle("POST /api/v1/waste/{id}/void", route{}, a.voidWaste)
	a.handle("POST /api/v1/waste/{id}/restore", route{}, a.restoreWaste)
	a.handle("GET /api/v1/waste/{id}/versions", route{}, a.listWasteVersions)
	a.handle("GET /api/v1/waste/{id}/versions/{n}", route{}, a.getWasteVersion)
	a.handle("POST /api/v1/stocktakes", route{}, a.createStocktake)
	a.handle("GET /api/v1/stocktakes", route{}, a.listStocktakes)
	a.handle("GET /api/v1/stocktakes/{id}", route{}, a.getStocktake)
	a.handle("PUT /api/v1/stocktakes/{id}", route{}, a.putStocktake)
	a.handle("POST /api/v1/stocktakes/{id}/void", route{}, a.voidStocktake)
	a.handle("POST /api/v1/stocktakes/{id}/restore", route{}, a.restoreStocktake)
	a.handle("GET /api/v1/stocktakes/{id}/versions", route{}, a.listStocktakeVersions)
	a.handle("GET /api/v1/stocktakes/{id}/versions/{n}", route{}, a.getStocktakeVersion)
	a.handle("GET /api/v1/items/{id}/stock", route{}, a.getItemStock)
	a.handle("GET /api/v1/items/{id}/ledger", route{}, a.listItemLedger)
	a.handle("GET /api/v1/items/{id}/series", route{}, a.getItemSeries)
	a.handle("GET /api/v1/items/{id}/totals", route{}, a.getItemTotals)
	a.handle("GET /api/v1/dashboard", route{}, a.getDashboard)
	a.handle("GET /api/v1/reports/{name}", route{}, a.getReport)
	a.handle("GET /api/v1/export/items", route{}, a.exportItems)
	a.handle("GET /api/v1/export/lines", route{}, a.exportLines)
	a.handle("GET /api/v1/audit", route{isRootOnly: true}, a.listAudit)
	a.handle("GET /api/v1/audit/{id}/effects", route{isRootOnly: true}, a.listAuditEffects)
	return a
}

// handle registers h for pattern. A pattern for any method but GET needs a
// read-write token: the dispatcher checks that from the method, so a write
// route can't forget to.
func (a *api) handle(pattern string, rt route, h handlerFunc) {
	a.routes[pattern] = rt
	a.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			a.fail(w, r, err)
		}
	})
}

// ServeHTTP checks a request in this order: a token in the query string or
// the path, the token in the header, whether the caller may know the path exists, the
// method, and the token's scope. A root-only path is checked before the
// method so that a 405 can't reveal it to anyone else.
func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setHeaders(w.Header())
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	watched := &startWatcher{ResponseWriter: w}
	w = watched
	defer a.recoverPanic(watched, r)

	if sent, found := tokenInQuery(r.URL.RawQuery); found {
		a.refuse(w, r, sent)
		return
	}
	if sent, logged, found := tokenInPath(r.URL.Path); found {
		server.LogPath(r.Context(), logged)
		a.refuse(w, r, sent)
		return
	}

	rt, pattern, allowed := a.match(r)
	var c caller
	if !rt.isPublic {
		var ok bool
		if c, ok = a.authenticate(w, r); !ok {
			return
		}
		r = r.WithContext(withCaller(r.Context(), c))
	}

	switch {
	case pattern == "" && len(allowed) == 0, rt.isRootOnly && !c.user.IsRoot:
		problem.Write(w, errNotFound)
	case pattern == "":
		problem.Write(w, methodNotAllowed(w, r.Method, allowed))
	case writes(r.Method) && c.token.Scope != auth.ScopeReadWrite:
		w.Header().Set("WWW-Authenticate", challengeInsufficientScope)
		problem.Write(w, &problem.Problem{
			Status: http.StatusForbidden,
			Detail: "This request changes data, and the token may only read.",
		})
	default:
		a.mux.ServeHTTP(w, r)
	}
}

// match finds the route for r. With none for its method, pattern is empty
// and allowed lists the methods its path does take; rt then combines their
// routes, root-only if any is and public only if all are. A path that isn't
// in clean form matches nothing, rather than being redirected as the mux
// would.
func (a *api) match(r *http.Request) (rt route, pattern string, allowed []string) {
	if path.Clean(r.URL.Path) != r.URL.Path {
		return route{}, "", nil
	}
	if _, pattern := a.mux.Handler(r); pattern != "" {
		return a.routes[pattern], pattern, nil
	}

	rt.isPublic = true
	for _, method := range []string{
		http.MethodGet,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
	} {
		probe := r.Clone(r.Context())
		probe.Method = method
		_, pattern := a.mux.Handler(probe)
		if pattern == "" {
			continue
		}
		allowed = append(allowed, method)
		if method == http.MethodGet {
			allowed = append(allowed, http.MethodHead)
		}
		rt.isPublic = rt.isPublic && a.routes[pattern].isPublic
		rt.isRootOnly = rt.isRootOnly || a.routes[pattern].isRootOnly
	}
	if len(allowed) == 0 {
		return route{}, "", nil
	}
	return rt, "", allowed
}

// writes reports whether method changes data, and so needs a read-write
// token.
func writes(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// setHeaders sets what every API response carries, errors included. Nothing
// here is for a browser to render, cache or frame, and there are no CORS
// headers, so no other site's page can read an answer.
func setHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
}

// recoverPanic turns a panicking handler into a logged 500 problem, as the
// server would with plain text. The panic value stays in the log. Once the
// response has started its status is gone, so the connection is aborted
// instead, and http.ErrAbortHandler passes on untouched.
func (a *api) recoverPanic(w *startWatcher, r *http.Request) {
	value := recover()
	if value == nil {
		return
	}
	// Compared directly because that is how net/http recognises it.
	if value == http.ErrAbortHandler {
		panic(value)
	}
	a.o.Logger.ErrorContext(r.Context(), "api handler panicked",
		"method", r.Method,
		"path", r.URL.Path,
		"panic", fmt.Sprint(value),
		"stack", string(debug.Stack()),
	)
	if w.started {
		panic(http.ErrAbortHandler)
	}
	problem.Write(w, errServer)
}

// startWatcher notices when a response starts, which is when its status is no
// longer ours to choose.
type startWatcher struct {
	http.ResponseWriter
	started bool
}

func (s *startWatcher) WriteHeader(status int) {
	s.started = true
	s.ResponseWriter.WriteHeader(status)
}

func (s *startWatcher) Write(b []byte) (int, error) {
	s.started = true
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer.
func (s *startWatcher) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}
