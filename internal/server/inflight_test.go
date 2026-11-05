package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

func TestTrackCountsARequestOnlyWhileItsHandlerRuns(t *testing.T) {
	tests := []struct {
		name  string
		after func()
	}{
		{name: "a handler that returns is removed", after: func() {}},
		{name: "a handler that panics is removed", after: func() { panic(http.ErrAbortHandler) }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := newInFlight()
			var during int
			handler := requests.track(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				during = requests.count()
				tt.after()
			}))

			func() {
				defer func() { _ = recover() }()
				handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/items", nil))
			}()

			if during != 1 {
				t.Errorf("count during the request = %d, want 1", during)
			}
			if got := requests.count(); got != 0 {
				t.Errorf("count after the request = %d, want 0", got)
			}
		})
	}
}

func TestSnapshotListsTheOldestRequestFirstWithoutItsQueryString(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := newInFlight()
		release := make(chan struct{})
		handler := requests.track(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-release
		}))
		serve := func(method, target string) {
			go handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, target, nil))
		}
		start := time.Now()

		serve(http.MethodGet, "/older?search=private-text")
		synctest.Sleep(time.Second)
		serve(http.MethodPost, "/newer")
		synctest.Wait()

		got := requests.snapshot()
		want := []runningRequest{
			{method: http.MethodGet, path: "/older", started: start},
			{method: http.MethodPost, path: "/newer", started: start.Add(time.Second)},
		}
		if len(got) != len(want) {
			t.Fatalf("snapshot() = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("snapshot()[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}

		close(release)
	})
}

func TestWaitReturnsWhenRequestsEndOrTheTimeoutFires(t *testing.T) {
	const timeout = 3 * time.Second

	tests := []struct {
		name        string
		running     bool
		finishAfter time.Duration
		want        time.Duration
	}{
		{name: "nothing running returns at once", want: 0},
		{name: "the last request ending returns at once", running: true, finishAfter: time.Second, want: time.Second},
		{name: "a request that never ends is abandoned at the timeout", running: true, finishAfter: time.Minute, want: timeout},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				requests := newInFlight()
				if tt.running {
					req := &runningRequest{path: "/items"}
					requests.add(req)
					finishing := time.AfterFunc(tt.finishAfter, func() { requests.remove(req) })
					defer finishing.Stop()
				}
				start := time.Now()

				requests.wait(time.After(timeout))

				if got := time.Since(start); got != tt.want {
					t.Errorf("wait took %v, want %v", got, tt.want)
				}
			})
		})
	}
}

func TestWaitAlsoWaitsForARequestThatStartsDuringIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := newInFlight()
		first := &runningRequest{path: "/first"}
		second := &runningRequest{path: "/second"}
		requests.add(first)
		time.AfterFunc(time.Second, func() {
			requests.add(second)
			requests.remove(first)
		})
		time.AfterFunc(2*time.Second, func() { requests.remove(second) })
		start := time.Now()

		requests.wait(time.After(time.Minute))

		if got, want := time.Since(start), 2*time.Second; got != want {
			t.Errorf("wait took %v, want %v", got, want)
		}
	})
}
