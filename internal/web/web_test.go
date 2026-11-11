package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/server"
)

func healthy(context.Context) error { return nil }

var discard = slog.New(slog.DiscardHandler)

func TestHealthAnswers(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		wantStatus int
		wantBody   string
	}{
		{name: "GET says ok", method: http.MethodGet, wantStatus: http.StatusOK, wantBody: "ok"},
		{name: "HEAD succeeds with no body", method: http.MethodHead, wantStatus: http.StatusOK},
		{name: "POST is refused", method: http.MethodPost, wantStatus: http.StatusMethodNotAllowed, wantBody: "Method Not Allowed\n"},
	}

	ts := httptest.NewServer(Routes(healthy, discard))
	defer ts.Close()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tt.method, ts.URL+"/health", nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}

			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if string(body) != tt.wantBody {
				t.Errorf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}
}

func TestHealthDoesNotRevealTheVersion(t *testing.T) {
	ts := httptest.NewServer(Routes(healthy, discard))
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/health")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	versions := []string{runtime.Version()}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		versions = append(versions, info.Main.Version)
	}

	var seen strings.Builder
	seen.Write(body)
	for name, values := range resp.Header {
		seen.WriteString(name + ": " + strings.Join(values, ",") + "\n")
	}
	for _, version := range versions {
		if strings.Contains(seen.String(), version) {
			t.Errorf("response %q reveals version %q", seen.String(), version)
		}
	}
	if resp.Header.Get("Server") != "" {
		t.Errorf("Server header = %q, want none", resp.Header.Get("Server"))
	}
}

func TestOnlyRequestsOutsideHealthReachTheLog(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		target     string
		wantLogged bool
	}{
		{name: "a health check", method: http.MethodGet, target: "/health"},
		{name: "a health check with a query", method: http.MethodGet, target: "/health?probe=1"},
		{name: "a HEAD probe", method: http.MethodHead, target: "/health"},
		{name: "a refused method on health", method: http.MethodPost, target: "/health", wantLogged: true},
		{name: "a path that only starts the same", method: http.MethodGet, target: "/healthy", wantLogged: true},
		{name: "a path below health", method: http.MethodGet, target: "/health/deep", wantLogged: true},
		{name: "any other request", method: http.MethodGet, target: "/items", wantLogged: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			url := "http://" + listener.Addr().String() + tt.target
			var out bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&out, nil))
			signals := make(chan os.Signal, 1)
			stopped := make(chan error, 1)
			go func() {
				_, err := server.New(Routes(healthy, logger), logger).Run(listener, signals)
				stopped <- err
			}()

			req, err := http.NewRequestWithContext(t.Context(), tt.method, url, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			resp.Body.Close()
			signals <- os.Interrupt
			if err := <-stopped; err != nil {
				t.Fatalf("Run() = %v, want nil", err)
			}

			if got := strings.Contains(out.String(), "msg=request"); got != tt.wantLogged {
				t.Errorf("logged = %v, want %v, in %q", got, tt.wantLogged, out.String())
			}
		})
	}
}

func TestHealthReportsAFailedCheckWithoutTheCause(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, nil))
	broken := func(context.Context) error { return errors.New("disk on fire") }
	signals := make(chan os.Signal, 1)
	stopped := make(chan error, 1)
	go func() {
		_, err := server.New(Routes(broken, logger), logger).Run(listener, signals)
		stopped <- err
	}()

	resp, err := http.Get("http://" + listener.Addr().String() + "/health")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	signals <- os.Interrupt
	if err := <-stopped; err != nil {
		t.Fatalf("Run() = %v, want nil", err)
	}

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
	}
	if string(body) != "unavailable" {
		t.Errorf("body = %q, want %q", body, "unavailable")
	}
	logs := out.String()
	for _, want := range []string{`level=ERROR msg="health check failed" error="disk on fire"`, "msg=request", "status=503"} {
		if !strings.Contains(logs, want) {
			t.Errorf("log %q is missing %q", logs, want)
		}
	}
}

func TestHealthGivesTheCheckADeadline(t *testing.T) {
	var deadline time.Time
	var ok bool
	check := func(ctx context.Context) error {
		deadline, ok = ctx.Deadline()
		return nil
	}
	rec := httptest.NewRecorder()

	Routes(check, discard).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))

	if !ok {
		t.Fatal("the check ran without a deadline")
	}
	if left := time.Until(deadline); left > healthCheckTimeout {
		t.Errorf("the check had %v left, want at most %v", left, healthCheckTimeout)
	}
}
