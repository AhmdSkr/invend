package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// stopLimit bounds waits that should end at once, so a hang fails the test
// with a message instead of running until the global test timeout.
const stopLimit = 15 * time.Second

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestNewSetsTimeoutsSoSlowClientsCannotHoldConnections(t *testing.T) {
	srv := New(http.NotFoundHandler(), discardLogger()).http

	tests := []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{name: "header", got: srv.ReadHeaderTimeout, want: 5 * time.Second},
		{name: "read", got: srv.ReadTimeout, want: 30 * time.Second},
		{name: "write", got: srv.WriteTimeout, want: 30 * time.Second},
		{name: "idle", got: srv.IdleTimeout, want: 60 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("timeout = %v, want %v", tt.got, tt.want)
			}
		})
	}
}

func TestNewSendsTheServersOwnErrorsToTheLogger(t *testing.T) {
	var out bytes.Buffer
	srv := New(http.NotFoundHandler(), slog.New(slog.NewTextHandler(&out, nil)))

	srv.http.ErrorLog.Print("tls handshake failed")

	if !strings.Contains(out.String(), "tls handshake failed") {
		t.Errorf("log %q is missing the server's error", out.String())
	}
}

func TestRunStopsCleanly(t *testing.T) {
	tests := []struct {
		name          string
		requestInside bool
	}{
		{name: "an idle server stops at once", requestInside: false},
		{name: "a running request finishes before the server stops", requestInside: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			started := make(chan struct{})
			release := make(chan struct{})
			stopping := make(chan struct{})
			requestErrs := make(chan error, 1)

			srv := New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				<-release
				requestErrs <- r.Context().Err()
				io.WriteString(w, "finished")
			}), discardLogger())
			srv.http.RegisterOnShutdown(func() { close(stopping) })

			listener := listen(t)
			addr := listener.Addr().String()
			signals := make(chan os.Signal, 2)
			type result struct {
				stopped Stopped
				err     error
			}
			done := make(chan result, 1)
			go func() {
				stopped, err := srv.Run(listener, signals)
				done <- result{stopped, err}
			}()

			type reply struct {
				body string
				err  error
			}
			replies := make(chan reply, 1)
			if tt.requestInside {
				go func() {
					resp, err := http.Get("http://" + addr)
					if err != nil {
						replies <- reply{err: err}
						return
					}
					defer resp.Body.Close()
					body, err := io.ReadAll(resp.Body)
					replies <- reply{body: string(body), err: err}
				}()
				receive(t, started)
			}

			signals <- os.Interrupt
			receive(t, stopping)
			close(release)

			if tt.requestInside {
				if err := receive(t, requestErrs); err != nil {
					t.Errorf("the stop signal reached the running request's context: %v", err)
				}
				got := receive(t, replies)
				if got.err != nil {
					t.Fatalf("running request was cut off: %v", got.err)
				}
				if got.body != "finished" {
					t.Errorf("body = %q, want %q", got.body, "finished")
				}
			}
			got := receive(t, done)
			if got.err != nil {
				t.Fatalf("Run() = %v, want nil after a clean stop", got.err)
			}
			if got.stopped.Forced {
				t.Error("Run() reports a forced stop, want a clean one")
			}
			if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
				conn.Close()
				t.Errorf("port %s still accepts connections after the stop", addr)
			}
		})
	}
}

func TestRunNamesTheListenerAndTheSignalThatStoppedIt(t *testing.T) {
	tests := []struct {
		name   string
		signal os.Signal
		want   string
	}{
		{name: "Ctrl+C", signal: os.Interrupt, want: "interrupt signal received"},
		{name: "a service manager", signal: syscall.SIGTERM, want: "terminated signal received"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			srv := New(http.NotFoundHandler(), slog.New(slog.NewJSONHandler(&out, nil)))
			listener := listen(t)
			addr := listener.Addr().String()
			signals := make(chan os.Signal, 2)
			signals <- tt.signal

			if _, err := srv.Run(listener, signals); err != nil {
				t.Fatalf("Run() = %v, want nil", err)
			}

			listening := logged(t, &out, "listening")
			if len(listening) != 1 {
				t.Fatalf("log %q has %d listening lines, want 1", out.String(), len(listening))
			}
			if got := listening[0]["addr"]; got != addr {
				t.Errorf("addr = %v, want %q", got, addr)
			}
			lines := logged(t, &out, "shutdown started")
			if len(lines) != 1 {
				t.Fatalf("log %q has %d shutdown started lines, want 1", out.String(), len(lines))
			}
			if got := lines[0]["signal"]; got != tt.want {
				t.Errorf("signal = %v, want %q", got, tt.want)
			}
		})
	}
}

func TestRunReportsAListenerThatFails(t *testing.T) {
	listener := listen(t)
	if err := listener.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	_, err := New(http.NotFoundHandler(), discardLogger()).Run(listener, nil)

	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Run() = %v, want the listener's error", err)
	}
}

// listen binds a port the system picks.
func listen(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return listener
}

// lockedBuffer is a log buffer that a test can read while the server may still
// write to it. A settled bubble only means nothing is writing right now: it
// doesn't order a read against a write that a timer triggers later, and the
// race detector rightly reports that pair on a plain buffer.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// pipeListener hands out in-memory connections, so a test can call Run inside a
// synctest bubble, where real sockets would stop the clock advancing. The
// shutdown stages then run at their real lengths in no real time.
type pipeListener struct {
	conns     chan net.Conn
	closed    chan struct{}
	closeOnce sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr {
	return &net.UnixAddr{Name: "in-memory", Net: "unix"}
}

func (l *pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// fakeNetServer is a server inside Run on the in-memory network. Sending on
// signals is how a test delivers one.
type fakeNetServer struct {
	signals chan os.Signal
	ran     chan runResult
	client  *http.Client
	logs    *lockedBuffer
}

// runResult is what Run returned.
type runResult struct {
	stopped Stopped
	err     error
}

// startFakeNetServer must be called inside a bubble.
func startFakeNetServer(t *testing.T, routes http.Handler) *fakeNetServer {
	t.Helper()
	listener := newPipeListener()
	s := &fakeNetServer{
		signals: make(chan os.Signal, 2),
		ran:     make(chan runResult, 1),
		client:  &http.Client{Transport: &http.Transport{DialContext: listener.dial}},
		logs:    &lockedBuffer{},
	}
	t.Cleanup(s.client.CloseIdleConnections)
	srv := New(routes, slog.New(slog.NewJSONHandler(s.logs, nil)))
	go func() {
		stopped, err := srv.Run(listener, s.signals)
		s.ran <- runResult{stopped, err}
	}()
	synctest.Wait()
	return s
}

// send starts a request and waits until its handler has started. The channel
// carries what the client finally got.
func (s *fakeNetServer) send(t *testing.T, method, target string) <-chan error {
	t.Helper()
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader("payload")
	}
	req, err := http.NewRequestWithContext(t.Context(), method, "http://invend.test"+target, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	replies := make(chan error, 1)
	go func() {
		resp, err := s.client.Do(req)
		if err != nil {
			replies <- err
			return
		}
		defer resp.Body.Close()
		_, err = io.Copy(io.Discard, resp.Body)
		replies <- err
	}()
	synctest.Wait()
	return replies
}

// stopResult is what Run returned and how long after the first signal.
type stopResult struct {
	runResult
	took time.Duration
}

// stop delivers the first signal and returns at once.
func (s *fakeNetServer) stop() <-chan stopResult {
	start := time.Now()
	s.signals <- os.Interrupt
	done := make(chan stopResult, 1)
	go func() {
		ran := <-s.ran
		done <- stopResult{ran, time.Since(start)}
	}()
	synctest.Wait()
	return done
}

// lines returns the log lines with the given message, once every goroutine in
// the bubble has settled, so everything already due has been logged.
func (s *fakeNetServer) lines(t *testing.T, msg string) []map[string]any {
	t.Helper()
	synctest.Wait()
	return logged(t, s.logs, msg)
}

// logged returns the JSON log lines with the given message.
func logged(t *testing.T, logs fmt.Stringer, msg string) []map[string]any {
	t.Helper()
	var matching []map[string]any
	for line := range strings.Lines(logs.String()) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		if entry["msg"] == msg {
			matching = append(matching, entry)
		}
	}
	return matching
}

// assertRunningLine checks a line that names a request. JSON logs a duration
// as a number of nanoseconds.
func assertRunningLine(t *testing.T, line map[string]any, method, path string, running time.Duration) {
	t.Helper()
	if line["method"] != method {
		t.Errorf("method = %v, want %q", line["method"], method)
	}
	if line["path"] != path {
		t.Errorf("path = %v, want %q", line["path"], path)
	}
	if got, _ := line["running"].(float64); time.Duration(got) != running {
		t.Errorf("running = %v, want %v", time.Duration(got), running)
	}
}

// blocksUntil is a handler that finishes on release and pays no attention to
// its context.
func blocksUntil(release <-chan struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		io.WriteString(w, "finished")
	})
}

// blocksUntilCancelled is a handler that only stops when its context does.
func blocksUntilCancelled(cancelled chan<- struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		close(cancelled)
	})
}

func TestRunExitsAsSoonAsRequestsFinish(t *testing.T) {
	const finishAfter = 3 * time.Second
	// Shutdown checks its connections on a backoff of up to about half a
	// second, so "at once" has that much slack.
	const pollSlack = time.Second

	tests := []struct {
		name          string
		requestInside bool
		wantMax       time.Duration
	}{
		{name: "an idle server exits at once", wantMax: pollSlack},
		{name: "a running request is waited for and no longer", requestInside: true, wantMax: finishAfter + pollSlack},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				s := startFakeNetServer(t, blocksUntil(release))
				var reply <-chan error
				if tt.requestInside {
					reply = s.send(t, http.MethodGet, "/items")
				}

				done := s.stop()
				if tt.requestInside {
					synctest.Sleep(finishAfter)
					close(release)
					if err := <-reply; err != nil {
						t.Errorf("running request was cut off: %v", err)
					}
				}
				got := <-done

				if got.err != nil {
					t.Fatalf("Run() = %v, want nil", got.err)
				}
				if got.stopped.Forced {
					t.Error("shutdown reports a forced stop, want a clean one")
				}
				if got.took > tt.wantMax {
					t.Errorf("shutdown took %v, want at most %v", got.took, tt.wantMax)
				}
				if lines := s.lines(t, "shutdown is taking longer than usual"); len(lines) != 0 {
					t.Errorf("a quick stop logged a warning: %v", lines)
				}
			})
		})
	}
}

func TestRunCountsTheRequestsInFlightWhenShutdownStarts(t *testing.T) {
	tests := []struct {
		name     string
		requests int
	}{
		{name: "none", requests: 0},
		{name: "several", requests: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				s := startFakeNetServer(t, blocksUntil(release))
				for range tt.requests {
					s.send(t, http.MethodGet, "/items")
				}

				done := s.stop()

				lines := s.lines(t, "shutdown started")
				if len(lines) != 1 {
					t.Fatalf("got %d shutdown started lines, want 1", len(lines))
				}
				if got := lines[0]["in_flight"]; got != float64(tt.requests) {
					t.Errorf("in_flight = %v, want %d", got, tt.requests)
				}

				close(release)
				<-done
			})
		})
	}
}

func TestRunNamesStuckRequestsAtTheFirstStage(t *testing.T) {
	const warning = "shutdown is taking longer than usual"
	const stuck = "request still running"

	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		s := startFakeNetServer(t, blocksUntil(release))
		s.send(t, http.MethodGet, "/items/5?search=private-text")
		synctest.Sleep(2 * time.Second)
		s.send(t, http.MethodPost, "/orders?token=private-text")
		synctest.Sleep(time.Second)

		done := s.stop()

		synctest.Sleep(shutdownWarnAfter - time.Nanosecond)
		if lines := s.lines(t, warning); len(lines) != 0 {
			t.Fatalf("warned before the first stage: %v", lines)
		}

		synctest.Sleep(time.Nanosecond)
		warnings := s.lines(t, warning)
		if len(warnings) != 1 {
			t.Fatalf("got %d warnings, want 1", len(warnings))
		}
		if got := warnings[0]["in_flight"]; got != float64(2) {
			t.Errorf("in_flight = %v, want 2", got)
		}
		lines := s.lines(t, stuck)
		if len(lines) != 2 {
			t.Fatalf("got %d stuck lines, want 2", len(lines))
		}
		assertRunningLine(t, lines[0], http.MethodGet, "/items/5", 13*time.Second)
		assertRunningLine(t, lines[1], http.MethodPost, "/orders", 11*time.Second)

		// A warning is only that: the requests can still finish cleanly.
		close(release)
		got := <-done
		if got.err != nil || got.stopped.Forced {
			t.Errorf("Run() = %+v, want a clean stop", got)
		}

		synctest.Wait()
		for _, secret := range []string{"private-text", "search", "token", "?"} {
			if strings.Contains(s.logs.String(), secret) {
				t.Errorf("log %q contains %q from a query string", s.logs.String(), secret)
			}
		}
	})
}

func TestRunForcesAtTheSecondStage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cancelled := make(chan struct{})
		s := startFakeNetServer(t, blocksUntilCancelled(cancelled))
		// A POST whose body the handler hasn't read, because net/http isn't
		// then watching the connection: closing it does not cancel the
		// request, so only the server's own cancellation can.
		reply := s.send(t, http.MethodPost, "/items?search=private-text")
		signalled := time.Now()

		done := s.stop()

		synctest.Sleep(shutdownForceAfter - time.Nanosecond)
		select {
		case <-cancelled:
			t.Fatal("the handler's context was cancelled before the second stage")
		default:
		}

		synctest.Sleep(time.Nanosecond)
		select {
		case <-cancelled:
		default:
			t.Fatal("the handler's context is still live at the second stage")
		}

		got := <-done
		if got.err != nil {
			t.Fatalf("Run() = %v, want nil", got.err)
		}
		if !got.stopped.Forced {
			t.Error("shutdown reports a clean stop, want a forced one")
		}
		if got.took != shutdownForceAfter {
			t.Errorf("shutdown took %v, want %v because the handler returned at once", got.took, shutdownForceAfter)
		}
		if !got.stopped.Began.Equal(signalled) {
			t.Errorf("Began = %v, want the first signal at %v", got.stopped.Began, signalled)
		}
		if err := <-reply; err == nil {
			t.Error("the client got a whole response from a request that was cut off")
		}

		forcing := s.lines(t, "forcing shutdown")
		if len(forcing) != 1 {
			t.Fatalf("got %d forcing lines, want 1", len(forcing))
		}
		if forcing[0]["reason"] != "timeout" || forcing[0]["cut_off"] != float64(1) {
			t.Errorf("forcing line = %v, want reason timeout and cut_off 1", forcing[0])
		}
		cutOff := s.lines(t, "request cut off")
		if len(cutOff) != 1 {
			t.Fatalf("got %d cut off lines, want 1", len(cutOff))
		}
		assertRunningLine(t, cutOff[0], http.MethodPost, "/items", shutdownForceAfter)
	})
}

func TestRunDoesNotWaitPastTheLimitForAHandlerThatIgnoresCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		s := startFakeNetServer(t, blocksUntil(release))
		s.send(t, http.MethodGet, "/items")

		got := <-s.stop()

		if !got.stopped.Forced {
			t.Error("shutdown reports a clean stop, want a forced one")
		}
		if want := shutdownForceAfter + handlerExitWait; got.took != want {
			t.Errorf("shutdown took %v, want %v", got.took, want)
		}
	})
}

func TestSecondSignalForcesWithoutWaitingForTheStages(t *testing.T) {
	const signalledAfter = time.Second

	tests := []struct {
		name     string
		handler  func(release, cancelled chan struct{}) http.Handler
		wantTook time.Duration
	}{
		{
			name:     "a handler that obeys cancellation ends the stop at once",
			handler:  func(_, cancelled chan struct{}) http.Handler { return blocksUntilCancelled(cancelled) },
			wantTook: signalledAfter,
		},
		{
			name:     "a handler that ignores cancellation is given the short wait only",
			handler:  func(release, _ chan struct{}) http.Handler { return blocksUntil(release) },
			wantTook: signalledAfter + handlerExitWait,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer close(release)
				s := startFakeNetServer(t, tt.handler(release, make(chan struct{})))
				s.send(t, http.MethodGet, "/items")

				done := s.stop()
				synctest.Sleep(signalledAfter)
				s.signals <- os.Interrupt
				got := <-done

				if got.err != nil {
					t.Fatalf("Run() = %v, want nil", got.err)
				}
				if !got.stopped.Forced {
					t.Error("shutdown reports a clean stop, want a forced one")
				}
				if got.took != tt.wantTook {
					t.Errorf("shutdown took %v, want %v", got.took, tt.wantTook)
				}
				forcing := s.lines(t, "forcing shutdown")
				if len(forcing) != 1 {
					t.Fatalf("got %d forcing lines, want 1", len(forcing))
				}
				if forcing[0]["reason"] != "second signal" || forcing[0]["cut_off"] != float64(1) {
					t.Errorf("forcing line = %v, want reason second signal and cut_off 1", forcing[0])
				}
			})
		})
	}
}

// receive waits for a value, failing the test if none arrives in time.
func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(stopLimit):
		t.Fatal("timed out waiting")
		panic("unreachable")
	}
}
