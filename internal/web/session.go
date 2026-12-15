package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/clientip"
	"github.com/AhmdSkr/invend/internal/server"
)

// sessionCookie is the cookie holding the session token. The __Host- prefix
// makes browsers refuse it unless it is Secure, has path / and no domain, so
// no subdomain or plain-HTTP page can plant one.
const sessionCookie = "__Host-session"

// currentUser is the user and session a request was made with.
type currentUser struct {
	user    auth.User
	session auth.Session
	token   string
}

type currentUserKey struct{}

func userFrom(ctx context.Context) (currentUser, bool) {
	who, ok := ctx.Value(currentUserKey{}).(currentUser)
	return who, ok
}

// viewerOf is who a layout page is shown to, zero for the signed-out shell.
func viewerOf(ctx context.Context) viewer {
	who, _ := userFrom(ctx)
	return viewer{Username: who.user.Name, IsRoot: who.user.IsRoot}
}

func setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   int(auth.MaxSessionAge / time.Second),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Path:     "/",
		MaxAge:   -1,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// lookup finds the session r was sent with. ok is false when there is none,
// or it has ended; err is set only when the lookup itself failed.
func (s *site) lookup(r *http.Request) (who currentUser, ok bool, err error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return currentUser{}, false, nil
	}
	user, sess, err := s.sessions.Lookup(r.Context(), c.Value)
	if errors.Is(err, auth.ErrNoSession) {
		return currentUser{}, false, nil
	}
	if err != nil {
		return currentUser{}, false, err
	}
	server.LogUser(r.Context(), user.ID)
	return currentUser{user: user, session: sess, token: c.Value}, true, nil
}

// requireSession lets only signed-in requests through, with the user and
// session in the context. Anyone else goes to sign in, and a cookie naming an
// ended session is cleared so the browser stops sending it. htmx is told to
// go there itself: it would follow a plain redirect and swap the sign-in page
// into a table.
func (s *site) requireSession(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, ok, err := s.lookup(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !ok {
			if _, err := r.Cookie(sessionCookie); err == nil {
				clearSessionCookie(w)
			}
			if isHTMX(r) {
				hxRedirect(w, "/sign-in")
				return
			}
			http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), currentUserKey{}, who)))
	})
}

// clientKey is who an attempt is counted against when throttling. The header
// itself is never logged: a client wrote at least part of it.
func (s *site) clientKey(r *http.Request) string {
	addr, unreadable := clientip.Resolve(r, s.trusted)
	if unreadable {
		s.log.WarnContext(r.Context(), "unreadable X-Forwarded-For from trusted proxy", "proxy", addr.String())
	}
	return clientip.Key(addr)
}

// setRetryAfter tells a throttled client when to try again, in whole seconds
// rounded up, so a client that obeys it is not refused again. It returns
// those seconds, for the page to say the same.
func setRetryAfter(w http.ResponseWriter, wait time.Duration) (seconds int) {
	seconds = max(1, int((wait+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	return seconds
}

// tooManyAttempts is the error page's own sentence for a 429, which knows
// no wait; a throttled form says how long with tooManyAttemptsFor.
const tooManyAttempts = "Too many attempts. Wait a while and try again."

// tooManyAttemptsFor tells a throttled visitor how long to wait, given the
// Retry-After seconds: in seconds under a minute, otherwise in minutes
// rounded up, so waiting what it says is always enough.
func tooManyAttemptsFor(seconds int) string {
	unit, n := "second", seconds
	if seconds >= 60 {
		unit, n = "minute", (seconds+59)/60
	}
	if n != 1 {
		unit += "s"
	}
	return "Too many attempts. Try again in " + strconv.Itoa(n) + " " + unit + "."
}

// parseForm reads a posted form, answering a body that is too large or
// unreadable itself. It reports whether the handler should go on.
func (s *site) parseForm(w http.ResponseWriter, r *http.Request) bool {
	err := r.ParseForm()
	if err == nil {
		return true
	}
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		s.renderError(w, r, http.StatusRequestEntityTooLarge, "The request is too large.")
		return false
	}
	s.renderError(w, r, http.StatusBadRequest, "The request could not be read.")
	return false
}

// show renders p, logging a render failure: render has already answered 500.
func (s *site) show(w http.ResponseWriter, r *http.Request, status int, p page) {
	if err := sitePages.render(w, status, p); err != nil {
		s.log.ErrorContext(r.Context(), "render page", "error", err)
	}
}

// showTables renders p, which holds the named paged tables, or only one
// table when htmx asks for it, logging a render failure as show does.
func (s *site) showTables(w http.ResponseWriter, r *http.Request, status int, p page, tables ...string) {
	if err := sitePages.renderTables(w, r, status, p, tables...); err != nil {
		s.log.ErrorContext(r.Context(), "render page", "error", err)
	}
}

// renderError shows the error page for status, with message as its sentence,
// or the status's own sentence when message is empty. htmx fetching part of a
// page would swap it into a table, so an htmx GET is sent to load the same
// address in full instead, where the error page then shows on its own. Other htmx methods are
// left as they are: repeating them as a GET would not be the same request.
func (s *site) renderError(w http.ResponseWriter, r *http.Request, status int, message string) {
	s.renderErrorPage(w, r, errorPage{viewer: viewerOf(r.Context()), Status: status, Message: message})
}

// renderErrorBack is renderError whose button leads to href, named label, in
// place of home.
func (s *site) renderErrorBack(w http.ResponseWriter, r *http.Request, status int, message, label, href string) {
	s.renderErrorPage(w, r, errorPage{viewer: viewerOf(r.Context()), Status: status, Message: message, back: &action{Label: label, Href: href, IsPrimary: true}})
}

// renderErrorPage shows p with its status, as renderError does.
func (s *site) renderErrorPage(w http.ResponseWriter, r *http.Request, p errorPage) {
	if isHTMX(r) && r.Method == http.MethodGet {
		hxRedirect(w, ownURL(r))
		return
	}
	s.show(w, r, p.Status, p)
}

// fail logs what went wrong and tells the client only that something did.
func (s *site) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.log.ErrorContext(r.Context(), "request failed", "error", err)
	s.renderError(w, r, http.StatusInternalServerError, "")
}

// notFound shows the error page for an address no route has.
func (s *site) notFound(w http.ResponseWriter, r *http.Request) {
	s.renderError(w, s.withVisitor(r), http.StatusNotFound, noSuchPage)
}

// methodNotAllowed shows the error page for a page asked for with a method
// it does not take, naming the ones it does in the Allow header. Root's
// pages answer anyone else as if they did not exist, whatever the method.
func (s *site) methodNotAllowed(w http.ResponseWriter, r *http.Request, allowed []string) {
	r = s.withVisitor(r)
	if isRootOnlyPath(r.URL.Path) {
		if who, _ := userFrom(r.Context()); !who.user.IsRoot {
			s.renderError(w, r, http.StatusNotFound, noSuchPage)
			return
		}
	}
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	s.renderError(w, r, http.StatusMethodNotAllowed, "")
}

// isRootOnlyPath reports whether path belongs to the pages only root sees.
func isRootOnlyPath(path string) bool {
	for _, root := range []string{usersPath, currencyPath} {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}

// withVisitor returns r carrying the visitor's session when they are signed
// in, for an error page answered before any route's requireSession: with
// it the page keeps the sidebar, so a mistyped address doesn't look like
// being signed out.
func (s *site) withVisitor(r *http.Request) *http.Request {
	who, ok, err := s.lookup(r)
	if err != nil {
		// The page still answers; it just shows the signed-out shell.
		s.log.ErrorContext(r.Context(), "look up session for error page", "error", err)
	}
	if !ok {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), currentUserKey{}, who))
}

// noSuchPage is the message of every 404.
const noSuchPage = "There is no page at this address."

// hxRedirect tells htmx to load to as a whole page. The answer has no body
// for htmx to swap, and no cache may keep it.
func hxRedirect(w http.ResponseWriter, to string) {
	h := w.Header()
	h.Set("HX-Redirect", to)
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// ownURL is r's own path and query, for sending the browser back to it. A
// path a browser would read as another host, such as //example.com, becomes
// the home page instead.
func ownURL(r *http.Request) string {
	u := r.URL.RequestURI()
	if !strings.HasPrefix(u, "/") || strings.HasPrefix(u, "//") || strings.HasPrefix(u, "/\\") {
		return "/"
	}
	return u
}
