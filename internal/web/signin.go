package web

import (
	"errors"
	"net/http"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/server"
)

// badCredentials is the one answer to a wrong username and a wrong key alike.
const badCredentials = "Wrong username or key."

// startSession signs user in on this device: a new session, always a new
// token, sent as the cookie.
func (s *site) startSession(w http.ResponseWriter, r *http.Request, user auth.User) error {
	token, _, err := s.sessions.Create(r.Context(), user.ID, auth.DeviceName(r.UserAgent()))
	if err != nil {
		return err
	}
	server.LogUser(r.Context(), user.ID)
	setSessionCookie(w, token)
	return nil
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
// learns nothing about it.
func (s *site) signInSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	name, key := r.PostFormValue("username"), r.PostFormValue("key")
	client := s.clientKey(r)
	if wait, ok := s.limiter.Allow(name, client); !ok {
		setRetryAfter(w, wait)
		s.show(w, r, http.StatusTooManyRequests, signInPage{Username: name, Error: tooManyAttempts})
		return
	}

	user, err := s.users.Authenticate(r.Context(), name, key)
	if errors.Is(err, auth.ErrBadCredentials) {
		s.limiter.Failure(name, client)
		s.show(w, r, http.StatusUnauthorized, signInPage{Username: name, Error: badCredentials})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.limiter.Success(name, client)
	if err := s.startSession(w, r, user); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// signOut ends the session on the server, so a copied cookie stops working
// too, not just the browser's.
func (s *site) signOut(w http.ResponseWriter, r *http.Request) {
	who, _ := userFrom(r.Context())
	if err := s.sessions.EndToken(r.Context(), who.token); err != nil {
		s.fail(w, r, err)
		return
	}
	clearSessionCookie(w)
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
}
