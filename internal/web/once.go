package web

import (
	"crypto/rand"
	"net/http"
	"sync"
	"time"
)

// held is one value waiting for the session that made it.
type held[T any] struct {
	sessionID int64
	value     T
	expires   time.Time
}

// onceStore holds values in memory between the POST that makes one and the
// GET that shows it, so a reload of either never shows or repeats it. Each
// waits for the session that made it, under a random ID that travels in the
// store's cookie, never in the address, so it stays out of history and logs.
// A restart loses them. It is safe for concurrent use.
type onceStore[T any] struct {
	// cookie names the waiting value. The __Host- prefix makes browsers
	// refuse it unless it is Secure, has path / and no domain.
	cookie string
	wait   time.Duration // how long a value waits before it is dropped
	// limit bounds the store. A value normally waits only for the redirect
	// that follows its POST, so the store is near empty unless browsers stop
	// following redirects.
	limit int

	mu      sync.Mutex
	waiting map[string]held[T]
}

func newOnceStore[T any](cookie string, wait time.Duration, limit int) *onceStore[T] {
	return &onceStore[T]{cookie: cookie, wait: wait, limit: limit, waiting: map[string]held[T]{}}
}

// put holds v for the session sessionID and returns the random ID it waits
// under. Expired values are dropped, and so is any value the session already
// had waiting: the browser's cookie names only the newest. When the store is
// still full, the value nearest to expiring is dropped and evicted says so.
func (st *onceStore[T]) put(sessionID int64, v T) (id string, evicted bool) {
	now := time.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	for other, h := range st.waiting {
		if h.sessionID == sessionID || !now.Before(h.expires) {
			delete(st.waiting, other)
		}
	}
	if len(st.waiting) >= st.limit {
		st.dropOldest()
		evicted = true
	}
	id = rand.Text()
	st.waiting[id] = held[T]{sessionID: sessionID, value: v, expires: now.Add(st.wait)}
	return id, evicted
}

// dropOldest drops the value nearest to expiring. The caller holds mu.
func (st *onceStore[T]) dropOldest() {
	var oldest string
	var at time.Time
	for id, h := range st.waiting {
		if oldest == "" || h.expires.Before(at) {
			oldest, at = id, h.expires
		}
	}
	delete(st.waiting, oldest)
}

// take returns the value waiting under id for sessionID and forgets it, so
// it is shown once however many requests ask at the same time. fits, when
// set, says whether the asking page is the one to show it. A value waiting
// for another session, or that does not fit, is neither returned nor
// dropped.
func (st *onceStore[T]) take(id string, sessionID int64, fits func(T) bool) (T, bool) {
	var none T
	now := time.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	h, ok := st.waiting[id]
	if !ok || h.sessionID != sessionID || (fits != nil && !fits(h.value)) {
		return none, false
	}
	delete(st.waiting, id)
	if !now.Before(h.expires) {
		return none, false
	}
	return h.value, true
}

// hold puts v for sessionID and sets the cookie naming it, which lasts as
// long as v waits. evicted is put's.
func (st *onceStore[T]) hold(w http.ResponseWriter, sessionID int64, v T) (evicted bool) {
	id, evicted := st.put(sessionID, v)
	http.SetCookie(w, &http.Cookie{
		Name:     st.cookie,
		Value:    id,
		Path:     "/",
		MaxAge:   int(st.wait / time.Second),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	return evicted
}

// clearCookie tells the browser to drop the store's cookie.
func (st *onceStore[T]) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     st.cookie,
		Path:     "/",
		MaxAge:   -1,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// takeForPage takes the value r's cookie names for sessionID, for a full
// page to show once, and clears the cookie. Only a full-page GET takes it:
// htmx turning a page of a table, or a HEAD, would use it up unseen. A
// cookie naming nothing that fits is left to expire, as what it names may
// be waiting for another page.
func (st *onceStore[T]) takeForPage(w http.ResponseWriter, r *http.Request, sessionID int64, fits func(T) bool) (T, bool) {
	var none T
	if r.Method != http.MethodGet || isHTMX(r) {
		return none, false
	}
	c, err := r.Cookie(st.cookie)
	if err != nil {
		return none, false
	}
	v, ok := st.take(c.Value, sessionID, fits)
	if !ok {
		return none, false
	}
	st.clearCookie(w)
	return v, true
}
