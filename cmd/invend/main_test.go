package main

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
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AhmdSkr/invend/internal/config"
	"github.com/AhmdSkr/invend/internal/server"
)

// stopLimit bounds waits that should end quickly, so a hang fails the test with
// a message instead of running until the global test timeout.
const stopLimit = 15 * time.Second

// smokeLimit is how long the real binary may run in a test. Anything left then
// is killed, so a hung test can't leave a server behind when the test timeout
// ends the process before any cleanup can run.
const smokeLimit = time.Minute

// bootAttempts is how many free ports the smoke test tries.
const bootAttempts = 5

func env(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

// TestRealBinaryServesHealthAndStops boots what releases ship rather than calling
// run, so the build flags, the signal wiring in main and the exit code are all
// covered.
func TestRealBinaryServesHealthAndStops(t *testing.T) {
	srv := bootOnFreePort(t, buildRealBinary(t))

	body, err := askHealth(srv.port)
	if err != nil {
		t.Fatalf("/health: %v\n%s", err, srv.logs.String())
	}
	if body != "ok" {
		t.Errorf("/health answered %q, want %q", body, "ok")
	}

	t.Run("SIGTERM stops it cleanly", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("needs a real SIGTERM: Windows can't deliver one, so the clean stop is checked on Linux")
		}
		if err := srv.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("signal: %v", err)
		}
		select {
		case <-srv.exited:
		case <-time.After(stopLimit):
			t.Fatalf("the server ignored SIGTERM\n%s", srv.logs.String())
		}
		if code := srv.cmd.ProcessState.ExitCode(); code != 0 {
			t.Errorf("exit code = %d, want 0\n%s", code, srv.logs.String())
		}
		if logs := srv.logs.String(); !strings.Contains(logs, "outcome=clean") {
			t.Errorf("log %q does not report a clean stop", logs)
		}
	})

	srv.kill()
	if body, err := askHealth(srv.port); err == nil {
		t.Errorf("port %s still answered %q after the stop", srv.port, body)
	}
}

// buildRealBinary builds with the flags releases use. VCS stamping is off because
// the repository may be a read-only mount owned by another user, where git refuses
// to answer and the build would fail for a reason that has nothing to do with it.
func buildRealBinary(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "invend")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", exe, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, output)
	}
	return exe
}

// bootOnFreePort retries because a released port can be taken again before the
// server binds it, and the bind itself is the one test of free that can't go
// stale. INVEND_PORT=0 is not an option: config rejects it.
func bootOnFreePort(t *testing.T, exe string) *realServer {
	t.Helper()
	for range bootAttempts {
		srv := startRealServer(t, exe, freePort(t))
		err := srv.waitUntilListening()
		if err == nil {
			return srv
		}
		if !errors.Is(err, errPortTaken) {
			t.Fatal(err)
		}
		t.Logf("port %s was taken, trying another", srv.port)
	}
	t.Fatalf("no free port in %d attempts", bootAttempts)
	return nil
}

// realServer is the running binary.
type realServer struct {
	cmd    *exec.Cmd
	port   string
	logs   *lockedBuffer
	exited chan struct{}
}

// startRealServer sets every variable the test depends on, so the surrounding
// environment can't change what it reads. The server is gone by the end of the
// test, including before t.TempDir tries to delete the running binary.
func startRealServer(t *testing.T, exe, port string) *realServer {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), smokeLimit)
	t.Cleanup(cancel)
	logs := &lockedBuffer{}
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = append(os.Environ(), "INVEND_HOST=127.0.0.1", "INVEND_PORT="+port, "INVEND_LOG_FORMAT=text")
	cmd.Stdout = logs
	cmd.Stderr = logs
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	srv := &realServer{cmd: cmd, port: port, logs: logs, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(srv.exited)
	}()
	t.Cleanup(srv.kill)
	return srv
}

// kill ends the server if it is still running and waits until it has gone.
func (s *realServer) kill() {
	_ = s.cmd.Process.Kill()
	<-s.exited
}

// errPortTaken means the server could not bind, which is worth another port.
var errPortTaken = errors.New("port taken")

// waitUntilListening returns once the server has logged that it bound the port.
// Waiting on that line, not on /health, means a stranger already on the port
// can't answer in its place.
func (s *realServer) waitUntilListening() error {
	want := "msg=listening addr=127.0.0.1:" + s.port
	deadline := time.After(stopLimit)
	for {
		if strings.Contains(s.logs.String(), want) {
			return nil
		}
		select {
		case <-s.exited:
			if strings.Contains(s.logs.String(), "start server") {
				return errPortTaken
			}
			return fmt.Errorf("the server exited before listening\n%s", s.logs.String())
		case <-deadline:
			return fmt.Errorf("the server never logged that it was listening\n%s", s.logs.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// askHealth skips any configured proxy, which could answer in the server's
// place, and keeps no connection open to outlive the server.
func askHealth(port string) (string, error) {
	client := http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	resp, err := client.Get("http://127.0.0.1:" + port + "/health")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// lockedBuffer collects the server's output while the test reads it.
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

func TestRunExitCodes(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		vars       map[string]string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "version prints the build and succeeds",
			args:       []string{"version"},
			wantCode:   0,
			wantStdout: "invend ",
		},
		{
			name:       "version works even when the settings are bad",
			args:       []string{"version"},
			vars:       map[string]string{"INVEND_PORT": "nope"},
			wantCode:   0,
			wantStdout: "invend ",
		},
		{
			name:       "an unknown command fails and names itself",
			args:       []string{"frobnicate"},
			wantCode:   1,
			wantStderr: "frobnicate",
		},
		{
			name:       "an extra argument fails and names itself",
			args:       []string{"version", "extra"},
			wantCode:   1,
			wantStderr: "extra",
		},
		{
			name:       "serving with a bad setting fails and names the variable",
			vars:       map[string]string{"INVEND_PORT": "nope"},
			wantCode:   1,
			wantStderr: "INVEND_PORT",
		},
		{
			name:       "serving with a bad host fails and names the variable",
			vars:       map[string]string{"INVEND_HOST": "127.0.0.1:8080"},
			wantCode:   1,
			wantStderr: "INVEND_HOST",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(nil, tt.args, env(tt.vars), &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (stderr %q)", code, tt.wantCode, stderr.String())
			}
			if !strings.Contains(stdout.String(), tt.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), tt.wantStdout)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestServeRunsOnTheConfiguredAddressUntilASignalStopsIt(t *testing.T) {
	port := freePort(t)
	vars := env(map[string]string{"INVEND_HOST": "127.0.0.1", "INVEND_PORT": port})
	stop := make(chan os.Signal, 2)
	var stdout, stderr bytes.Buffer
	codes := make(chan int, 1)
	go func() { codes <- run(stop, nil, vars, &stdout, &stderr) }()

	deadline := time.Now().Add(stopLimit)
	for healthcheck(t.Context(), vars, time.Second) != nil {
		if time.Now().After(deadline) {
			t.Fatal("the server never became healthy")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop <- os.Interrupt

	if code := <-codes; code != 0 {
		t.Errorf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	logs := stdout.String()
	for _, want := range []string{"addr=127.0.0.1:" + port, "shutdown complete"} {
		if !strings.Contains(logs, want) {
			t.Errorf("log %q is missing %q", logs, want)
		}
	}
	if strings.Contains(logs, "/health") {
		t.Errorf("log %q mentions the health checks", logs)
	}
}

func TestServeReportsAPortItCannotBind(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer busy.Close()
	var stdout, stderr bytes.Buffer
	vars := map[string]string{"INVEND_PORT": portOf(t, "http://"+busy.Addr().String())}

	code := run(nil, nil, env(vars), &stdout, &stderr)

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stdout.String(), "server failed") {
		t.Errorf("log %q does not report the failure", stdout.String())
	}
	if strings.Contains(stdout.String(), "listening") {
		t.Errorf("log %q claims to be listening on a port it could not bind", stdout.String())
	}
}

func TestReportStopExitsByHowTheShutdownEnded(t *testing.T) {
	const took = 4 * time.Second

	tests := []struct {
		name        string
		forced      bool
		wantCode    int
		wantOutcome string
	}{
		{name: "a clean stop exits 0", forced: false, wantCode: 0, wantOutcome: "clean"},
		{name: "a forced stop exits 1", forced: true, wantCode: 1, wantOutcome: "forced"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&out, nil))
			var code int

			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				time.Sleep(took)
				code = reportStop(logger, server.Stopped{Began: began, Forced: tt.forced})
			})

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			var line struct {
				Msg      string `json:"msg"`
				Duration int64  `json:"duration"`
				Outcome  string `json:"outcome"`
			}
			if err := json.Unmarshal(out.Bytes(), &line); err != nil {
				t.Fatalf("log line %q is not JSON: %v", out.String(), err)
			}
			if line.Msg != "shutdown complete" {
				t.Errorf("msg = %q, want %q", line.Msg, "shutdown complete")
			}
			if got := time.Duration(line.Duration); got != took {
				t.Errorf("duration = %v, want %v", got, took)
			}
			if line.Outcome != tt.wantOutcome {
				t.Errorf("outcome = %q, want %q", line.Outcome, tt.wantOutcome)
			}
		})
	}
}

func TestNewLoggerWritesTheConfiguredFormat(t *testing.T) {
	tests := []struct {
		name     string
		format   string
		wantJSON bool
	}{
		{name: "text is readable key=value lines", format: "text", wantJSON: false},
		{name: "json is one object per line", format: "json", wantJSON: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer

			newLogger(tt.format, &out).Info("hello")

			if got := json.Valid(out.Bytes()); got != tt.wantJSON {
				t.Errorf("json.Valid(%q) = %v, want %v", out.String(), got, tt.wantJSON)
			}
		})
	}
}

func TestVersionLine(t *testing.T) {
	stamped := &debug.BuildInfo{GoVersion: "go1.27.3"}
	stamped.Main.Version = "v1.2.3"

	tests := []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{name: "a stamped build shows its version and Go release", info: stamped, ok: true, want: "invend v1.2.3 go1.27.3"},
		{name: "an unstamped build says devel", info: &debug.BuildInfo{GoVersion: "go1.27.3"}, ok: true, want: "invend (devel) go1.27.3"},
		{name: "a binary without build info says unknown", ok: false, want: "invend unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := versionLine(tt.info, tt.ok); got != tt.want {
				t.Errorf("versionLine() = %q, want %q", got, tt.want)
			}
		})
	}
}

// portOf returns the port part of a test server's URL.
func portOf(t *testing.T, rawURL string) string {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	return parsed.Port()
}

// freePort binds then releases a port, so nothing is listening on it.
func freePort(t *testing.T) string {
	t.Helper()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer closed.Close()
	return portOf(t, "http://"+closed.Addr().String())
}

func TestHealthcheckExitCodes(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		wantCode   int
		wantStderr string
	}{
		{name: "a healthy server exits 0", status: http.StatusOK, wantCode: 0},
		{name: "an unhealthy server exits 1", status: http.StatusServiceUnavailable, wantCode: 1, wantStderr: "503"},
		{name: "a missing route exits 1", status: http.StatusNotFound, wantCode: 1, wantStderr: "404"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/health" {
					t.Errorf("asked for %q, want /health", r.URL.Path)
				}
				w.WriteHeader(tt.status)
			}))
			defer ts.Close()
			var stdout, stderr bytes.Buffer
			vars := map[string]string{"INVEND_PORT": portOf(t, ts.URL)}

			code := run(nil, []string{"healthcheck"}, env(vars), &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (stderr %q)", code, tt.wantCode, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestHealthcheckFailsWhenItGetsNoAnswer(t *testing.T) {
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer hung.Close()
	defer close(release)

	tests := []struct {
		name    string
		port    string
		wantErr string
	}{
		{name: "nothing is listening", port: freePort(t), wantErr: "healthcheck"},
		{name: "the server never answers", port: portOf(t, hung.URL), wantErr: "Timeout"},
		{name: "the port setting is bad", port: "nope", wantErr: "INVEND_PORT"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := healthcheck(t.Context(), env(map[string]string{"INVEND_PORT": tt.port}), 100*time.Millisecond)
			if err == nil {
				t.Fatal("healthcheck() = nil, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("healthcheck() = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestHealthcheckStopsAtOnceOnASignal(t *testing.T) {
	asked := make(chan struct{})
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(asked)
		<-release
	}))
	defer hung.Close()
	defer close(release)
	stop := make(chan os.Signal, 2)
	var stdout, stderr bytes.Buffer
	vars := map[string]string{"INVEND_PORT": portOf(t, hung.URL)}
	codes := make(chan int, 1)
	go func() { codes <- run(stop, []string{"healthcheck"}, env(vars), &stdout, &stderr) }()

	<-asked
	stop <- os.Interrupt

	if code := <-codes; code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	// The cancellation, not the timeout, must be what ended it.
	if !strings.Contains(stderr.String(), context.Canceled.Error()) {
		t.Errorf("stderr = %q, want it to report the cancellation", stderr.String())
	}
}

func TestHealthURLCallsTheConfiguredHostOrLoopback(t *testing.T) {
	tests := []struct {
		name string
		host string
		want string
	}{
		{name: "loopback is called as it is", host: "127.0.0.1", want: "http://127.0.0.1:8080/health"},
		{name: "a specific address is called as it is", host: "192.0.2.7", want: "http://192.0.2.7:8080/health"},
		{name: "an IPv6 address is bracketed", host: "::1", want: "http://[::1]:8080/health"},
		{name: "every IPv4 interface goes through loopback", host: "0.0.0.0", want: "http://127.0.0.1:8080/health"},
		{name: "every IPv6 interface goes through loopback", host: "::", want: "http://127.0.0.1:8080/health"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := healthURL(config.Config{Host: tt.host, Port: 8080}); got != tt.want {
				t.Errorf("healthURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestVersionLinePrefersTheVersionSetAtBuildTime(t *testing.T) {
	buildVersion = "abc1234"
	t.Cleanup(func() { buildVersion = "" })

	info := &debug.BuildInfo{GoVersion: "go1.27.3"}
	if got, want := versionLine(info, true), "invend abc1234 go1.27.3"; got != want {
		t.Errorf("versionLine() = %q, want %q", got, want)
	}
}
