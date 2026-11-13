package web

import (
	"net/http"
	"time"
)

const (
	// keyCookie names the waiting key to show.
	keyCookie = "__Host-key"
	// keyWait is how long a new key waits to be shown before it is dropped.
	keyWait = 5 * time.Minute
	// maxWaitingKeys bounds the key store.
	maxWaitingKeys = 1000
)

// newKeyStore holds new keys between the POST that issues one and the GET
// that shows it: the key page for the viewer's own key, the users page for
// one root issued to someone else. A key lost to a restart can be replaced.
func newKeyStore(limit int) *onceStore[keyPage] {
	return newOnceStore[keyPage](keyCookie, keyWait, limit)
}

// ownKey says a waiting key is the viewer's own, for the key page.
func ownKey(p keyPage) bool { return p.IsOwn }

// othersKey says a waiting key is one root issued to someone else, for the
// users page.
func othersKey(p keyPage) bool { return !p.IsOwn }

// redirectToKey holds p for sessionID and sends the browser to see it: to the
// key page for the viewer's own key, to the users page for one issued to
// someone else, at the page of the table the change was made on.
func (s *site) redirectToKey(w http.ResponseWriter, r *http.Request, sessionID int64, p keyPage) {
	if s.keys.hold(w, sessionID, p) {
		s.log.WarnContext(r.Context(), "too many new keys waiting to be shown: dropped the oldest")
	}
	to := "/key"
	if !p.IsOwn {
		to = usersReturn(r).String()
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// keyGone is what the key page says when it has no key to show.
const keyGone = "This key was already shown or has expired, so it cannot be shown again; if it was not saved, issue a new one."

// showKey shows the viewer's own key waiting for this session, once, and
// clears its cookie. A reload, the back button, or a key expired or never
// there gets a page saying so, with no key and no new one issued. A cookie
// naming no such key is left alone: it may name a key waiting for the users
// page. HEAD is refused: it would use the key up unseen.
func (s *site) showKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		s.renderError(w, r, http.StatusMethodNotAllowed, "Open this page in a browser.")
		return
	}
	who, _ := userFrom(r.Context())
	var id string
	if c, err := r.Cookie(keyCookie); err == nil {
		id = c.Value
	}
	p, ok := s.keys.take(id, who.session.ID, ownKey)
	if !ok {
		s.renderError(w, r, http.StatusGone, keyGone)
		return
	}
	s.keys.clearCookie(w)
	p.viewer = viewerOf(r.Context())
	s.show(w, r, http.StatusOK, p)
}

// takeUserKey takes the key root issued to someone else that waits for this
// session, for the users page to show once, as takeForPage does. A waiting
// own key is left for the key page.
func (s *site) takeUserKey(w http.ResponseWriter, r *http.Request) *newKey {
	who, _ := userFrom(r.Context())
	p, ok := s.keys.takeForPage(w, r, who.session.ID, othersKey)
	if !ok {
		return nil
	}
	return &p.newKey
}
