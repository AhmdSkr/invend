package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/clientip"
	"github.com/AhmdSkr/invend/internal/problem"
	"github.com/AhmdSkr/invend/internal/server"
)

// The WWW-Authenticate challenges. A missing token gets the bare one; every
// refused token gets the same invalid_token one, so the answer never says
// why.
const (
	challenge                  = `Bearer realm="invend"`
	challengeInvalidToken      = challenge + `, error="invalid_token"`
	challengeInsufficientScope = challenge + `, error="insufficient_scope"`
)

// tokenPrefix is how every token starts, so one sent in the query string can
// be spotted whatever it is called there.
const tokenPrefix = "int_"

// caller is who a request acts as: the token's owner, through that token.
type caller struct {
	user  auth.User
	token auth.Token
}

type callerKey struct{}

func withCaller(ctx context.Context, c caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// callerFrom returns the caller authenticate accepted. Every route but the
// public ones has one.
func callerFrom(ctx context.Context) caller {
	c, _ := ctx.Value(callerKey{}).(caller)
	return c
}

// authenticate reads the token from the one Authorization header, as
// "Bearer <token>" with the scheme in any case, and looks it up afresh, so a
// revoke or a deactivation counts on the very next request. It answers the
// request itself when it returns false.
//
// The header is never logged. An accepted request is logged with its token's
// ID and owner, a refused one with the client's address and the start of what
// was sent.
func (a *api) authenticate(w http.ResponseWriter, r *http.Request) (caller, bool) {
	values := r.Header.Values("Authorization")
	if len(values) == 0 {
		w.Header().Set("WWW-Authenticate", challenge)
		problem.Write(w, &problem.Problem{
			Status: http.StatusUnauthorized,
			Detail: "This request needs an API token, sent as Authorization: Bearer <token>.",
		})
		return caller{}, false
	}

	secret, ok := bearer(values)
	if !ok {
		a.refuse(w, r, secret)
		return caller{}, false
	}
	user, tok, err := a.o.Tokens.Lookup(r.Context(), secret)
	if errors.Is(err, auth.ErrNoToken) {
		a.refuse(w, r, secret)
		return caller{}, false
	}
	if err != nil {
		a.fail(w, r, fmt.Errorf("authenticate: %w", err))
		return caller{}, false
	}
	server.LogUser(r.Context(), user.ID)
	server.LogToken(r.Context(), tok.ID)
	return caller{user: user, token: tok}, true
}

// bearer returns the token from the Authorization header values, and false
// unless there is exactly one header using the Bearer scheme with a token
// after it. When it returns false, sent is whatever was sent in the token's
// place, for the log.
func bearer(values []string) (sent string, ok bool) {
	if len(values) != 1 {
		return values[0], false
	}
	scheme, credential, found := strings.Cut(values[0], " ")
	if !found {
		return values[0], false
	}
	credential = strings.Trim(credential, " \t")
	return credential, strings.EqualFold(scheme, "Bearer") && credential != ""
}

// refuse answers a token that was not accepted, the same way whatever was
// wrong with it, and logs the client's address with no more of what was sent
// than auth.TokenPrefix gives.
func (a *api) refuse(w http.ResponseWriter, r *http.Request, sent string) {
	addr, _ := clientip.Resolve(r, a.o.TrustedProxies)
	client := "unknown"
	if addr.IsValid() {
		client = addr.String()
	}
	a.o.Logger.WarnContext(r.Context(), "api token refused",
		"client", client,
		"token_prefix", auth.TokenPrefix(sent),
	)
	w.Header().Set("WWW-Authenticate", challengeInvalidToken)
	problem.Write(w, &problem.Problem{Status: http.StatusUnauthorized, Detail: "The API token was not accepted."})
}

// tokenInQuery reports whether rawQuery seems to carry a token: a parameter
// named access_token or token, or any name or value shaped like a token.
// Only the whole shape counts, so a search for a word starting int_ is not
// refused. Such a
// request is refused rather than served, even with a good header, so a
// client learns at once that its token is leaking into addresses. It returns
// what looked like the token, for the log.
//
// It splits on both & and ; and unescapes each part on its own, so a pair
// url.ParseQuery would drop is still seen.
func tokenInQuery(rawQuery string) (string, bool) {
	if rawQuery == "" {
		return "", false
	}
	for _, pair := range strings.FieldsFunc(rawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		key, value, _ := strings.Cut(pair, "=")
		key, value = unescape(key), unescape(value)
		named := strings.EqualFold(key, "access_token") || strings.EqualFold(key, "token")
		switch {
		case named, looksLikeToken(value):
			return value, true
		case looksLikeToken(key):
			return key, true
		}
	}
	return "", false
}

// tokenInPath reports whether a segment of the unescaped path is shaped like
// a token, which is refused as one in the query string is. It returns that
// segment, for the refusal's log, and the path with the segment cut to the
// prefix the log may show, for the request log.
func tokenInPath(p string) (sent, logged string, found bool) {
	segments := strings.Split(p, "/")
	for i, segment := range segments {
		if looksLikeToken(segment) {
			sent, found = segment, true
			segments[i] = auth.TokenPrefix(segment) + "..."
		}
	}
	if !found {
		return "", "", false
	}
	return sent, strings.Join(segments, "/"), true
}

// looksLikeToken reports whether s is the prefix and 64 hex characters, in
// any case, as a token copied or retyped would be.
func looksLikeToken(s string) bool {
	if len(s) != len(tokenPrefix)+64 || !strings.EqualFold(s[:len(tokenPrefix)], tokenPrefix) {
		return false
	}
	for _, c := range []byte(s[len(tokenPrefix):]) {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}

// unescape decodes a query part, or keeps it as sent if it is not valid
// escaping.
func unescape(s string) string {
	if u, err := url.QueryUnescape(s); err == nil {
		return u
	}
	return s
}
