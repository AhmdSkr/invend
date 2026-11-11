package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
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

// username is the signed-in user's name, or "" for the signed-out shell.
func username(ctx context.Context) string {
	who, _ := userFrom(ctx)
	return who.user.Name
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
// ended session is cleared so the browser stops sending it.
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
// rounded up, so a client that obeys it is not refused again.
func setRetryAfter(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int((wait+time.Second-1)/time.Second))))
}

const tooManyAttempts = "Too many attempts. Wait a while and try again."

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

func (s *site) renderError(w http.ResponseWriter, r *http.Request, status int, message string) {
	s.show(w, r, status, errorPage{Username: username(r.Context()), Status: status, Message: message})
}

// fail logs what went wrong and tells the client only that something did.
func (s *site) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.log.ErrorContext(r.Context(), "request failed", "error", err)
	s.renderError(w, r, http.StatusInternalServerError, "Something went wrong. Try again later.")
}

// notFound shows the error page, with the sidebar when the visitor is signed
// in so a mistyped address doesn't look like being signed out.
func (s *site) notFound(w http.ResponseWriter, r *http.Request) {
	who, ok, err := s.lookup(r)
	if err != nil {
		// The page still answers; it just shows the signed-out shell.
		s.log.ErrorContext(r.Context(), "look up session for error page", "error", err)
	}
	if ok {
		r = r.WithContext(context.WithValue(r.Context(), currentUserKey{}, who))
	}
	s.renderError(w, r, http.StatusNotFound, "There is no such page.")
}
