package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/server"
)

// badCredentials is the one answer to a wrong username and a wrong key alike.
const badCredentials = "Wrong username or key."

// invalidUsernameAccount is the name attempts with a username no account
// could have are throttled under. Such text is often a key pasted into the
// wrong field, so it must never reach the limiter, which logs account names.
// It can't clash with a real account: usernames have no spaces.
const invalidUsernameAccount = "invalid username"

// startSession signs user in on this device: a new session, always a new
// token, sent as the cookie. It returns the new session.
func (s *site) startSession(w http.ResponseWriter, r *http.Request, user auth.User) (auth.Session, error) {
	// The session does not exist yet: Create adds it to the actor.
	who := audit.Actor{UserID: user.ID, Via: audit.ViaSession, Address: s.addressOf(r)}
	token, sess, err := s.sessions.Create(r.Context(), who, user, auth.DeviceName(r.UserAgent()))
	if err != nil {
		return auth.Session{}, err
	}
	server.LogUser(r.Context(), user.ID)
	setSessionCookie(w, token)
	return sess, nil
}

func (s *site) signInForm(w http.ResponseWriter, r *http.Request) {
	_, ok, err := s.lookup(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.show(w, r, http.StatusOK, signInPage{})
}

// signInSubmit checks the throttle before the key, so a refused attempt
// learns nothing about it. The throttle counts the attempt as failed until
// Success, so one that ends in an error stays counted too.
func (s *site) signInSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	// Space around the name is dropped as setup drops it, so a name pasted
	// with a trailing space still signs in.
	name, key := strings.TrimSpace(r.PostFormValue("username")), r.PostFormValue("key")
	// An invalid username still goes through Authenticate, which matches no
	// one, so it gets the same answer in the same time as a wrong one.
	// It isn't refilled either: what was typed may be a pasted key.
	account, shown := name, name
	if auth.CheckUsername(name) != nil {
		account, shown = invalidUsernameAccount, ""
	}
	client := s.clientKey(r)
	if wait, ok := s.limiter.Allow(account, client); !ok {
		secs := setRetryAfter(w, wait)
		s.show(w, r, http.StatusTooManyRequests, signInPage{Username: shown, Error: tooManyAttemptsFor(secs)})
		return
	}

	user, err := s.users.Authenticate(r.Context(), name, key)
	if errors.Is(err, auth.ErrBadCredentials) {
		s.show(w, r, http.StatusUnauthorized, signInPage{Username: shown, Error: badCredentials})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The key or the account can change between the check and the new
	// session; that answers as a wrong key would, throttle included.
	_, err = s.startSession(w, r, user)
	if errors.Is(err, auth.ErrKeyChanged) || errors.Is(err, auth.ErrNoUser) {
		s.show(w, r, http.StatusUnauthorized, signInPage{Username: shown, Error: badCredentials})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.limiter.Success(account, client)
	http.Redirect(w, r, s.landing(r.Context(), user), http.StatusSeeOther)
}

// signOut ends the session on the server, so a copied cookie stops working
// too, not just the browser's.
func (s *site) signOut(w http.ResponseWriter, r *http.Request) {
	who, _ := userFrom(r.Context())
	if err := s.sessions.EndToken(r.Context(), s.actorOf(r), who.token); err != nil {
		s.fail(w, r, err)
		return
	}
	clearSessionCookie(w)
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
}
