package auth

import (
	"bytes"
	"errors"
	"regexp"
	"testing"
	"testing/synctest"
	"time"
)

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func TestCreateIssuesANewTokenAndStoresOnlyItsHash(t *testing.T) {
	d := openDB(t)
	root, _ := newRoot(t, d)
	first, sess := newSession(t, d, root.ID)
	second, _ := newSession(t, d, root.ID)

	if !tokenPattern.MatchString(first) {
		t.Errorf("token %q is not 32 bytes of unpadded base64url", first)
	}
	if first == second {
		t.Error("two sign-ins got the same token")
	}
	var stored []byte
	if err := d.QueryRowContext(t.Context(), "SELECT token_hash FROM sessions WHERE id = ?", sess.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, digest(first)) {
		t.Error("stored hash is not the SHA-256 of the token")
	}
}

func TestCreateNeverReusesAnID(t *testing.T) {
	d := openDB(t)
	root, _ := newRoot(t, d)
	newSession(t, d, root.ID)
	newest, ended := newSession(t, d, root.ID)
	if err := NewSessions(d).EndToken(t.Context(), newest); err != nil {
		t.Fatal(err)
	}

	_, next := newSession(t, d, root.ID)

	if next.ID <= ended.ID {
		t.Errorf("new session ID %d, want above the ended %d", next.ID, ended.ID)
	}
}

func TestLookupFindsTheSessionAndItsUser(t *testing.T) {
	d := openDB(t)
	sessions := NewSessions(d)
	root, _ := newRoot(t, d)
	token, created := newSession(t, d, root.ID)

	user, sess, err := sessions.Lookup(t.Context(), token)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if user.ID != root.ID || user.Name != "root" || !user.IsRoot {
		t.Errorf("user = %+v, want root", user)
	}
	if sess != created {
		t.Errorf("session = %+v, want %+v", sess, created)
	}

	for _, bad := range []string{"", "nonsense", token + "x"} {
		if _, _, err := sessions.Lookup(t.Context(), bad); !errors.Is(err, ErrNoSession) {
			t.Errorf("Lookup(%q) = %v, want ErrNoSession", bad, err)
		}
	}
}

func TestLookupEndsASessionUnusedForSevenDays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		sessions := NewSessions(d)
		root, _ := newRoot(t, d)
		used, _ := newSession(t, d, root.ID)
		idle, _ := newSession(t, d, root.ID)

		time.Sleep(idleLimit - time.Second)
		if _, _, err := sessions.Lookup(t.Context(), used); err != nil {
			t.Fatalf("Lookup just before the idle limit: %v", err)
		}
		time.Sleep(time.Second)
		if _, _, err := sessions.Lookup(t.Context(), idle); !errors.Is(err, ErrNoSession) {
			t.Errorf("Lookup at the idle limit = %v, want ErrNoSession", err)
		}
		if _, _, err := sessions.Lookup(t.Context(), used); err != nil {
			t.Errorf("Lookup of the session used a second ago: %v", err)
		}
	})
}

func TestLookupRecordsUseAtMostHourly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		sessions := NewSessions(d)
		root, _ := newRoot(t, d)
		token, created := newSession(t, d, root.ID)

		time.Sleep(touchInterval)
		_, sess, err := sessions.Lookup(t.Context(), token)
		if err != nil {
			t.Fatal(err)
		}
		if sess.LastUsedAt != created.LastUsedAt || sess.ExpiresAt != created.ExpiresAt {
			t.Errorf("use within the hour moved the session to %+v", sess)
		}

		time.Sleep(time.Millisecond)
		now := time.Now()
		if _, sess, err = sessions.Lookup(t.Context(), token); err != nil {
			t.Fatal(err)
		}
		if !sess.LastUsedAt.Equal(now) || !sess.ExpiresAt.Equal(now.Add(idleLimit)) {
			t.Errorf("after an hour, session = %+v; want last used %v, expiring %v", sess, now, now.Add(idleLimit))
		}
		if _, again, err := sessions.Lookup(t.Context(), token); err != nil || again != sess {
			t.Errorf("Lookup did not persist the use: %+v, %v; want %+v", again, err, sess)
		}
	})
}

func TestLookupEndsASessionThirtyDaysAfterSignInHoweverUsed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		sessions := NewSessions(d)
		root, _ := newRoot(t, d)
		token, created := newSession(t, d, root.ID)

		for range 4 {
			time.Sleep(6 * 24 * time.Hour)
			if _, _, err := sessions.Lookup(t.Context(), token); err != nil {
				t.Fatalf("Lookup at %v: %v", time.Since(created.CreatedAt), err)
			}
		}
		_, sess, err := sessions.Lookup(t.Context(), token)
		if err != nil {
			t.Fatal(err)
		}
		if want := created.CreatedAt.Add(MaxSessionAge); !sess.ExpiresAt.Equal(want) {
			t.Errorf("expiry after 24 days = %v, want sign-in plus 30 days, %v", sess.ExpiresAt, want)
		}
		time.Sleep(6 * 24 * time.Hour)
		if _, _, err := sessions.Lookup(t.Context(), token); !errors.Is(err, ErrNoSession) {
			t.Errorf("Lookup at 30 days = %v, want ErrNoSession", err)
		}
	})
}

func TestCreateDeletesExpiredSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		root, _ := newRoot(t, d)
		newSession(t, d, root.ID)
		time.Sleep(idleLimit)
		newSession(t, d, root.ID)
		if n := count(t, d, "sessions"); n != 1 {
			t.Errorf("%d sessions stored, want only the new one", n)
		}
	})
}

func TestListShowsLiveSessionsMostRecentlyUsedFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		sessions := NewSessions(d)
		root, _ := newRoot(t, d)
		newSession(t, d, root.ID) // expires before the listing
		time.Sleep(2 * 24 * time.Hour)
		_, older := newSession(t, d, root.ID)
		time.Sleep(time.Hour)
		_, newer := newSession(t, d, root.ID)
		time.Sleep(idleLimit - 2*24*time.Hour)

		got, err := sessions.List(t.Context(), root.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0] != newer || got[1] != older {
			t.Errorf("List = %+v, want %+v then %+v", got, newer, older)
		}
		if got, err := sessions.List(t.Context(), root.ID+1); err != nil || len(got) != 0 {
			t.Errorf("List for another user = %+v, %v; want none", got, err)
		}
	})
}

func TestEndEndsOnlyTheUsersOwnSession(t *testing.T) {
	d := openDB(t)
	sessions := NewSessions(d)
	root, _ := newRoot(t, d)
	exec(t, d, "INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('other', randomblob(32), 0, 0, 0)")
	token, sess := newSession(t, d, root.ID)

	if err := sessions.End(t.Context(), sess.ID, root.ID+1); !errors.Is(err, ErrNoSession) {
		t.Errorf("End by another user = %v, want ErrNoSession", err)
	}
	if err := sessions.End(t.Context(), sess.ID, root.ID); err != nil {
		t.Fatalf("End: %v", err)
	}
	if _, _, err := sessions.Lookup(t.Context(), token); !errors.Is(err, ErrNoSession) {
		t.Errorf("Lookup after End = %v, want ErrNoSession", err)
	}
	if err := sessions.End(t.Context(), sess.ID, root.ID); !errors.Is(err, ErrNoSession) {
		t.Errorf("second End = %v, want ErrNoSession", err)
	}
}

func TestEndOthersKeepsOnlyTheCurrentSession(t *testing.T) {
	d := openDB(t)
	sessions := NewSessions(d)
	root, _ := newRoot(t, d)
	keepToken, keep := newSession(t, d, root.ID)
	newSession(t, d, root.ID)
	newSession(t, d, root.ID)

	if err := sessions.EndOthers(t.Context(), root.ID, keep.ID); err != nil {
		t.Fatalf("EndOthers: %v", err)
	}
	if _, _, err := sessions.Lookup(t.Context(), keepToken); err != nil {
		t.Errorf("kept session: %v", err)
	}
	if n := count(t, d, "sessions"); n != 1 {
		t.Errorf("%d sessions left, want 1", n)
	}
}

func TestEndTokenSignsOut(t *testing.T) {
	d := openDB(t)
	sessions := NewSessions(d)
	root, _ := newRoot(t, d)
	token, _ := newSession(t, d, root.ID)

	if err := sessions.EndToken(t.Context(), token); err != nil {
		t.Fatalf("EndToken: %v", err)
	}
	if _, _, err := sessions.Lookup(t.Context(), token); !errors.Is(err, ErrNoSession) {
		t.Errorf("Lookup after sign-out = %v, want ErrNoSession", err)
	}
	if err := sessions.EndToken(t.Context(), token); err != nil {
		t.Errorf("signing out twice = %v, want nil", err)
	}
}
