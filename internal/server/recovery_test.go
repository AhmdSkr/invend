package server

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const (
	panicLine   = "handler panicked"
	requestLine = "request"
)

// serveCatchingPanic runs a request through handler and returns whatever
// escaped it as a panic.
func serveCatchingPanic(handler http.Handler, w http.ResponseWriter, target string) (escaped any) {
	defer func() { escaped = recover() }()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	return nil
}

func TestRecoverPanicsAnswersAPanicWithALogged500(t *testing.T) {
	tests := []struct {
		name      string
		value     any
		wantPanic string
	}{
		{name: "a string", value: "boom", wantPanic: "boom"},
		{name: "an error", value: errors.New("database password rejected"), wantPanic: "database password rejected"},
		{name: "a value with no exported fields", value: struct{ code int }{7}, wantPanic: "{7}"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			srv := New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Length", "5000")
				panic(tt.value)
			}), slog.New(slog.NewJSONHandler(&out, nil)))
			recorder := httptest.NewRecorder()

			if escaped := serveCatchingPanic(srv.http.Handler, recorder, "/items?search=private-text"); escaped != nil {
				t.Fatalf("panic escaped: %v", escaped)
			}

			if recorder.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want %d", recorder.Code, http.StatusInternalServerError)
			}
			if got, want := recorder.Body.String(), "Internal Server Error\n"; got != want {
				t.Errorf("body = %q, want %q and no trace of the panic", got, want)
			}
			if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
				t.Errorf("Content-Type = %q, want the handler's replaced", got)
			}
			if got := recorder.Header().Get("Content-Length"); got != "" {
				t.Errorf("Content-Length = %q, want the handler's dropped", got)
			}

			panics := logged(t, &out, panicLine)
			if len(panics) != 1 {
				t.Fatalf("panic lines = %v, want one in %q", panics, out.String())
			}
			line := panics[0]
			if line["level"] != "ERROR" {
				t.Errorf("level = %v, want ERROR", line["level"])
			}
			if line["method"] != http.MethodGet {
				t.Errorf("method = %v, want GET", line["method"])
			}
			if line["path"] != "/items" {
				t.Errorf("path = %v, want /items", line["path"])
			}
			if line["panic"] != tt.wantPanic {
				t.Errorf("panic = %v, want %q", line["panic"], tt.wantPanic)
			}
			if stack, _ := line["stack"].(string); !strings.Contains(stack, "TestRecoverPanicsAnswersAPanicWithALogged500") {
				t.Errorf("stack = %q, want it to reach the panicking handler", stack)
			}
			if strings.Contains(out.String(), "private-text") {
				t.Errorf("log %q contains the query string", out.String())
			}

			requests := logged(t, &out, requestLine)
			if len(requests) != 1 {
				t.Fatalf("request lines = %v, want one", requests)
			}
			if got, want := requests[0]["status"], float64(http.StatusInternalServerError); got != want {
				t.Errorf("logged status = %v, want %v", got, want)
			}
		})
	}
}

func TestPanickedRequestLeavesTheRegistry(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name:    "a panic answered with a 500",
			handler: func(http.ResponseWriter, *http.Request) { panic("boom") },
		},
		{
			name:    "a deliberate abort",
			handler: func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		},
		{
			name: "a panic after the response started",
			handler: func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, "partial")
				panic("boom")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var srv *Server
			var during int
			srv = New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				during = srv.requests.count()
				tt.handler(w, r)
			}), discardLogger())

			serveCatchingPanic(srv.http.Handler, httptest.NewRecorder(), "/items")

			if during != 1 {
				t.Errorf("count during the request = %d, want 1", during)
			}
			if got := srv.requests.count(); got != 0 {
				t.Errorf("count after the panic = %d, want 0", got)
			}
		})
	}
}

func TestRecoverPanicsPassesADeliberateAbortThroughUnlogged(t *testing.T) {
	var out bytes.Buffer
	srv := New(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}), slog.New(slog.NewJSONHandler(&out, nil)))
	recorder := httptest.NewRecorder()

	escaped := serveCatchingPanic(srv.http.Handler, recorder, "/items")

	if escaped != http.ErrAbortHandler {
		t.Errorf("escaped panic = %v, want http.ErrAbortHandler", escaped)
	}
	if out.Len() != 0 {
		t.Errorf("log = %q, want nothing", out.String())
	}
	if recorder.Body.Len() != 0 {
		t.Errorf("body = %q, want nothing", recorder.Body.String())
	}
}

// statusCounter counts the statuses that reach the writer, which a recorder
// can't show: it keeps the first and ignores the rest without a trace.
type statusCounter struct {
	*httptest.ResponseRecorder
	statuses int
}

func (w *statusCounter) WriteHeader(status int) {
	w.statuses++
	w.ResponseRecorder.WriteHeader(status)
}

func TestRecoverPanicsAbortsAResponseThatAlreadyStarted(t *testing.T) {
	tests := []struct {
		name         string
		start        func(t *testing.T, w http.ResponseWriter)
		wantStatus   int
		wantBody     string
		wantStatuses int
	}{
		{
			name:       "a body was written",
			start:      func(t *testing.T, w http.ResponseWriter) { io.WriteString(w, "partial") },
			wantStatus: http.StatusOK,
			wantBody:   "partial",
		},
		{
			name:         "a status was sent",
			start:        func(t *testing.T, w http.ResponseWriter) { w.WriteHeader(http.StatusAccepted) },
			wantStatus:   http.StatusAccepted,
			wantStatuses: 1,
		},
		{
			name: "the headers were flushed",
			start: func(t *testing.T, w http.ResponseWriter) {
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Errorf("Flush() = %v, want nil", err)
				}
			},
			wantStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			srv := New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tt.start(t, w)
				panic("boom")
			}), slog.New(slog.NewJSONHandler(&out, nil)))
			writer := &statusCounter{ResponseRecorder: httptest.NewRecorder()}

			escaped := serveCatchingPanic(srv.http.Handler, writer, "/items")

			if escaped != http.ErrAbortHandler {
				t.Errorf("escaped panic = %v, want http.ErrAbortHandler", escaped)
			}
			if writer.statuses != tt.wantStatuses {
				t.Errorf("statuses written = %d, want %d", writer.statuses, tt.wantStatuses)
			}
			if writer.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", writer.Code, tt.wantStatus)
			}
			if got := writer.Body.String(); got != tt.wantBody {
				t.Errorf("body = %q, want %q", got, tt.wantBody)
			}
			if lines := logged(t, &out, panicLine); len(lines) != 1 {
				t.Errorf("panic lines = %v, want one", lines)
			}
			if lines := logged(t, &out, requestLine); len(lines) != 0 {
				t.Errorf("request lines = %v, want none for a response that never finished", lines)
			}
		})
	}
}

func TestClientSeesAResponseAbortedByAPanicAsFailed(t *testing.T) {
	tests := []struct {
		name  string
		flush bool
	}{
		{name: "a partial body still in the server's buffer"},
		{name: "a partial body already on the wire", flush: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startFakeNetServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					io.WriteString(w, "partial")
					if tt.flush {
						if err := http.NewResponseController(w).Flush(); err != nil {
							t.Errorf("Flush() = %v, want nil", err)
						}
					}
					panic("boom")
				}))

				reply := s.send(t, http.MethodGet, "/items")

				if err := <-reply; err == nil {
					t.Error("the client read the response as complete, want an error")
				}
				if got := <-s.stop(); got.err != nil {
					t.Errorf("Run() = %v, want nil", got.err)
				}
			})
		})
	}
}

// deadlineWriter is a writer with a capability only Unwrap can reach.
type deadlineWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *deadlineWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func TestStartWatcherLetsResponseControllerReachTheRealWriter(t *testing.T) {
	deadline := time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC)
	writer := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	handler := recoverPanics(discardLogger())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		controller := http.NewResponseController(w)
		if err := controller.SetWriteDeadline(deadline); err != nil {
			t.Errorf("SetWriteDeadline() = %v, want nil", err)
		}
		if err := controller.Flush(); err != nil {
			t.Errorf("Flush() = %v, want nil", err)
		}
	}))

	handler.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/items", nil))

	if !writer.deadline.Equal(deadline) {
		t.Errorf("deadline = %v, want %v", writer.deadline, deadline)
	}
	if !writer.Flushed {
		t.Error("the flush never reached the real writer")
	}
}
