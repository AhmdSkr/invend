// Package throttle limits guessing of sign-in keys and setup codes. Counters
// live in memory: a restart forgets them, which costs an attacker nothing they
// couldn't get by waiting, and keeps failed attempts out of the database.
package throttle

import (
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// One client guessing one account gets a few tries, then waits ever longer.
const (
	pairFree  = 5
	pairDelay = time.Second
	pairMax   = 15 * time.Minute
	// A pair quiet this long starts over. It is longer than pairMax so the
	// longest delay is never forgotten while it applies.
	pairTTL = time.Hour
)

// One client spreading guesses over many accounts.
const (
	clientLimit  = 20
	clientWindow = 15 * time.Minute
)

// Many clients guessing one account. Reaching the limit is only logged, never
// a pause: anyone could otherwise lock the owner out by guessing. The count is
// kept for a day after the last failure, so slow guessing still adds up.
const (
	accountLimit = 100
	accountTTL   = 24 * time.Hour
)

// ratePerSecond caps attempts overall, for load. Bursts of up to one second's
// worth are allowed.
const ratePerSecond = 10

// Memory bounds. Entries are made only by failures, which the overall rate
// already caps, so maxEntries is a backstop rather than the usual limit.
// Account names are cut short because a client chooses them.
const (
	maxEntries    = 50_000
	maxAccountLen = 128
	sweepEvery    = time.Minute
)

// Names of the limits, as logged.
const (
	limitAccountClient = "account_client"
	limitClient        = "client"
	limitAccount       = "account"
	limitOverall       = "overall"
)

// Limiter counts failed attempts per account and client. Accounts are
// compared case-insensitively. Clients are opaque keys such as clientip.Key.
// It is safe for concurrent use and never blocks: the caller answers a refusal
// with 429 and Retry-After.
type Limiter struct {
	log        *slog.Logger
	maxEntries int

	mu          sync.Mutex
	pairs       map[pair]*pairState
	clients     map[string]*clientState
	accounts    map[string]*accountState
	tokens      float64
	refilled    time.Time
	rateLimited bool
	swept       time.Time
}

// New returns a Limiter that logs each limit it reaches to log.
func New(log *slog.Logger) *Limiter {
	return &Limiter{
		log:        log,
		maxEntries: maxEntries,
		pairs:      map[pair]*pairState{},
		clients:    map[string]*clientState{},
		accounts:   map[string]*accountState{},
		tokens:     ratePerSecond,
		refilled:   time.Now(),
	}
}

// Allow reports whether an attempt may go ahead, and if not, how long until
// one might. It is called before the credentials are checked, and counts an
// attempt it lets through as a failure at once, so attempts made side by side
// can't all pass a limit only one more failure would reach. Success takes the
// failure back.
func (l *Limiter) Allow(account, client string) (retryAfter time.Duration, ok bool) {
	account = normalize(account)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.sweep(now)

	var wait time.Duration
	if s := l.clients[client]; s != nil && s.trim(now) >= clientLimit {
		wait = max(wait, s.failures[0].Add(clientWindow).Sub(now))
	}
	if s := l.pairs[pair{account, client}]; s != nil {
		wait = max(wait, s.last.Add(delay(s.failures)).Sub(now))
	}
	if wait > 0 {
		return wait, false
	}

	// Refused attempts above take no token, so they can't starve others.
	l.tokens = min(ratePerSecond, l.tokens+now.Sub(l.refilled).Seconds()*ratePerSecond)
	l.refilled = now
	if l.tokens < 1 {
		if !l.rateLimited {
			l.rateLimited = true
			l.logLimit(limitOverall, account, client)
		}
		return time.Duration((1 - l.tokens) / ratePerSecond * float64(time.Second)), false
	}
	l.tokens--
	l.rateLimited = false
	l.record(account, client, now)
	return 0, true
}

// record counts one failure against the pair, the client and the account,
// logging each limit it reaches. l.mu must be held.
func (l *Limiter) record(account, client string, now time.Time) {
	p := entry(l.pairs, pair{account, client}, l.maxEntries, now)
	p.failures++
	p.last = now
	if p.failures == pairFree {
		l.logLimit(limitAccountClient, account, client)
	}

	c := entry(l.clients, client, l.maxEntries, now)
	before := c.trim(now)
	c.failures = append(c.failures, now)
	if len(c.failures) > clientLimit {
		c.failures = slices.Delete(c.failures, 0, len(c.failures)-clientLimit)
	}
	if before == clientLimit-1 {
		l.logLimit(limitClient, account, client)
	}

	a := entry(l.accounts, account, l.maxEntries, now)
	a.failures++
	a.last = now
	// The count starts over, so a guesser who keeps going is logged again
	// every accountLimit failures rather than on each one.
	if a.failures >= accountLimit {
		a.failures = 0
		l.logLimit(limitAccount, account, client)
	}
}

// Success follows an attempt Allow let through that turned out right. It
// clears the account's count and the delay between the two. Delays other
// clients built up on the account stay, so the owner signing in doesn't let a
// guesser start over. The client's count stays too, so a guesser can't clear
// it by signing in to an account of their own; only the failure Allow counted
// for this attempt is taken back. The newest is taken, which may be a later
// attempt's; that only lets the window free up slightly sooner.
func (l *Limiter) Success(account, client string) {
	account = normalize(account)
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.accounts, account)
	delete(l.pairs, pair{account, client})
	if c := l.clients[client]; c != nil && len(c.failures) > 0 {
		c.failures = c.failures[:len(c.failures)-1]
	}
}

// logLimit names the client and account only; keys and codes never reach the
// limiter, so they can't reach the log.
func (l *Limiter) logLimit(limit, account, client string) {
	l.log.Warn("attempt limit reached", "limit", limit, "client", client, "account", account)
}

// sweep drops expired entries at most once a minute, so memory follows recent
// failures without a background goroutine to stop.
func (l *Limiter) sweep(now time.Time) {
	if now.Sub(l.swept) < sweepEvery {
		return
	}
	l.swept = now
	dropExpired(l.pairs, now)
	dropExpired(l.clients, now)
	dropExpired(l.accounts, now)
}

func normalize(account string) string {
	if len(account) > maxAccountLen {
		account = account[:maxAccountLen]
	}
	return strings.ToLower(account)
}

// delay is how long a pair waits after its last failure: nothing for the
// first few, then doubling up to pairMax.
func delay(failures int) time.Duration {
	if failures < pairFree {
		return 0
	}
	d := pairDelay
	for range failures - pairFree {
		d *= 2
		if d >= pairMax {
			return pairMax
		}
	}
	return d
}

type pair struct{ account, client string }

type state interface {
	expired(now time.Time) bool
	lastFailure() time.Time
}

type pairState struct {
	failures int
	last     time.Time
}

func (s *pairState) expired(now time.Time) bool { return now.Sub(s.last) >= pairTTL }
func (s *pairState) lastFailure() time.Time     { return s.last }

// clientState keeps the times of the latest failures, oldest first.
type clientState struct {
	failures []time.Time
}

// trim drops failures that left the window and returns how many remain.
func (s *clientState) trim(now time.Time) int {
	i := 0
	for i < len(s.failures) && now.Sub(s.failures[i]) >= clientWindow {
		i++
	}
	s.failures = slices.Delete(s.failures, 0, i)
	return len(s.failures)
}

func (s *clientState) expired(now time.Time) bool {
	return len(s.failures) == 0 || now.Sub(s.lastFailure()) >= clientWindow
}

func (s *clientState) lastFailure() time.Time {
	if len(s.failures) == 0 {
		return time.Time{}
	}
	return s.failures[len(s.failures)-1]
}

type accountState struct {
	failures int
	last     time.Time
}

func (s *accountState) expired(now time.Time) bool { return now.Sub(s.last) >= accountTTL }
func (s *accountState) lastFailure() time.Time     { return s.last }

// entry returns the live state for k, making it if needed. When the map is
// full, expired entries go first; if none have, the entry whose last failure
// is oldest is dropped. That favours recent attackers over old ones, but
// filling the map takes maxEntries failures, which the overall rate makes
// take longer than entries live.
func entry[K comparable, V any, P interface {
	*V
	state
}](m map[K]P, k K, limit int, now time.Time) P {
	if s, ok := m[k]; ok && !s.expired(now) {
		return s
	}
	delete(m, k)
	if len(m) >= limit {
		dropExpired(m, now)
	}
	if len(m) >= limit {
		var oldest K
		var at time.Time
		first := true
		for key, s := range m {
			if t := s.lastFailure(); first || t.Before(at) {
				oldest, at, first = key, t, false
			}
		}
		delete(m, oldest)
	}
	s := P(new(V))
	m[k] = s
	return s
}

func dropExpired[K comparable, P state](m map[K]P, now time.Time) {
	maps.DeleteFunc(m, func(_ K, s P) bool { return s.expired(now) })
}
