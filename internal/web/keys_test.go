package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// wantKeyGone checks rec is the page for a key already shown or expired, and
// that it shows no key.
func wantKeyGone(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := rec.Body.String()
	if rec.Code != http.StatusGone || !strings.Contains(body, "Key no longer available") || !strings.Contains(body, keyGone) {
		t.Errorf("got %d, want 410 saying the key is gone: %s", rec.Code, body)
	}
	if strings.Contains(body, "inu_") || strings.Contains(body, "QR code of the access key") {
		t.Error("the page for a gone key shows a key")
	}
	if !strings.Contains(body, `class="problem-icon tone-warning`) || !strings.Contains(body, `<a href="/account" class="btn btn-sm btn-primary">Go to Account</a>`) {
		t.Error("the page for a gone key is not the error page leading to the account page")
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

func session(token string) *http.Cookie { return &http.Cookie{Name: sessionCookie, Value: token} }

func TestKeyStoreExpiresAKeyFiveMinutesAfterItIsMade(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ks := newKeyStore(maxWaitingKeys)
		early, _ := ks.put(1, keyPage{Key: "early"})
		late, _ := ks.put(2, keyPage{Key: "late"})

		time.Sleep(5*time.Minute - time.Nanosecond)
		if _, ok := ks.take(early, 1, othersKey); !ok {
			t.Error("a key was gone before five minutes")
		}
		time.Sleep(time.Nanosecond)
		if _, ok := ks.take(late, 2, othersKey); ok {
			t.Error("a key was shown five minutes after it was made")
		}
	})
}

func TestKeyStoreStaysBounded(t *testing.T) {
	t.Parallel()
	t.Run("expired keys are swept", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ks := newKeyStore(maxWaitingKeys)
			for id := range int64(3) {
				ks.put(id, keyPage{Key: "old"})
			}
			time.Sleep(keyWait)
			ks.put(9, keyPage{Key: "new"})
			if n := len(ks.waiting); n != 1 {
				t.Errorf("%d keys held, want 1", n)
			}
		})
	})
	t.Run("a session keeps only its newest key", func(t *testing.T) {
		ks := newKeyStore(maxWaitingKeys)
		older, _ := ks.put(1, keyPage{Key: "older"})
		newer, _ := ks.put(1, keyPage{Key: "newer"})
		if _, ok := ks.take(older, 1, othersKey); ok {
			t.Error("the older key is still held")
		}
		if p, ok := ks.take(newer, 1, othersKey); !ok || p.Key != "newer" {
			t.Error("the newer key is not held")
		}
	})
	t.Run("a full store drops the oldest key", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ks := newKeyStore(2)
			first, _ := ks.put(1, keyPage{Key: "first"})
			time.Sleep(time.Second)
			second, _ := ks.put(2, keyPage{Key: "second"})
			time.Sleep(time.Second)
			third, evicted := ks.put(3, keyPage{Key: "third"})
			if !evicted {
				t.Error("put did not report dropping a key")
			}
			if _, ok := ks.take(first, 1, othersKey); ok {
				t.Error("the oldest key was kept")
			}
			for session, id := range map[int64]string{2: second, 3: third} {
				if _, ok := ks.take(id, session, othersKey); !ok {
					t.Errorf("session %d's key was dropped", session)
				}
			}
		})
	})
}

func TestKeyStoreGivesAKeyOutOnceUnderConcurrency(t *testing.T) {
	t.Parallel()
	ks := newKeyStore(maxWaitingKeys)
	id, _ := ks.put(1, keyPage{Key: "k"})
	var shown atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if _, ok := ks.take(id, 1, othersKey); ok {
				shown.Add(1)
			}
		})
	}
	wg.Wait()
	if n := shown.Load(); n != 1 {
		t.Errorf("the key was given out %d times, want 1", n)
	}
}

func TestEverySuccessfulPostRedirects(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	post := func(name, target string, form url.Values, token, want string) *httptest.ResponseRecorder {
		t.Helper()
		if form == nil {
			form = url.Values{}
		}
		rec := s.do(t, http.MethodPost, target, form, token)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
			t.Errorf("%s: got %d to %q, want 303 to %q", name, rec.Code, rec.Header().Get("Location"), want)
		}
		return rec
	}

	setup := post("setup", "/setup", url.Values{"code": {s.setupCode(t)}, "username": {rootName}, "currency": {"USD"}}, "", "/key")
	root := tokenIn(t, setup)
	key := keyIn(t, s.followToKey(t, setup, root))
	other := tokenIn(t, post("sign-in", "/sign-in", url.Values{"username": {rootName}, "key": {key}}, "", "/"))
	ending := s.signIn(t, rootName, key)
	clerk, _, err := s.site.users.Add(t.Context(), s.actor(t), "clerk")
	if err != nil {
		t.Fatal(err)
	}

	post("add a user", "/users", url.Values{"username": {"cashier"}}, root, "/users")
	post("rename", userPath(clerk.ID, "rename"), url.Values{"username": {"clerk2"}}, root, "/users")
	post("deactivate", userPath(clerk.ID, "deactivate"), nil, root, "/users")
	post("reactivate", userPath(clerk.ID, "reactivate"), nil, root, "/users")
	post("new key", userPath(clerk.ID, "key"), nil, root, "/users")
	post("end another session", endPath(sessionID(t, s, other)), nil, root, "/account")
	post("end this session", endPath(sessionID(t, s, ending)), nil, ending, "/sign-in")
	post("end other sessions", "/account/sessions/end-others", nil, root, "/account")
	post("replace your key", "/account/key", nil, root, "/key")
	post("make a token", "/account/tokens", url.Values{"label": {"sync"}, "scope": {"read"}, "expiry": {"30"}}, root, "/token")
	rootUser, _, err := s.sessions.Lookup(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	own, _, err := s.tokens.Create(t.Context(), s.actor(t), rootUser, "own", auth.ScopeRead, auth.ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}
	theirs, _, err := s.tokens.Create(t.Context(), s.actor(t), clerk, "theirs", auth.ScopeRead, auth.ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}
	post("revoke your token", ownTokenPath(own.ID), nil, root, "/account")
	post("revoke a user's token", userTokenPath(clerk.ID, theirs.ID), nil, root, userTokensPath(clerk.ID))
	post("change the currency code", "/currency/code", url.Values{"code": {"EUR"}, "version": {"1"}}, root, "/currency")
	post("change the currency symbol", "/currency/symbol", url.Values{"symbol": {"EUR"}, "version": {"2"}}, root, "/currency")
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	post("archive an item", itemPath(item.ID)+"/archive", nil, root, itemPath(item.ID))
	post("unarchive an item", itemPath(item.ID)+"/unarchive", nil, root, itemPath(item.ID))
	if rec := s.postImage(t, item.ID, item.Version+2, pngImage, root); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != itemPath(item.ID) {
		t.Errorf("upload an image: got %d to %q, want 303 to %q", rec.Code, rec.Header().Get("Location"), itemPath(item.ID))
	}
	post("remove an image", itemPath(item.ID)+"/image/remove", url.Values{"version": {strconv.FormatInt(item.Version+3, 10)}}, root, itemPath(item.ID))
	post("edit an item", itemPath(item.ID)+"/edit", url.Values{
		"version": {strconv.FormatInt(item.Version+4, 10)}, "sku": {"LMP"}, "name": {"Desk lamp, brass"}, "unit": {"pcs"},
	}, root, itemPath(item.ID))
	post("create an item", "/items/new", url.Values{"sku": {"BLB"}, "name": {"Bulb"}, "unit": {"pcs"}}, root, itemPath(item.ID+1))
	post("create a purchase", newPurchasePath, purchaseForm("c0ffeec0ffeec0ffeec0ffeec0ffeec0", at(item, "2", "1.50")), root, purchasePath(1))
	post("sign out", "/sign-out", nil, root, "/sign-in")
}

func TestTheKeyPageShowsTheKeyOnce(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	c := keyCookieIn(s.do(t, http.MethodPost, "/account/key", url.Values{}, root))

	first := s.doWith(t, http.MethodGet, "/key", nil, session(root), c)
	key := keyIn(t, first)
	if kc := keyCookieIn(first); kc == nil || kc.MaxAge >= 0 {
		t.Errorf("key cookie %v was not cleared", kc)
	}

	tests := []struct {
		name    string
		cookies []*http.Cookie
	}{
		{name: "a reload", cookies: []*http.Cookie{session(root), c}},
		{name: "no key cookie", cookies: []*http.Cookie{session(root)}},
		{name: "a made-up id", cookies: []*http.Cookie{session(root), {Name: keyCookie, Value: "MADEUP"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.doWith(t, http.MethodGet, "/key", nil, tt.cookies...)
			wantKeyGone(t, rec)
			if !strings.Contains(rec.Body.String(), `href="/users"`) {
				t.Error("root is not offered the way back to the users page")
			}
		})
	}
	// No reload issued another key: the one shown still signs in.
	s.signIn(t, rootName, key)
}

func TestAKeyIsShownOnlyToTheSessionThatAskedForIt(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rootKey, root := s.setUp(t)
	second := s.signIn(t, rootName, rootKey)
	_, clerkKey := s.addUser(t, root, "clerk")
	clerk := s.signIn(t, "clerk", clerkKey)

	t.Run("your own key", func(t *testing.T) {
		c := keyCookieIn(s.do(t, http.MethodPost, "/account/key", url.Values{}, clerk))
		for _, token := range []string{root, second} {
			wantKeyGone(t, s.doWith(t, http.MethodGet, "/key", nil, session(token), c))
		}
		if strings.Contains(s.doWith(t, http.MethodGet, "/key", nil, session(clerk)).Body.String(), `href="/users"`) {
			t.Error("a user who is not root is offered the users page")
		}
		// The tries did not use the key up: it still waits for its own session.
		keyIn(t, s.doWith(t, http.MethodGet, "/key", nil, session(clerk), c))
	})
	t.Run("a key issued to someone else", func(t *testing.T) {
		c := keyCookieIn(s.do(t, http.MethodPost, "/users", url.Values{"username": {"cashier"}}, root))
		if body := s.doWith(t, http.MethodGet, "/users", nil, session(second), c).Body.String(); keyValue.MatchString(body) {
			t.Error("another session of root sees the key")
		}
		// The key page never shows a key meant for the users page.
		wantKeyGone(t, s.doWith(t, http.MethodGet, "/key", nil, session(root), c))
		wantUserKeyCard(t, s.doWith(t, http.MethodGet, "/users", nil, session(root), c), "cashier")
	})
}

// The key page leaves alone a cookie naming a key it may not show, so a key
// root issued to someone else is still there for the users page.
func TestTheKeyPageLeavesAnotherPagesKeyCookie(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	c := keyCookieIn(s.do(t, http.MethodPost, "/users", url.Values{"username": {"clerk"}}, root))

	rec := s.doWith(t, http.MethodGet, "/key", nil, session(root), c)
	wantKeyGone(t, rec)
	if kc := keyCookieIn(rec); kc != nil {
		t.Errorf("the key page set the key cookie %v", kc)
	}

	users := s.doWith(t, http.MethodGet, "/users", nil, session(root), c)
	wantUserKeyCard(t, users, "clerk")
	if kc := keyCookieIn(users); kc == nil || kc.MaxAge >= 0 {
		t.Errorf("the users page did not clear the key cookie: %v", kc)
	}
}

func TestConcurrentKeyPageRequestsShowTheKeyOnce(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	c := keyCookieIn(s.do(t, http.MethodPost, "/account/key", url.Values{}, root))

	recs := make([]*httptest.ResponseRecorder, 8)
	var wg sync.WaitGroup
	for i := range recs {
		wg.Go(func() {
			recs[i] = s.doWith(t, http.MethodGet, "/key", nil, session(root), c)
		})
	}
	wg.Wait()

	shown := 0
	for _, rec := range recs {
		if keyValue.MatchString(rec.Body.String()) {
			shown++
			continue
		}
		wantKeyGone(t, rec)
	}
	if shown != 1 {
		t.Errorf("the key was shown %d times, want 1", shown)
	}
}

func TestAHeadRequestDoesNotUseTheKeyUp(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	c := keyCookieIn(s.do(t, http.MethodPost, "/account/key", url.Values{}, root))

	head := s.doWith(t, http.MethodHead, "/key", nil, session(root), c)

	if head.Code != http.StatusMethodNotAllowed || head.Header().Get("Allow") != http.MethodGet {
		t.Errorf("HEAD /key = %d with Allow %q, want 405 allowing GET", head.Code, head.Header().Get("Allow"))
	}
	keyIn(t, s.doWith(t, http.MethodGet, "/key", nil, session(root), c))
}

func TestAFullKeyStoreDropsTheOldestKeyAndWarns(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	rootKey, root := s.setUp(t)
	second := s.signIn(t, rootName, rootKey)
	s.site.keys = newKeyStore(1)

	dropped := keyCookieIn(s.do(t, http.MethodPost, "/users", url.Values{"username": {"one"}}, root))
	kept := keyCookieIn(s.do(t, http.MethodPost, "/users", url.Values{"username": {"two"}}, second))

	if body := s.doWith(t, http.MethodGet, "/users", nil, session(root), dropped).Body.String(); keyValue.MatchString(body) {
		t.Error("the dropped key is still shown")
	}
	wantUserKeyCard(t, s.doWith(t, http.MethodGet, "/users", nil, session(second), kept), "two")
	logs := s.logs.String()
	if !strings.Contains(logs, `level=WARN msg="too many new keys waiting to be shown: dropped the oldest"`) {
		t.Errorf("no warning in the log %q", logs)
	}
	if strings.Contains(logs, "inu_") {
		t.Errorf("the log %q contains a key", logs)
	}
}
