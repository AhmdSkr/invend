package api

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
)

const challengeInvalid = `Bearer realm="invend", error="invalid_token"`

func TestMissingTokenGetsTheBareChallenge(t *testing.T) {
	f := newFixture(t)
	f.root()

	rec := f.get("/api/v1/me", "")
	readProblem(t, rec, http.StatusUnauthorized)
	if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="invend"` {
		t.Errorf("WWW-Authenticate = %q, want the bare challenge", got)
	}
	if f.log.Len() != 0 {
		t.Errorf("a missing token was logged as refused: %q", f.log)
	}
}

func TestOnlyTheDocumentIsServedWithoutAToken(t *testing.T) {
	f := newFixture(t)
	f.root()

	for pattern, rt := range f.api.routes {
		t.Run(pattern, func(t *testing.T) {
			if pattern == "GET /api/v1/openapi.json" {
				if !rt.isPublic {
					t.Error("the document is not public")
				}
				return
			}
			if rt.isPublic {
				t.Fatal("the route is public")
			}
			method, target, _ := strings.Cut(pattern, " ")
			target = strings.ReplaceAll(target, "{id}", "1")
			rec := f.send(method, target, "", nil)
			readProblem(t, rec, http.StatusUnauthorized)
			if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="invend"` {
				t.Errorf("WWW-Authenticate = %q, want the bare challenge", got)
			}
		})
	}
}

func TestEveryRefusedTokenGetsTheSame401(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		root := f.root()
		ann := f.user("ann")
		_, bobKey, err := f.users.Add(t.Context(), f.actor(), "bob")
		if err != nil {
			t.Fatal(err)
		}
		good, _ := f.token(root, auth.ScopeReadWrite)
		_, expiring, err := f.tokens.Create(t.Context(), f.actor(), root, "short", auth.ScopeRead, auth.Expiry30Days)
		if err != nil {
			t.Fatal(err)
		}
		revoked, revokedTok := f.token(root, auth.ScopeRead)
		if err := f.tokens.Revoke(t.Context(), f.actor(), root.ID, revokedTok.ID); err != nil {
			t.Fatal(err)
		}
		deactivated, _ := f.token(ann, auth.ScopeRead)
		if err := f.users.Deactivate(t.Context(), f.actor(), ann.ID, versionOf(t, f.users, ann.ID)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(31 * 24 * time.Hour)

		tests := []struct {
			name    string
			target  string
			headers []string
		}{
			{"unknown", "/api/v1/me", []string{"Bearer int_" + strings.Repeat("0", 64)}},
			{"malformed", "/api/v1/me", []string{"Bearer not-a-token"}},
			{"a user key", "/api/v1/me", []string{"Bearer " + bobKey}},
			{"expired", "/api/v1/me", []string{"Bearer " + expiring}},
			{"revoked", "/api/v1/me", []string{"Bearer " + revoked}},
			{"owner deactivated", "/api/v1/me", []string{"Bearer " + deactivated}},
			{"another scheme", "/api/v1/me", []string{"Basic " + good}},
			{"no scheme", "/api/v1/me", []string{good}},
			{"scheme only", "/api/v1/me", []string{"Bearer"}},
			{"empty token", "/api/v1/me", []string{"Bearer   "}},
			{"empty header", "/api/v1/me", []string{""}},
			{"two headers", "/api/v1/me", []string{"Bearer " + good, "Bearer " + good}},
			{"access_token in the query", "/api/v1/me?access_token=" + good, []string{"Bearer " + good}},
			{"token in the query", "/api/v1/me?token=" + good, nil},
			{"upper-case name in the query", "/api/v1/me?ACCESS_TOKEN=x", []string{"Bearer " + good}},
			{"a token under another name", "/api/v1/me?q=" + good, []string{"Bearer " + good}},
			{"an escaped token", "/api/v1/me?q=%69" + good[1:], []string{"Bearer " + good}},
			{"a token as a name", "/api/v1/me?" + good, []string{"Bearer " + good}},
			{"after a semicolon", "/api/v1/me?a=1;token=x", []string{"Bearer " + good}},
			{"on the document", "/api/v1/openapi.json?token=x", nil},
			{"on an unknown path", "/api/v1/nope", []string{"Bearer " + revoked}},
			{"a token in the path", "/api/v1/me/" + good, []string{"Bearer " + good}},
			{"an escaped token in the path", "/api/v1/users/%69" + good[1:], []string{"Bearer " + good}},
			{"a token in the path of the document", "/api/v1/" + good + "/openapi.json", nil},
		}
		var first *httptest.ResponseRecorder
		// Subtests cannot run inside a synctest bubble, so each failure names
		// its case.
		for _, tt := range tests {
			r := httptest.NewRequest(http.MethodGet, tt.target, nil)
			for _, h := range tt.headers {
				r.Header.Add("Authorization", h)
			}
			rec := f.serve(r)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s: status = %d, want 401", tt.name, rec.Code)
				continue
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != challengeInvalid {
				t.Errorf("%s: WWW-Authenticate = %q, want %q", tt.name, got, challengeInvalid)
			}
			if first == nil {
				first = rec
				continue
			}
			if rec.Body.String() != first.Body.String() || !headersEqual(rec.Header(), first.Header()) {
				t.Errorf("%s: answer %v %q differs from %v %q", tt.name, rec.Header(), rec.Body, first.Header(), first.Body)
			}
		}

		if rec := f.get("/api/v1/me", good); rec.Code != http.StatusOK {
			t.Errorf("the good token: status = %d, want 200", rec.Code)
		}
	})
}

func TestTheSchemeIsCaseInsensitive(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)

	for _, scheme := range []string{"Bearer", "bearer", "BEARER", "bEaReR"} {
		t.Run(scheme, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
			r.Header.Set("Authorization", scheme+" "+secret)
			if rec := f.serve(r); rec.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", rec.Code)
			}
		})
	}
}

func TestRevokeAndDeactivationCountOnTheNextRequest(t *testing.T) {
	f := newFixture(t)
	root := f.root()
	ann := f.user("ann")
	rootSecret, rootTok := f.token(root, auth.ScopeRead)
	annSecret, _ := f.token(ann, auth.ScopeRead)

	for _, secret := range []string{rootSecret, annSecret} {
		if rec := f.get("/api/v1/me", secret); rec.Code != http.StatusOK {
			t.Fatalf("before: status = %d, want 200", rec.Code)
		}
	}

	if err := f.tokens.Revoke(t.Context(), f.actor(), root.ID, rootTok.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.users.Deactivate(t.Context(), f.actor(), ann.ID, versionOf(t, f.users, ann.ID)); err != nil {
		t.Fatal(err)
	}

	for name, secret := range map[string]string{"revoked": rootSecret, "deactivated": annSecret} {
		rec := f.get("/api/v1/me", secret)
		readProblem(t, rec, http.StatusUnauthorized)
		if got := rec.Header().Get("WWW-Authenticate"); got != challengeInvalid {
			t.Errorf("%s: WWW-Authenticate = %q, want %q", name, got, challengeInvalid)
		}
	}
}

func TestRefusedTokensAreLoggedByAddressAndPrefixOnly(t *testing.T) {
	f := newFixture(t)
	good, _ := f.token(f.root(), auth.ScopeRead)
	f.api.o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	unknown := "int_" + strings.Repeat("ab", 32)

	tests := []struct {
		name       string
		remote     string
		forwarded  string
		target     string
		header     string
		wantClient string
		wantPrefix string
	}{
		{"a bad header", "192.0.2.7:4000", "", "/api/v1/me", "Bearer " + unknown, "192.0.2.7", "int_abab"},
		{"through a trusted proxy", "10.1.2.3:4000", "198.51.100.9", "/api/v1/me", "Bearer " + unknown, "198.51.100.9", "int_abab"},
		{"an untrusted forwarder", "192.0.2.7:4000", "198.51.100.9", "/api/v1/me", "Bearer " + unknown, "192.0.2.7", "int_abab"},
		{"another scheme", "192.0.2.7:4000", "", "/api/v1/me", "Basic dXNlcjpwYXNzd29yZA==", "192.0.2.7", "dXNlcjpw"},
		{"a token in the query", "192.0.2.7:4000", "", "/api/v1/me?token=" + good, "Bearer " + good, "192.0.2.7", good[:8]},
		{"a token in the path", "192.0.2.7:4000", "", "/api/v1/me/" + good, "Bearer " + good, "192.0.2.7", good[:8]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f.log.Reset()
			r := httptest.NewRequest(http.MethodGet, tt.target, nil)
			r.RemoteAddr = tt.remote
			if tt.forwarded != "" {
				r.Header.Set("X-Forwarded-For", tt.forwarded)
			}
			r.Header.Set("Authorization", tt.header)
			readProblem(t, f.serve(r), http.StatusUnauthorized)

			lines := logLines(t, f.log.String())
			if len(lines) != 1 || lines[0]["msg"] != "api token refused" {
				t.Fatalf("log = %q, want one refusal", f.log)
			}
			if got := lines[0]["client"]; got != tt.wantClient {
				t.Errorf("client = %v, want %s", got, tt.wantClient)
			}
			if got := lines[0]["token_prefix"]; got != tt.wantPrefix {
				t.Errorf("token_prefix = %v, want %s", got, tt.wantPrefix)
			}
			for _, secret := range []string{unknown, good, "dXNlcjpwYXNzd29yZA==", "Authorization", "Bearer"} {
				if strings.Contains(f.log.String(), secret) {
					t.Errorf("log %q contains %q", f.log, secret)
				}
			}
		})
	}
}

func TestAcceptedRequestsLogNothingSecret(t *testing.T) {
	f := newFixture(t)
	good, _ := f.token(f.root(), auth.ScopeRead)
	f.withTestRoute("GET /api/v1/test-fail", func(w http.ResponseWriter, r *http.Request) error {
		return http.ErrHandlerTimeout
	})

	f.get("/api/v1/me", good)
	f.get("/api/v1/test-fail", good)
	if strings.Contains(f.log.String(), good) || strings.Contains(f.log.String(), "Authorization") {
		t.Errorf("log %q holds the token or its header", f.log)
	}
}

func TestTokenInQuery(t *testing.T) {
	tok := "int_" + strings.Repeat("0f", 32)
	tests := []struct {
		name     string
		rawQuery string
		want     bool
	}{
		{"none", "", false},
		{"paging", "limit=10&cursor=MTA", false},
		{"a word containing the prefix", "q=print_x", false},
		{"token", "token=abc", true},
		{"token with no value", "token", true},
		{"access_token", "access_token=abc", true},
		{"either name in any case", "Access_Token=abc", true},
		{"a word starting with the prefix", "q=int_cable", false},
		{"a token as a value", "key=" + tok, true},
		{"a token in upper case", "key=" + strings.ToUpper(tok), true},
		{"a token escaped", "key=%69" + tok[1:], true},
		{"a token as a name", tok, true},
		{"a token one character short", "key=" + tok[:len(tok)-1], false},
		{"after a semicolon", "a=1;token=x", true},
		{"after bad escaping", "a=%zz&token=x", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, got := tokenInQuery(tt.rawQuery); got != tt.want {
				t.Errorf("tokenInQuery(%q) = %v, want %v", tt.rawQuery, got, tt.want)
			}
		})
	}
}

func TestTokenInPath(t *testing.T) {
	tok := "int_" + strings.Repeat("0f", 32)
	tests := []struct {
		name       string
		path       string
		wantFound  bool
		wantLogged string
	}{
		{"none", "/api/v1/users/7", false, ""},
		{"a word starting with the prefix", "/api/v1/int_cable", false, ""},
		{"a token one character short", "/api/v1/" + tok[:len(tok)-1], false, ""},
		{"a token", "/api/v1/me/" + tok, true, "/api/v1/me/int_0f0f..."},
		{"a token in upper case", "/api/" + strings.ToUpper(tok) + "/me", true, "/api/INT_0F0F.../me"},
		{"two tokens", "/api/" + tok + "/" + tok, true, "/api/int_0f0f.../int_0f0f..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sent, logged, found := tokenInPath(tt.path)
			if found != tt.wantFound || logged != tt.wantLogged {
				t.Errorf("tokenInPath(%q) = %q, %v; want %q, %v", tt.path, logged, found, tt.wantLogged, tt.wantFound)
			}
			if found && !looksLikeToken(sent) {
				t.Errorf("sent = %q, want the segment that looked like a token", sent)
			}
		})
	}
}

// logLines parses a JSON log, one object per line.
func logLines(t *testing.T, log string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	scanner := bufio.NewScanner(strings.NewReader(log))
	for scanner.Scan() {
		var line map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			t.Fatalf("log line %q is not JSON: %v", scanner.Text(), err)
		}
		lines = append(lines, line)
	}
	return lines
}
