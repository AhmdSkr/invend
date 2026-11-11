package throttle

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// recorder keeps the attributes of every log record.
type recorder struct {
	mu      sync.Mutex
	records []map[string]string
}

func (r *recorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *recorder) WithAttrs([]slog.Attr) slog.Handler       { return r }
func (r *recorder) WithGroup(string) slog.Handler            { return r }

func (r *recorder) Handle(_ context.Context, rec slog.Record) error {
	attrs := map[string]string{"msg": rec.Message}
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, attrs)
	return nil
}

// logged returns the records for one limit.
func (r *recorder) logged(limit string) []map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []map[string]string
	for _, rec := range r.records {
		if rec["limit"] == limit {
			out = append(out, rec)
		}
	}
	return out
}

func newLimiter() (*Limiter, *recorder) {
	rec := &recorder{}
	return New(slog.New(rec)), rec
}

func fail(l *Limiter, account, client string, n int) {
	for range n {
		l.Failure(account, client)
	}
}

func wantAllowed(t *testing.T, l *Limiter, account, client string) {
	t.Helper()
	if wait, ok := l.Allow(account, client); !ok {
		t.Fatalf("Allow(%q, %q) refused for %v, want allowed", account, client, wait)
	}
}

func wantRefused(t *testing.T, l *Limiter, account, client string, want time.Duration) {
	t.Helper()
	wait, ok := l.Allow(account, client)
	if ok {
		t.Fatalf("Allow(%q, %q) allowed, want refused for %v", account, client, want)
	}
	if wait != want {
		t.Fatalf("Allow(%q, %q) retry after %v, want %v", account, client, wait, want)
	}
}

func TestDelayDoublesUpToCeiling(t *testing.T) {
	tests := []struct {
		failures int
		want     time.Duration
	}{
		{0, 0},
		{4, 0},
		{5, time.Second},
		{6, 2 * time.Second},
		{7, 4 * time.Second},
		{14, 512 * time.Second},
		{15, 15 * time.Minute},
		{1000, 15 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d failures", tt.failures), func(t *testing.T) {
			if got := delay(tt.failures); got != tt.want {
				t.Errorf("delay(%d) = %v, want %v", tt.failures, got, tt.want)
			}
		})
	}
}

func TestAccountClientDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()

		fail(l, "root", "198.51.100.1", 4)
		wantAllowed(t, l, "root", "198.51.100.1")

		l.Failure("root", "198.51.100.1")
		wantRefused(t, l, "root", "198.51.100.1", time.Second)
		wantAllowed(t, l, "root", "198.51.100.2")
		wantAllowed(t, l, "alice", "198.51.100.1")

		time.Sleep(999 * time.Millisecond)
		wantRefused(t, l, "root", "198.51.100.1", time.Millisecond)
		time.Sleep(time.Millisecond)
		wantAllowed(t, l, "root", "198.51.100.1")

		l.Failure("root", "198.51.100.1")
		wantRefused(t, l, "root", "198.51.100.1", 2*time.Second)

		if got := rec.logged(limitAccountClient); len(got) != 1 {
			t.Fatalf("logged %d times, want once: %v", len(got), got)
		}
		if got := rec.logged(limitAccountClient)[0]; got["account"] != "root" || got["client"] != "198.51.100.1" {
			t.Errorf("log record = %v, want account root and client 198.51.100.1", got)
		}
	})
}

func TestAccountClientDelayStopsAtCeiling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := newLimiter()
		fail(l, "root", "198.51.100.1", 15)
		wantRefused(t, l, "root", "198.51.100.1", 15*time.Minute)
		l.Failure("root", "198.51.100.1")
		wantRefused(t, l, "root", "198.51.100.1", 15*time.Minute)
	})
}

func TestAccountsAreCaseInsensitive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := newLimiter()
		fail(l, "Root", "198.51.100.1", 5)
		wantRefused(t, l, "ROOT", "198.51.100.1", time.Second)
	})
}

func TestClientWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()

		l.Failure("user0", "198.51.100.1")
		time.Sleep(5 * time.Minute)
		for i := 1; i < 19; i++ {
			l.Failure(fmt.Sprintf("user%d", i), "198.51.100.1")
		}
		wantAllowed(t, l, "someone", "198.51.100.1")
		if got := rec.logged(limitClient); len(got) != 0 {
			t.Fatalf("logged before the limit: %v", got)
		}

		l.Failure("user19", "198.51.100.1")
		wantRefused(t, l, "someone", "198.51.100.1", 10*time.Minute)
		wantAllowed(t, l, "someone", "198.51.100.2")

		time.Sleep(10 * time.Minute)
		wantAllowed(t, l, "someone", "198.51.100.1")

		if got := rec.logged(limitClient); len(got) != 1 || got[0]["client"] != "198.51.100.1" || got[0]["account"] != "user19" {
			t.Errorf("logged %v, want one record for client 198.51.100.1 and account user19", got)
		}
	})
}

func TestAccountPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()

		for i := range 100 {
			l.Failure("root", fmt.Sprintf("198.51.100.%d", i))
		}
		wantRefused(t, l, "root", "203.0.113.1", time.Hour)
		wantAllowed(t, l, "alice", "203.0.113.1")

		time.Sleep(time.Hour)
		wantAllowed(t, l, "root", "203.0.113.1")

		if got := rec.logged(limitAccount); len(got) != 1 || got[0]["account"] != "root" {
			t.Errorf("logged %v, want one record for account root", got)
		}
	})
}

func TestAccountPauseNeedsFailuresInARow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := newLimiter()
		for i := range 99 {
			l.Failure("root", fmt.Sprintf("198.51.100.%d", i))
		}
		l.Success("root", "203.0.113.1")
		l.Failure("root", "198.51.100.200")
		wantAllowed(t, l, "root", "203.0.113.2")
	})
}

func TestAccountCountOutlastsSlowGuessing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := newLimiter()
		for i := range 100 {
			time.Sleep(2 * time.Hour)
			l.Failure("root", fmt.Sprintf("198.51.100.%d", i))
		}
		wantRefused(t, l, "root", "203.0.113.1", accountPause)
	})
}

func TestOverallRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()

		for i := range 10 {
			wantAllowed(t, l, "root", fmt.Sprintf("198.51.100.%d", i))
		}
		wantRefused(t, l, "root", "198.51.100.10", 100*time.Millisecond)
		wantRefused(t, l, "alice", "198.51.100.11", 100*time.Millisecond)

		time.Sleep(100 * time.Millisecond)
		wantAllowed(t, l, "root", "198.51.100.10")
		wantRefused(t, l, "root", "198.51.100.12", 100*time.Millisecond)

		got := rec.logged(limitOverall)
		if len(got) != 2 {
			t.Fatalf("logged %d times, want once per time the limit was reached: %v", len(got), got)
		}
		if got[0]["client"] != "198.51.100.10" || got[0]["account"] != "root" {
			t.Errorf("log record = %v, want the attempt that reached the limit", got[0])
		}
	})
}

func TestRefusalsTakeNoToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := newLimiter()
		fail(l, "root", "198.51.100.1", 5)
		for range 20 {
			l.Allow("root", "198.51.100.1")
		}
		wantAllowed(t, l, "alice", "198.51.100.2")
	})
}

func TestSuccessResetsAccountAndPairOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()

		fail(l, "root", "198.51.100.1", 5)
		fail(l, "root", "198.51.100.2", 5)
		for i := range 14 {
			l.Failure(fmt.Sprintf("user%d", i), "198.51.100.1")
		}
		l.Success("root", "198.51.100.1")

		wantAllowed(t, l, "root", "198.51.100.1")
		// The client's count is kept: one more failure reaches its limit.
		l.Failure("other", "198.51.100.1")
		wantRefused(t, l, "someone", "198.51.100.1", clientWindow)
		// Another client's delay on the same account is kept.
		wantRefused(t, l, "root", "198.51.100.2", time.Second)

		// Reaching a limit again after a reset is logged again.
		fail(l, "root", "198.51.100.1", 5)
		if got := rec.logged(limitAccountClient); len(got) != 3 {
			t.Errorf("logged %d times, want 3: %v", len(got), got)
		}
	})
}

func TestNoKeyOrCodeIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()
		fail(l, "root", "198.51.100.1", 5)
		for _, r := range rec.records {
			for k := range r {
				if k != "msg" && k != "limit" && k != "client" && k != "account" {
					t.Errorf("unexpected log attribute %q in %v", k, r)
				}
			}
		}
	})
}

func TestExpiredEntriesAreForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := newLimiter()
		fail(l, "root", "198.51.100.1", 7)

		time.Sleep(accountTTL)
		wantAllowed(t, l, "alice", "198.51.100.9") // any call sweeps
		if n := len(l.pairs) + len(l.clients) + len(l.accounts); n != 0 {
			t.Errorf("%d entries left after a day, want 0", n)
		}

		// The delay starts over rather than carrying on from 7 failures.
		fail(l, "root", "198.51.100.1", 5)
		wantRefused(t, l, "root", "198.51.100.1", time.Second)
	})
}

func TestEntriesAreCapped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := newLimiter()
		l.maxEntries = 3

		for i := range 3 {
			if i > 0 {
				time.Sleep(time.Second)
			}
			fail(l, "root", fmt.Sprintf("198.51.100.%d", i), 15)
		}
		l.Failure("alice", "198.51.100.3")

		if len(l.pairs) != 3 || len(l.clients) != 3 {
			t.Fatalf("pairs %d, clients %d, want 3 each", len(l.pairs), len(l.clients))
		}
		// The oldest pair made room; the newer ones are still delayed.
		wantAllowed(t, l, "root", "198.51.100.0")
		wantRefused(t, l, "root", "198.51.100.1", 15*time.Minute-time.Second)
		wantRefused(t, l, "root", "198.51.100.2", 15*time.Minute)
	})
}
