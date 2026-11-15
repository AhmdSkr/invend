package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestLogUserNamesTheUserByIDOnly(t *testing.T) {
	tests := []struct {
		name   string
		userID int64
		want   bool
	}{
		{name: "a signed-in request", userID: 42, want: true},
		{name: "a request with no user", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			handler := logRequests(slog.New(slog.NewJSONHandler(&out, nil)))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.userID != 0 {
					LogUser(r.Context(), tt.userID)
				}
			}))
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/account", nil))

			var line map[string]any
			if err := json.Unmarshal(out.Bytes(), &line); err != nil {
				t.Fatalf("log line %q is not JSON: %v", out.String(), err)
			}
			got, ok := line["user_id"]
			if ok != tt.want {
				t.Fatalf("user_id present = %v, want %v, in %q", ok, tt.want, out.String())
			}
			if ok && got != float64(tt.userID) {
				t.Errorf("user_id = %v, want %d", got, tt.userID)
			}
		})
	}
}

func TestLogUserOutsideARequestDoesNothing(t *testing.T) {
	LogUser(t.Context(), 1) // must not panic
}

func TestLogTokenNamesTheTokenByIDOnly(t *testing.T) {
	tests := []struct {
		name    string
		tokenID int64
		want    bool
	}{
		{name: "a request with a token", tokenID: 7, want: true},
		{name: "a request with no token", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			handler := logRequests(slog.New(slog.NewJSONHandler(&out, nil)))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.tokenID != 0 {
					LogToken(r.Context(), tt.tokenID)
				}
			}))
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))

			var line map[string]any
			if err := json.Unmarshal(out.Bytes(), &line); err != nil {
				t.Fatalf("log line %q is not JSON: %v", out.String(), err)
			}
			got, ok := line["token_id"]
			if ok != tt.want {
				t.Fatalf("token_id present = %v, want %v, in %q", ok, tt.want, out.String())
			}
			if ok && got != float64(tt.tokenID) {
				t.Errorf("token_id = %v, want %d", got, tt.tokenID)
			}
		})
	}
}

func TestLogTokenOutsideARequestDoesNothing(t *testing.T) {
	LogToken(t.Context(), 1) // must not panic
}

func TestLogRequestsRecordsWhatTheClientReceived(t *testing.T) {
	const took = 250 * time.Millisecond

	tests := []struct {
		name       string
		method     string
		target     string
		handler    http.HandlerFunc
		wantStatus int
		wantSize   int
	}{
		{
			name:       "a handler that only writes a body is a 200",
			method:     http.MethodGet,
			target:     "/items",
			handler:    func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "hello") },
			wantStatus: http.StatusOK,
			wantSize:   5,
		},
		{
			name:       "a handler that writes nothing is a 200 of size zero",
			method:     http.MethodGet,
			target:     "/empty",
			handler:    func(w http.ResponseWriter, r *http.Request) {},
			wantStatus: http.StatusOK,
			wantSize:   0,
		},
		{
			name:   "a rejected request is logged with its status",
			method: http.MethodPost,
			target: "/items",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "nope", http.StatusForbidden)
			},
			wantStatus: http.StatusForbidden,
			wantSize:   len("nope\n"),
		},
		{
			name:   "a second status is ignored because the client never sees it",
			method: http.MethodGet,
			target: "/twice",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusTeapot)
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantStatus: http.StatusTeapot,
			wantSize:   0,
		},
		{
			name:   "a status set after the body is ignored because the 200 already went out",
			method: http.MethodGet,
			target: "/late",
			handler: func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, "hi")
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantStatus: http.StatusOK,
			wantSize:   2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&out, nil))

			// The bubble's clock moves only for the sleep, so the request
			// takes exactly that long.
			synctest.Test(t, func(t *testing.T) {
				handler := logRequests(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					time.Sleep(took)
					tt.handler(w, r)
				}))
				handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(tt.method, tt.target, nil))
			})

			var line struct {
				Method   string `json:"method"`
				Path     string `json:"path"`
				Status   int    `json:"status"`
				Size     int    `json:"size"`
				Duration int64  `json:"duration"`
			}
			if err := json.Unmarshal(out.Bytes(), &line); err != nil {
				t.Fatalf("log line %q is not JSON: %v", out.String(), err)
			}
			if line.Method != tt.method {
				t.Errorf("method = %q, want %q", line.Method, tt.method)
			}
			if line.Path != tt.target {
				t.Errorf("path = %q, want %q", line.Path, tt.target)
			}
			if line.Status != tt.wantStatus {
				t.Errorf("status = %d, want %d", line.Status, tt.wantStatus)
			}
			if line.Size != tt.wantSize {
				t.Errorf("size = %d, want %d", line.Size, tt.wantSize)
			}
			if got := time.Duration(line.Duration); got != took {
				t.Errorf("duration = %v, want %v", got, took)
			}
		})
	}
}

func TestLogRequestsKeepsQueryStringsOutOfTheLog(t *testing.T) {
	tests := []struct {
		name     string
		target   string
		wantPath string
		secrets  []string
	}{
		{
			name:     "search text",
			target:   "/items?search=private-text",
			wantPath: "/items",
			secrets:  []string{"search", "private-text", "?"},
		},
		{
			name:     "several parameters",
			target:   "/items?a=first-value&b=second-value",
			wantPath: "/items",
			secrets:  []string{"first-value", "second-value", "&"},
		},
		{
			name:     "an unmatched route still drops it",
			target:   "/no/such/page?token=private-text",
			wantPath: "/no/such/page",
			secrets:  []string{"token", "private-text"},
		},
	}

	handlers := []struct {
		name string
		new  func(io.Writer) slog.Handler
	}{
		{"text", func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) }},
		{"json", func(w io.Writer) slog.Handler { return slog.NewJSONHandler(w, nil) }},
	}

	for _, format := range handlers {
		for _, tt := range tests {
			t.Run(format.name+"/"+tt.name, func(t *testing.T) {
				var out bytes.Buffer
				srv := New(http.NotFoundHandler(), slog.New(format.new(&out)))

				srv.http.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, tt.target, nil))

				logged := out.String()
				if !strings.Contains(logged, tt.wantPath) {
					t.Errorf("log %q is missing the path %q", logged, tt.wantPath)
				}
				for _, secret := range tt.secrets {
					if strings.Contains(logged, secret) {
						t.Errorf("log %q contains %q from the query string", logged, secret)
					}
				}
			})
		}
	}
}

func TestLogRequestsCannotBeTrickedIntoForgingALine(t *testing.T) {
	var out bytes.Buffer
	srv := New(http.NotFoundHandler(), slog.New(slog.NewTextHandler(&out, nil)))

	srv.http.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/a%0Alevel=ERROR", nil))

	if lines := strings.Count(strings.TrimSpace(out.String()), "\n") + 1; lines != 1 {
		t.Errorf("one request wrote %d log lines: %q", lines, out.String())
	}
}

// writerFunc lets a test act at the moment a log line is written.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestRequestStaysRunningUntilItsLogLineIsWritten(t *testing.T) {
	var srv *Server
	var during int
	logs := writerFunc(func(p []byte) (int, error) {
		during = srv.requests.count()
		return len(p), nil
	})
	srv = New(http.NotFoundHandler(), slog.New(slog.NewJSONHandler(logs, nil)))

	srv.http.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/items", nil))

	if during != 1 {
		t.Errorf("count while the line was written = %d, want 1", during)
	}
}

func TestStatusRecorderLetsResponseControllerReachTheRealWriter(t *testing.T) {
	recorder := httptest.NewRecorder()
	handler := logRequests(discardLogger())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("Flush() = %v, want nil", err)
		}
	}))

	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/items", nil))

	if !recorder.Flushed {
		t.Error("the flush never reached the real writer")
	}
}

func TestLogPathReplacesThePathLogged(t *testing.T) {
	var out bytes.Buffer
	handler := logRequests(slog.New(slog.NewJSONHandler(&out, nil)))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		LogPath(r.Context(), "/api/v1/int_0f0f...")
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/int_0f0f0f0f0f", nil))

	var line map[string]any
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatalf("log line %q is not JSON: %v", out.String(), err)
	}
	if got := line["path"]; got != "/api/v1/int_0f0f..." {
		t.Errorf("path = %v, want the one LogPath gave", got)
	}
}

func TestLogPathOutsideARequestDoesNothing(t *testing.T) {
	LogPath(t.Context(), "/") // must not panic
}
