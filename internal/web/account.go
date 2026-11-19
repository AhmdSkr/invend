package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/AhmdSkr/invend/internal/auth"
)

// accountStale is what the replace-key form says when the user changed since
// the page was loaded.
const accountStale = "Your account changed since the page was loaded. Check it and try again."

func (s *site) home(w http.ResponseWriter, r *http.Request) {
	s.show(w, r, http.StatusOK, homePage{viewer: viewerOf(r.Context())})
}

// account shows the account page, saying why a new token was refused in a
// toast when one waits to be shown. The refusal is taken only once the
// tables are read, so a failed read leaves it waiting for the next try.
func (s *site) account(w http.ResponseWriter, r *http.Request) {
	who, _ := userFrom(r.Context())
	sessions, err := s.sessions.List(r.Context(), who.user.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rows := make([]sessionRow, 0, len(sessions))
	for _, sess := range sessions {
		rows = append(rows, sessionRow{
			ID:       sess.ID,
			Device:   sess.Device,
			Started:  sess.CreatedAt,
			LastUsed: sess.LastUsedAt,
			Current:  sess.ID == who.session.ID,
		})
	}
	tokens, err := s.tokenTable(r, who.user.ID, accountPath+"/tokens", "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The history is always the session's own user's.
	history, historyPager, latest, err := s.accountHistory(r, who.user.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := accountPage{
		viewer:        viewerOf(r.Context()),
		Version:       who.user.Version,
		Sessions:      rows,
		Tokens:        tokens,
		TokenScope:    string(auth.ScopeRead),
		TokenExpiry:   "90",
		History:       history,
		HistoryPager:  historyPager,
		HistoryLatest: latest,
	}
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(accountPath)); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
		p.TokenLabel = re.refill
		if scope, ok := re.picks["scope"]; ok {
			p.TokenScope = scope
		}
		if expiry, ok := re.picks["expiry"]; ok {
			p.TokenExpiry = expiry
		}
	}
	s.showTables(w, r, http.StatusOK, p, tokensTable, historyTable)
}

// endSession ends one of the user's sessions. One that has already ended, or
// isn't theirs, is answered the same as success: either way it is not
// signed in, and the answer says nothing about other users' sessions.
func (s *site) endSession(w http.ResponseWriter, r *http.Request) {
	who, _ := userFrom(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err := s.sessions.End(
		r.Context(),
		s.actorOf(r),
		id,
		who.user.ID,
	); err != nil && !errors.Is(err, auth.ErrNoSession) {
		s.fail(w, r, err)
		return
	}
	if id == who.session.ID {
		clearSessionCookie(w)
		http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, tableReturn(r, accountPath, tokensTable).String(), http.StatusSeeOther)
}

func (s *site) endOtherSessions(w http.ResponseWriter, r *http.Request) {
	who, _ := userFrom(r.Context())
	if err := s.sessions.EndOthers(r.Context(), s.actorOf(r), who.user.ID, who.session.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, tableReturn(r, accountPath, tokensTable).String(), http.StatusSeeOther)
}

// replaceKey issues a new key and ends every other session, so whoever held
// the old key is signed out everywhere but here. If this session ended first,
// nothing changed and the browser goes to sign in, as for any ended session.
func (s *site) replaceKey(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	who, _ := userFrom(r.Context())
	key, err := s.users.ReplaceKey(r.Context(), s.actorOf(r), who.user.ID, who.session.ID, version)
	if errors.Is(err, auth.ErrStale) {
		s.refuse(w, r, tableReturn(r, accountPath, tokensTable), accountStale, "", nil)
		return
	}
	if errors.Is(err, auth.ErrNoSession) {
		clearSessionCookie(w)
		http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.redirectToKey(w, r, who.session.ID, keyPage{newKey: newKey{Owner: who.user.Name, Key: key, IsOwn: true}, Next: tableReturn(r, accountPath, tokensTable).String()})
}
