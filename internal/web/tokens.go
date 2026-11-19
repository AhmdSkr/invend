package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
)

const (
	// tokensTable is the name of the paged API tokens table.
	tokensTable = "tokens"
	// accountPath is the account page, where the viewer manages their tokens.
	accountPath = "/account"
	// tokenCookie names the waiting new token to show.
	tokenCookie = "__Host-token"
	// tokenWait is how long a new token waits to be shown, as a key does.
	tokenWait = keyWait
	// maxWaitingTokens bounds the token store.
	maxWaitingTokens = 1000
)

// expiries are the choices of the new token form, by the value it sends.
var expiries = map[string]auth.Expiry{
	"30":    auth.Expiry30Days,
	"90":    auth.Expiry90Days,
	"365":   auth.Expiry365Days,
	"never": auth.ExpiryNone,
}

// newTokenStore holds new tokens between the POST that makes one and the GET
// of the token page that shows it, once. A token lost to a restart can be
// revoked and made again.
func newTokenStore(limit int) *onceStore[tokenPage] {
	return newOnceStore[tokenPage](tokenCookie, tokenWait, limit)
}

// tokenGone is what the token page says when it has no token to show.
const tokenGone = "This token was already shown or has expired, so it cannot be shown again; if it was not saved, revoke it and make a new one."

// goneToken presents the token page with no token to show: the error page
// a gone key gets, worded for a token.
var goneToken = problem{title: "Token no longer available", short: "Token gone", icon: "key", tone: "warning", message: tokenGone}

// tokenTable reads the page of userID's tokens r asks for. base and owner are
// the table's, as tokenList describes them.
func (s *site) tokenTable(r *http.Request, userID int64, base, owner string) (tokenList, error) {
	// The first page is read straight away, as for the users table: it is
	// the one usually asked for, and its count places the pager for any other.
	tokens, total, err := s.tokens.List(r.Context(), userID, 0, tablePageSize)
	if err != nil {
		return tokenList{}, err
	}
	pg := newPager(r, tokensTable, total)
	if pg.Offset() > 0 {
		if tokens, _, err = s.tokens.List(r.Context(), userID, pg.Offset(), pg.Limit()); err != nil {
			return tokenList{}, err
		}
	}
	now := time.Now()
	rows := make([]tokenRow, 0, len(tokens))
	for _, tok := range tokens {
		rows = append(rows, tokenRow{
			ID:       tok.ID,
			Label:    tok.Label,
			Scope:    tok.Scope,
			Created:  tok.CreatedAt,
			Expires:  tok.ExpiresAt,
			LastUsed: tok.LastUsedAt,
			Status:   tok.Status(now),
		})
	}
	return tokenList{Rows: rows, Pager: pg, Base: base, Owner: owner}, nil
}

// createToken makes the viewer a token and sends them to the token page to
// see it. A refusal goes back to the account page, which says why once.
func (s *site) createToken(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	who, _ := userFrom(r.Context())
	label := strings.TrimSpace(r.PostFormValue("label"))
	// An expiry the form does not offer stays zero, which Create refuses.
	expiry := expiries[r.PostFormValue("expiry")]
	tok, secret, err := s.tokens.Create(
		r.Context(),
		s.actorOf(r),
		who.user,
		label,
		auth.Scope(r.PostFormValue("scope")),
		expiry,
	)
	if err != nil {
		s.refuseToken(w, r, err, label, tokenPicks(r))
		return
	}
	if s.newTokens.hold(w, who.session.ID, tokenPage{Label: tok.Label, Scope: tok.Scope, Secret: secret}) {
		s.log.WarnContext(r.Context(), "too many new tokens waiting to be shown: dropped the oldest")
	}
	http.Redirect(w, r, "/token", http.StatusSeeOther)
}

// tokenPicks are the scope and expiry r chose on the new token form, each
// kept only when it is one the form offers.
func tokenPicks(r *http.Request) map[string]string {
	picks := map[string]string{}
	if scope := auth.Scope(r.PostFormValue("scope")); scope.Valid() {
		picks["scope"] = string(scope)
	}
	expiry := r.PostFormValue("expiry")
	if _, ok := expiries[expiry]; ok {
		picks["expiry"] = expiry
	}
	return picks
}

// refuseToken answers a new token auth refused: back to the account page,
// saying why once, with the label refilled and the scope and expiry picks
// chosen again.
func (s *site) refuseToken(w http.ResponseWriter, r *http.Request, err error, label string, picks map[string]string) {
	var message string
	switch {
	case errors.Is(err, auth.ErrInvalidLabel):
		message = "A label is 1 to 64 characters, not only spaces."
	case errors.Is(err, auth.ErrInvalidScope):
		message = "Choose whether the token may only read, or read and write."
	case errors.Is(err, auth.ErrInvalidExpiry):
		message = "Choose how long the token lasts."
	case errors.Is(err, auth.ErrTooManyTokens):
		message = "You already have " + strconv.Itoa(auth.MaxLiveTokens) + " working tokens. Revoke one to make another."
	default:
		s.fail(w, r, err)
		return
	}
	s.refuse(w, r, tableReturn(r, accountPath, tokensTable), message, label, picks)
}

// showToken shows the viewer's new token waiting for this session, once,
// and clears its cookie, as showKey shows a key. A reload, or a token
// expired or never there, gets a page saying so. HEAD is refused: it would
// use the token up unseen.
func (s *site) showToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		s.renderError(w, r, http.StatusMethodNotAllowed, "Open this page in a browser.")
		return
	}
	who, _ := userFrom(r.Context())
	var id string
	if c, err := r.Cookie(tokenCookie); err == nil {
		id = c.Value
	}
	p, ok := s.newTokens.take(id, who.session.ID, nil)
	if !ok {
		s.renderErrorPage(w, r, errorPage{viewer: viewerOf(r.Context()), Status: http.StatusGone, custom: &goneToken})
		return
	}
	s.newTokens.clearCookie(w)
	p.viewer = viewerOf(r.Context())
	s.show(w, r, http.StatusOK, p)
}

// revokeOwnToken revokes one of the viewer's tokens and returns to the page
// of the table it was revoked from. A token that is not theirs is answered as
// one that does not exist.
func (s *site) revokeOwnToken(w http.ResponseWriter, r *http.Request) {
	who, _ := userFrom(r.Context())
	s.revokeToken(w, r, who.user.ID, accountPath)
}

// listUserTokens shows root one user's tokens.
func (s *site) listUserTokens(w http.ResponseWriter, r *http.Request) {
	id, ok := s.userID(w, r)
	if !ok {
		return
	}
	user, err := s.users.Get(r.Context(), id)
	if errors.Is(err, auth.ErrNoUser) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	table, err := s.tokenTable(r, id, userTokensPath(id), user.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.showTables(w, r, http.StatusOK, userTokensPage{viewer: viewerOf(r.Context()), User: user, Tokens: table}, tokensTable)
}

// revokeUserToken revokes one of a user's tokens, for root.
func (s *site) revokeUserToken(w http.ResponseWriter, r *http.Request) {
	id, ok := s.userID(w, r)
	if !ok {
		return
	}
	s.revokeToken(w, r, id, userTokensPath(id))
}

// revokeToken revokes the token in the path, which must be userID's, and
// returns to the page of the tokens table at path that it was revoked from.
// A token that is not userID's, or a user that does not exist, gets 404 and
// nothing changes. Revoking one already revoked succeeds.
func (s *site) revokeToken(w http.ResponseWriter, r *http.Request, userID int64, path string) {
	tokenID, ok := s.pathID(w, r, "tid")
	if !ok {
		return
	}
	if err := s.tokens.Revoke(r.Context(), s.actorOf(r), userID, tokenID); err != nil {
		if errors.Is(err, auth.ErrNoToken) {
			s.renderError(w, r, http.StatusNotFound, noSuchPage)
			return
		}
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, tableReturn(r, path, tokensTable).String(), http.StatusSeeOther)
}

func userTokensPath(id int64) string {
	return usersPath + "/" + strconv.FormatInt(id, 10) + "/tokens"
}
