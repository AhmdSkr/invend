// Package web owns Invend's routes.
package web

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"path"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/server"
	"github.com/AhmdSkr/invend/internal/throttle"
)

// healthCheckTimeout stays under the healthcheck command's own timeout, so a
// slow database is answered as unavailable instead of as no answer at all.
const healthCheckTimeout = 2 * time.Second

// The static files and templates are embedded, so loading them can only fail
// on a defect in the build. They load as the program starts, which stops it
// at once, before it listens, instead of failing requests.
var (
	siteStatic = must(loadStatic(must(fs.Sub(embeddedStatic, "static"))))
	sitePages  = must(newRenderer(embeddedTemplates, siteStatic))
	_          = warmReflect()
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// Options is what the routes need. Check reports whether the database is
// usable; it is a function rather than the database itself so /health can be
// tested failing.
type Options struct {
	Check     func(context.Context) error
	Users     *auth.Users
	Sessions  *auth.Sessions
	Tokens    *auth.Tokens
	Currency  *catalog.Currency
	Items     *catalog.Items
	Purchases *ledger.Purchases
	Sales     *ledger.Sales
	Wastes    *ledger.Wastes
	// Stocktakes are the counts of stock.
	Stocktakes *ledger.Stocktakes
	Refunds    *ledger.Refunds
	// PurchaseReturns are the returns of purchases.
	PurchaseReturns *ledger.PurchaseReturns
	Audit           *audit.Log
	// TrustedProxies are the peers whose X-Forwarded-For names the client.
	TrustedProxies []netip.Prefix
	Logger         *slog.Logger
}

// site is the state the page handlers share.
type site struct {
	users           *auth.Users
	sessions        *auth.Sessions
	tokens          *auth.Tokens
	currency        *catalog.Currency
	items           *catalog.Items
	purchases       *ledger.Purchases
	sales           *ledger.Sales
	wastes          *ledger.Wastes
	stocktakes      *ledger.Stocktakes
	refunds         *ledger.Refunds
	purchaseReturns *ledger.PurchaseReturns
	audit           *audit.Log
	limiter         *throttle.Limiter
	trusted         []netip.Prefix
	log             *slog.Logger
	mux             *http.ServeMux
	setup           *setupState
	keys            *onceStore[keyPage]
	newTokens       *onceStore[tokenPage]
	refusals        *onceStore[refusal]
}

// Routes returns every route, wrapped in the protections every response gets.
// While no root account exists it makes a setup code and logs it, the only
// place the code is ever shown.
func Routes(ctx context.Context, o Options) (http.Handler, error) {
	s, err := buildSite(ctx, o)
	if err != nil {
		return nil, err
	}
	return s.handler(), nil
}

// buildSite makes the site and its routes, unwrapped, so tests can reach its
// state.
func buildSite(ctx context.Context, o Options) (*site, error) {
	done, err := o.Users.RootExists(ctx)
	if err != nil {
		return nil, fmt.Errorf("routes: %w", err)
	}
	s := &site{
		users:           o.Users,
		sessions:        o.Sessions,
		tokens:          o.Tokens,
		currency:        o.Currency,
		items:           o.Items,
		purchases:       o.Purchases,
		sales:           o.Sales,
		wastes:          o.Wastes,
		stocktakes:      o.Stocktakes,
		refunds:         o.Refunds,
		purchaseReturns: o.PurchaseReturns,
		audit:           o.Audit,
		limiter:         throttle.New(o.Logger),
		trusted:         o.TrustedProxies,
		log:             o.Logger,
		mux:             http.NewServeMux(),
		setup:           newSetupState(done),
		keys:            newKeyStore(maxWaitingKeys),
		newTokens:       newTokenStore(maxWaitingTokens),
		refusals:        newRefusalStore(maxWaitingRefusals),
	}
	if !done {
		o.Logger.Info("no root account yet: open /setup in a browser and enter the setup code", "setup_code", s.setup.code)
	}

	m := s.mux
	m.Handle("GET /health", health(o.Check, o.Logger))
	m.Handle("GET "+staticPrefix, siteStatic)
	m.HandleFunc("GET "+faviconPath, siteStatic.favicon)
	m.HandleFunc("GET "+manifestPath, siteStatic.manifest)
	m.HandleFunc("GET /setup", s.setupForm)
	m.HandleFunc("POST /setup", s.setupSubmit)
	m.HandleFunc("GET /sign-in", s.signInForm)
	m.HandleFunc("POST /sign-in", s.signInSubmit)
	m.Handle("POST /sign-out", s.requireSession(s.signOut))
	m.Handle("GET /{$}", s.requireSession(s.home))
	m.Handle("GET /key", s.requireSession(s.showKey))
	m.Handle("GET /account", s.requireSession(s.account))
	m.Handle("POST /account/sessions/{id}/end", s.requireSession(s.endSession))
	m.Handle("POST /account/sessions/end-others", s.requireSession(s.endOtherSessions))
	m.Handle("POST /account/key", s.requireSession(s.replaceKey))
	m.Handle("POST /account/tokens", s.requireSession(s.createToken))
	m.Handle("POST /account/tokens/{tid}/revoke", s.requireSession(s.revokeOwnToken))
	m.Handle("GET /token", s.requireSession(s.showToken))
	m.Handle("GET /users", s.requireRoot(s.listUsers))
	m.Handle("POST /users", s.requireRoot(s.addUser))
	m.Handle("POST /users/{id}/rename", s.requireRoot(s.renameUser))
	m.Handle("POST /users/{id}/deactivate", s.requireRoot(s.deactivateUser))
	m.Handle("POST /users/{id}/reactivate", s.requireRoot(s.reactivateUser))
	m.Handle("POST /users/{id}/key", s.requireRoot(s.newUserKey))
	m.Handle("GET /users/{id}/tokens", s.requireRoot(s.listUserTokens))
	m.Handle("POST /users/{id}/tokens/{tid}/revoke", s.requireRoot(s.revokeUserToken))
	m.Handle("GET /audit", s.requireRoot(s.showAudit))
	m.Handle("GET /audit/{action}/effects", s.requireRoot(s.showAuditEffects))
	m.Handle("GET /items", s.requireSession(s.listItems))
	m.Handle("GET /items/new", s.requireSession(s.newItemForm))
	m.Handle("POST /items/new", s.requireSession(s.createItem))
	m.Handle("GET /items/{id}", s.requireSession(s.showItem))
	m.Handle("GET /items/{id}/history", s.requireSession(s.itemHistory))
	m.Handle("GET /items/{id}/history/{n}", s.requireSession(s.itemVersion))
	m.Handle("GET /items/{id}/edit", s.requireSession(s.editItemForm))
	m.Handle("POST /items/{id}/edit", s.requireSession(s.updateItem))
	m.Handle("POST /items/{id}/archive", s.requireSession(s.archiveItem))
	m.Handle("POST /items/{id}/unarchive", s.requireSession(s.unarchiveItem))
	m.Handle("GET /items/{id}/image", s.requireSession(s.itemImage))
	m.Handle("GET /images/{id}", s.requireSession(s.image))
	m.Handle("POST /items/{id}/image", s.requireSession(s.setItemImage))
	m.Handle("POST /items/{id}/image/remove", s.requireSession(s.removeItemImage))
	m.Handle("GET /purchases", s.requireSession(s.listPurchases))
	m.Handle("GET /purchases/new", s.requireSession(s.newPurchaseForm))
	m.Handle("POST /purchases/new", s.requireSession(s.createPurchase))
	m.Handle("GET /purchases/new/lookup", s.requireSession(s.lookupCartItems))
	m.Handle("GET /purchases/{id}", s.requireSession(s.showPurchase))
	m.Handle("GET /purchases/{id}/history", s.requireSession(s.purchaseHistory))
	m.Handle("GET /purchases/{id}/history/{n}", s.requireSession(s.purchaseVersion))
	m.Handle("GET /purchases/{id}/edit", s.requireSession(s.editPurchaseForm))
	m.Handle("POST /purchases/{id}/edit", s.requireSession(s.updatePurchase))
	m.Handle("POST /purchases/{id}/void", s.requireSession(s.voidPurchase))
	m.Handle("POST /purchases/{id}/restore", s.requireSession(s.restorePurchase))
	m.Handle("GET /waste", s.requireSession(s.listWastes))
	m.Handle("GET /waste/new", s.requireSession(s.newWasteForm))
	m.Handle("POST /waste/new", s.requireSession(s.createWaste))
	m.Handle("GET /waste/new/lookup", s.requireSession(s.lookupCartItems))
	m.Handle("GET /waste/{id}", s.requireSession(s.showWaste))
	m.Handle("GET /waste/{id}/history", s.requireSession(s.wasteHistory))
	m.Handle("GET /waste/{id}/history/{n}", s.requireSession(s.wasteVersion))
	m.Handle("GET /stocktakes", s.requireSession(s.listStocktakes))
	m.Handle("GET /stocktakes/new", s.requireSession(s.newStocktakeForm))
	m.Handle("POST /stocktakes/new", s.requireSession(s.createStocktake))
	m.Handle("GET /stocktakes/new/lookup", s.requireSession(s.lookupCartItems))
	m.Handle("GET /waste/{id}/edit", s.requireSession(s.editWasteForm))
	m.Handle("POST /waste/{id}/edit", s.requireSession(s.updateWaste))
	m.Handle("GET /waste/{id}/edit/lookup", s.requireSession(s.lookupWasteItems))
	m.Handle("POST /waste/{id}/void", s.requireSession(s.voidWaste))
	m.Handle("POST /waste/{id}/restore", s.requireSession(s.restoreWaste))
	m.Handle("GET /stocktakes/{id}", s.requireSession(s.showStocktake))
	m.Handle("GET /stocktakes/{id}/history", s.requireSession(s.stocktakeHistory))
	m.Handle("GET /stocktakes/{id}/history/{n}", s.requireSession(s.stocktakeVersion))
	m.Handle("GET /stocktakes/{id}/edit", s.requireSession(s.editStocktakeForm))
	m.Handle("POST /stocktakes/{id}/edit", s.requireSession(s.updateStocktake))
	m.Handle("GET /stocktakes/{id}/edit/lookup", s.requireSession(s.lookupStocktakeItems))
	m.Handle("POST /stocktakes/{id}/void", s.requireSession(s.voidStocktake))
	m.Handle("POST /stocktakes/{id}/restore", s.requireSession(s.restoreStocktake))
	m.Handle("GET /sales", s.requireSession(s.listSales))
	m.Handle("GET /sales/new", s.requireSession(s.newSaleForm))
	m.Handle("POST /sales/new", s.requireSession(s.createSale))
	m.Handle("GET /sales/new/lookup", s.requireSession(s.lookupCartItems))
	m.Handle("GET /sales/{id}", s.requireSession(s.showSale))
	m.Handle("GET /sales/{id}/history", s.requireSession(s.saleHistory))
	m.Handle("GET /sales/{id}/history/{n}", s.requireSession(s.saleVersion))
	m.Handle("GET /sales/{id}/edit", s.requireSession(s.editSaleForm))
	m.Handle("POST /sales/{id}/edit", s.requireSession(s.updateSale))
	m.Handle("GET /sales/{id}/edit/lookup", s.requireSession(s.lookupSaleItems))
	m.Handle("POST /sales/{id}/void", s.requireSession(s.voidSale))
	m.Handle("POST /sales/{id}/restore", s.requireSession(s.restoreSale))
	m.Handle("GET /sales/{id}/refunds/new", s.requireSession(s.newRefundForm))
	m.Handle("POST /sales/{id}/refunds/new", s.requireSession(s.createRefund))
	m.Handle("GET /sales/{id}/refunds/{rid}", s.requireSession(s.showRefund))
	m.Handle("GET /sales/{id}/refunds/{rid}/history", s.requireSession(s.refundHistory))
	m.Handle("GET /sales/{id}/refunds/{rid}/history/{n}", s.requireSession(s.refundVersion))
	m.Handle("GET /sales/{id}/refunds/{rid}/edit", s.requireSession(s.editRefundForm))
	m.Handle("POST /sales/{id}/refunds/{rid}/edit", s.requireSession(s.updateRefund))
	m.Handle("POST /sales/{id}/refunds/{rid}/void", s.requireSession(s.voidRefund))
	m.Handle("GET /purchases/{id}/returns/new", s.requireSession(s.newPurchaseReturnForm))
	m.Handle("POST /purchases/{id}/returns/new", s.requireSession(s.createPurchaseReturn))
	m.Handle("GET /purchases/{id}/returns/{rid}", s.requireSession(s.showPurchaseReturn))
	m.Handle("GET /purchases/{id}/returns/{rid}/history", s.requireSession(s.purchaseReturnHistory))
	m.Handle("GET /purchases/{id}/returns/{rid}/history/{n}", s.requireSession(s.purchaseReturnVersion))
	m.Handle("GET /purchases/{id}/returns/{rid}/edit", s.requireSession(s.editPurchaseReturnForm))
	m.Handle("POST /purchases/{id}/returns/{rid}/edit", s.requireSession(s.updatePurchaseReturn))
	m.Handle("POST /purchases/{id}/returns/{rid}/void", s.requireSession(s.voidPurchaseReturn))
	m.Handle("GET "+reportsPath, s.requireSession(s.reportsIndex))
	m.Handle("GET /reports/download/items.csv", s.requireSession(s.downloadItems))
	m.Handle("GET /reports/download/lines.csv", s.requireSession(s.downloadLines))
	m.Handle("GET /reports/{name}", s.requireSession(s.showReport))
	m.Handle("GET /reports/{name}/print", s.requireSession(s.printReport))
	m.Handle("GET /currency", s.requireRoot(s.currencyPage))
	m.Handle("POST /currency/code", s.requireRoot(s.setCurrencyCode))
	m.Handle("POST /currency/symbol", s.requireRoot(s.setCurrencySymbol))
	return s, nil
}

// handler wraps the site in the protections every response gets.
func (s *site) handler() http.Handler {
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.renderError(w, r, http.StatusForbidden, "This request came from another site and was refused.")
	}))
	return server.Chain(s, securityHeaders, limitBody, cop.Handler)
}

// ServeHTTP routes a request. Before setup every page but /health and the
// static files leads to /setup. A path no route has, under any method, gets
// the error page; a page's path with the wrong method gets it too, as a 405
// naming the methods it takes. /health and the static files are not pages,
// so they keep the mux's plain-text 405. A path not in clean form gets the
// error page too, before the mux could redirect it to the clean path: that
// redirect would show anyone which of root's pages exist.
func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if path.Clean(r.URL.Path) != r.URL.Path {
		s.notFound(w, r)
		return
	}
	if !s.setup.done.Load() && !servedBeforeSetup(r.URL.Path) {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if _, pattern := s.mux.Handler(r); pattern == "" {
		allowed := s.allowedMethods(r)
		switch {
		case len(allowed) == 0:
			s.notFound(w, r)
			return
		case !isDataPath(r.URL.Path):
			s.methodNotAllowed(w, r, allowed)
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func servedBeforeSetup(path string) bool {
	return isDataPath(path) || path == "/setup"
}

// isDataPath reports whether path is answered as plain data, never as a
// page: the health check, the static files and the icon paths.
func isDataPath(path string) bool {
	return path == "/health" || path == faviconPath || path == manifestPath || strings.HasPrefix(path, staticPrefix)
}

// allowedMethods lists the methods some route serves r's path under, as an
// Allow header names them; none when no route has the path. Every route is
// GET or POST, so asking for those two covers them all, and a GET route
// serves HEAD too.
func (s *site) allowedMethods(r *http.Request) []string {
	var allowed []string
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		probe := r.WithContext(r.Context())
		probe.Method = method
		if _, pattern := s.mux.Handler(probe); pattern == "" {
			continue
		}
		allowed = append(allowed, method)
		if method == http.MethodGet {
			allowed = append(allowed, http.MethodHead)
		}
	}
	return allowed
}

// The CSP allows no inline script or style. Scripts load only from this
// origin, and the only requests they may make go back to it: htmx fetching
// part of a page. img-src takes data: because the compiled daisyUI stylesheet
// draws its tooltip arrow with a data: SVG mask.
const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; manifest-src 'self'; " +
	"connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		next.ServeHTTP(w, r)
	})
}

// maxBodyBytes bounds a request body. Forms here are a few hundred bytes.
const maxBodyBytes = 1 << 20

func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		next.ServeHTTP(w, r)
	})
}

// health answers the container's liveness probe. It says only "ok" or
// "unavailable": it is open to anyone, so naming the version or the cause
// would tell attackers what to target. The cause goes to the log instead.
// A failed write means the client has gone, so there is nobody to tell.
//
// A healthy answer stays out of the request log: a container probe every few
// seconds would otherwise bury the requests people actually read the log for.
// A failing one stays in, because then it is news.
func health(check func(context.Context) error, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), healthCheckTimeout)
		defer cancel()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")

		if err := check(ctx); err != nil {
			logger.ErrorContext(r.Context(), "health check failed", "error", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "unavailable")
			return
		}
		server.SkipRequestLog(r.Context())
		_, _ = io.WriteString(w, "ok")
	}
}
