package throttle

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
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
	attrs := map[string]string{"msg": rec.Message, "level": rec.Level.String()}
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

// fail counts n failures as if attempts Allow let through had failed, without
// Allow's checks or the overall rate, to set up a state quickly.
func fail(l *Limiter, account, client string, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for range n {
		l.record(normalize(account), client, time.Now())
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

		// The fifth attempt, let through, counts at once.
		wantRefused(t, l, "root", "198.51.100.1", time.Second)
		wantAllowed(t, l, "root", "198.51.100.2")
		wantAllowed(t, l, "alice", "198.51.100.1")

		time.Sleep(999 * time.Millisecond)
		wantRefused(t, l, "root", "198.51.100.1", time.Millisecond)
		time.Sleep(time.Millisecond)
		wantAllowed(t, l, "root", "198.51.100.1")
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
		time.Sleep(15 * time.Minute)
		wantAllowed(t, l, "root", "198.51.100.1")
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

		fail(l, "user0", "198.51.100.1", 1)
		time.Sleep(5 * time.Minute)
		for i := 1; i < 19; i++ {
			fail(l, fmt.Sprintf("user%d", i), "198.51.100.1", 1)
		}
		if got := rec.logged(limitClient); len(got) != 0 {
			t.Fatalf("logged before the limit: %v", got)
		}

		wantAllowed(t, l, "user19", "198.51.100.1")
		wantRefused(t, l, "someone", "198.51.100.1", 10*time.Minute)
		wantAllowed(t, l, "someone", "198.51.100.2")
		got := rec.logged(limitClient)
		if len(got) != 1 || got[0]["client"] != "198.51.100.1" || got[0]["account"] != "user19" {
			t.Fatalf("logged %v, want one record for client 198.51.100.1 and account user19", got)
		}

		// The oldest failure leaves the window, making room for one more,
		// which reaches the limit again.
		time.Sleep(10 * time.Minute)
		wantAllowed(t, l, "someone", "198.51.100.1")
		wantRefused(t, l, "someone", "198.51.100.1", 5*time.Minute)
		if got := rec.logged(limitClient); len(got) != 2 {
			t.Errorf("logged %d times, want twice", len(got))
		}
	})
}

// failAccount makes n attempts at account, each from a new client and spaced
// for the overall rate so no other limit is reached. Every one must be let
// through: the account limit never refuses.
func failAccount(t *testing.T, l *Limiter, account string, from, n int) {
	t.Helper()
	for i := range n {
		time.Sleep(time.Second / ratePerSecond)
		wantAllowed(t, l, account, fmt.Sprintf("client%d", from+i))
	}
}

func TestAccountLimitIsOnlyLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()

		failAccount(t, l, "root", 0, 99)
		if got := rec.logged(limitAccount); len(got) != 0 {
			t.Fatalf("logged before the limit: %v", got)
		}
		failAccount(t, l, "root", 99, 1)
		got := rec.logged(limitAccount)
		if len(got) != 1 || got[0]["account"] != "root" || got[0]["client"] != "client99" {
			t.Fatalf("logged %v, want one record for account root and client client99", got)
		}
		if got[0]["msg"] != "attempt limit reached" || got[0]["level"] != "WARN" {
			t.Errorf("record = %v, want a warning that the attempt limit was reached", got[0])
		}

		// Attempts are still let through, and the count starts over: the
		// next record comes 100 failures later.
		failAccount(t, l, "root", 100, 99)
		if got := rec.logged(limitAccount); len(got) != 1 {
			t.Fatalf("logged %d times before the count refilled, want once", len(got))
		}
		failAccount(t, l, "root", 199, 1)
		if got := rec.logged(limitAccount); len(got) != 2 {
			t.Errorf("logged %d times after 200 failures, want twice", len(got))
		}
	})
}

func TestAccountLimitNeedsFailuresInARow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()
		failAccount(t, l, "root", 0, 98)
		// The 99th attempt succeeds.
		wantAllowed(t, l, "root", "203.0.113.1")
		l.Success("root", "203.0.113.1")
		failAccount(t, l, "root", 99, 1)
		if got := rec.logged(limitAccount); len(got) != 0 {
			t.Errorf("logged %v after a success broke the run", got)
		}
	})
}

func TestAccountCountOutlastsSlowGuessing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()
		for i := range 100 {
			time.Sleep(accountTTL - time.Second)
			failAccount(t, l, "root", i, 1)
		}
		if got := rec.logged(limitAccount); len(got) != 1 {
			t.Errorf("logged %d times, want once", len(got))
		}

		// A day without failures forgets the count.
		failAccount(t, l, "root", 100, 99)
		time.Sleep(accountTTL)
		failAccount(t, l, "root", 199, 1)
		if got := rec.logged(limitAccount); len(got) != 1 {
			t.Errorf("logged %d times after the count expired, want once", len(got))
		}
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

func TestRefusalsCountNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := newLimiter()
		fail(l, "root", "198.51.100.1", 5)
		for range 20 {
			l.Allow("root", "198.51.100.1")
		}
		// Still the delay for 5 failures, not 25.
		wantRefused(t, l, "root", "198.51.100.1", time.Second)
	})
}

func TestConcurrentAttemptsCannotPassALimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, _ := newLimiter()
		var passed atomic.Int32
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				if _, ok := l.Allow("root", "198.51.100.1"); ok {
					passed.Add(1)
				}
			})
		}
		wg.Wait()
		// The overall rate would let 10 through; the pair limit is lower.
		if got := passed.Load(); got != pairFree {
			t.Errorf("%d attempts passed, want %d", got, pairFree)
		}
	})
}

func TestSuccessResetsAccountAndPairOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, rec := newLimiter()

		fail(l, "root", "198.51.100.1", 4)
		fail(l, "root", "198.51.100.2", 5)
		for i := range 14 {
			fail(l, fmt.Sprintf("user%d", i), "198.51.100.1", 1)
		}
		// The client now has 18 failures; this attempt makes 19 until it
		// succeeds, which takes it back.
		wantAllowed(t, l, "root", "198.51.100.1")
		l.Success("root", "198.51.100.1")

		wantAllowed(t, l, "root", "198.51.100.1")
		// The client's count is kept: one more failure reaches its limit.
		wantAllowed(t, l, "other", "198.51.100.1")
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
				if k != "msg" && k != "level" && k != "limit" && k != "client" && k != "account" {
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
		if l.pairs[pair{"root", "198.51.100.1"}] != nil || l.clients["198.51.100.1"] != nil || l.accounts["root"] != nil {
			t.Error("entries are left after a day")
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
		fail(l, "alice", "198.51.100.3", 1)

		if len(l.pairs) != 3 || len(l.clients) != 3 {
			t.Fatalf("pairs %d, clients %d, want 3 each", len(l.pairs), len(l.clients))
		}
		// The oldest pair made room; the newer ones are still delayed.
		wantRefused(t, l, "root", "198.51.100.1", 15*time.Minute-time.Second)
		wantRefused(t, l, "root", "198.51.100.2", 15*time.Minute)
		wantAllowed(t, l, "root", "198.51.100.0")
	})
}
