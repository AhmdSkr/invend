package server

import (
	"cmp"
	"net/http"
	"slices"
	"sync"
	"time"
)

// runningRequest is what a shutdown reports about a request. It holds the path
// and never the query string, for the same reason the request log does.
type runningRequest struct {
	method  string
	path    string
	started time.Time
}

// inFlight knows which requests are inside a handler right now. net/http only
// tracks connections, which can neither name a stuck request nor say when a
// handler has returned after its connection was closed.
type inFlight struct {
	mu      sync.Mutex
	running map[*runningRequest]struct{}
	removed chan struct{} // holds one token after a removal, to wake wait
}

func newInFlight() *inFlight {
	return &inFlight{
		running: make(map[*runningRequest]struct{}),
		removed: make(chan struct{}, 1),
	}
}

// track registers a request for as long as next is running it.
//
// The removal is deferred so a panicking handler can't leave a request behind
// that a shutdown would then wait for.
func (f *inFlight) track(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := &runningRequest{method: r.Method, path: r.URL.Path, started: time.Now()}
		f.add(req)
		defer f.remove(req)

		next.ServeHTTP(w, r)
	})
}

func (f *inFlight) add(req *runningRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[req] = struct{}{}
}

func (f *inFlight) remove(req *runningRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.running, req)
	select {
	case f.removed <- struct{}{}:
	default: // a token is already there, and one is enough to wake wait
	}
}

func (f *inFlight) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.running)
}

// snapshot returns the running requests, oldest first, because the one that
// has been stuck longest is the one an operator wants to read first.
func (f *inFlight) snapshot() []runningRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	requests := make([]runningRequest, 0, len(f.running))
	for req := range f.running {
		requests = append(requests, *req)
	}
	slices.SortFunc(requests, func(a, b runningRequest) int {
		return cmp.Or(a.started.Compare(b.started), cmp.Compare(a.path, b.path))
	})
	return requests
}

// wait returns once no request is running or timeout fires, whichever is
// first: a handler that never returns must not hold the process open.
//
// It counts again after every removal because a connection accepted before the
// stop can still start a request during the wait. A sync.WaitGroup can't allow
// that: an Add landing behind the last Done, while Wait is waking, panics.
func (f *inFlight) wait(timeout <-chan time.Time) {
	for f.count() > 0 {
		select {
		case <-f.removed:
		case <-timeout:
			return
		}
	}
}
