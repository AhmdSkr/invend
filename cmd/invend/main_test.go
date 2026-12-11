package main

import (
	"bytes"
	"context"
	"database/sql"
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
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/config"
	"github.com/AhmdSkr/invend/internal/db"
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
	cmd.Env = append(os.Environ(), "INVEND_HOST=127.0.0.1", "INVEND_PORT="+port, "INVEND_LOG_FORMAT=text",
		"INVEND_DB_PATH="+filepath.Join(t.TempDir(), "invend.db"))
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
			name:       "an unknown command lists reset-key",
			args:       []string{"frobnicate"},
			wantCode:   1,
			wantStderr: "reset-key",
		},
		{
			name:       "an unknown command lists check-ledger",
			args:       []string{"frobnicate"},
			wantCode:   1,
			wantStderr: "check-ledger",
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

func TestServeOpensTheDatabaseAndRunsOnTheConfiguredAddressUntilASignalStopsIt(t *testing.T) {
	port := freePort(t)
	dbPath := filepath.Join(t.TempDir(), "invend.db")
	vars := env(map[string]string{"INVEND_HOST": "127.0.0.1", "INVEND_PORT": port, "INVEND_DB_PATH": dbPath})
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
	if _, err := os.Stat(dbPath); err != nil {
		t.Errorf("the database was not created: %v", err)
	}
}

func TestServeExitsWhenItCannotOpenTheDatabase(t *testing.T) {
	var stdout, stderr bytes.Buffer
	vars := map[string]string{
		"INVEND_PORT":    freePort(t),
		"INVEND_DB_PATH": filepath.Join(t.TempDir(), "missing", "invend.db"),
	}

	code := run(nil, nil, env(vars), &stdout, &stderr)

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	logs := stdout.String()
	if !strings.Contains(logs, "server failed") || !strings.Contains(logs, "missing") {
		t.Errorf("log %q does not report the database failure", logs)
	}
	if strings.Contains(logs, "listening") {
		t.Errorf("log %q claims to be listening without a database", logs)
	}
}

func TestMountSendsOnlyAPIPathsToTheAPI(t *testing.T) {
	handler := mount(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "site") }),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "api") }),
	)

	tests := []struct {
		path string
		want string
	}{
		{"/api", "api"},
		{"/api/", "api"},
		{"/api/v1/me", "api"},
		{"/api/v1//me", "api"},
		{"/api/../setup", "api"},
		{"/", "site"},
		{"/apis", "site"},
		{"/apiv1/me", "site"},
		{"/setup", "site"},
		{"/health", "site"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.URL.Path = tt.path
			handler.ServeHTTP(rec, r)
			if got := rec.Body.String(); got != tt.want {
				t.Errorf("%s went to the %s, want the %s", tt.path, got, tt.want)
			}
		})
	}
}

func TestServeAnswersTheAPIAndLogsTokensByIDOnly(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "invend.db")
	database, err := db.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	root, rootKey, err := auth.NewUsers(database).CreateRoot(t.Context(), "root")
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	tok, secret, err := auth.NewTokens(database).Create(
		t.Context(), audit.Actor{UserID: root.ID, Via: audit.ViaCLI}, root, "test", auth.ScopeRead, auth.ExpiryNone)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	srv := serveOnFreePort(t, dbPath)
	port := srv.port

	client := &http.Client{
		Transport: &http.Transport{},
		Timeout:   stopLimit,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	wrong := secret[:len(secret)-1] + "x"
	tests := []struct {
		name        string
		path        string
		token       string
		status      int
		contentType string
	}{
		{"the caller", "/api/v1/me", secret, http.StatusOK, "application/json"},
		{"the document", "/api/v1/openapi.json", "", http.StatusOK, "application/json"},
		{"an unknown path", "/api/v1/nope", secret, http.StatusNotFound, "application/problem+json"},
		{"a wrong token", "/api/v1/me", wrong, http.StatusUnauthorized, "application/problem+json"},
		{"a token in the query", "/api/v1/me?token=" + secret, "", http.StatusUnauthorized, "application/problem+json"},
		{"a token in the path", "/api/v1/me/" + secret, secret, http.StatusUnauthorized, "application/problem+json"},
	}
	for _, tt := range tests {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:"+port+tt.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tt.token != "" {
			req.Header.Set("Authorization", "Bearer "+tt.token)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		resp.Body.Close()
		if resp.StatusCode != tt.status || resp.Header.Get("Content-Type") != tt.contentType {
			t.Errorf("%s: %d %s, want %d %s",
				tt.name,
				resp.StatusCode,
				resp.Header.Get("Content-Type"),
				tt.status,
				tt.contentType,
			)
		}
	}

	t.Run("a session cookie alone", func(t *testing.T) {
		cookies := signIn(t, client, port, "root", rootKey)
		if code := getWith(t, client, port, "/account", cookies).StatusCode; code != http.StatusOK {
			t.Fatalf("GET /account with the session = %d, want 200", code)
		}
		resp := getWith(t, client, port, "/api/v1/me", cookies)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", resp.StatusCode)
		}
		if got := resp.Header.Get("WWW-Authenticate"); got != `Bearer realm="invend"` {
			t.Errorf("WWW-Authenticate = %q, want the bare challenge", got)
		}
	})
	srv.stop <- os.Interrupt

	if code := <-srv.codes; code != 0 {
		t.Errorf("exit code = %d, want 0 (stderr %q)", code, srv.stderr.String())
	}
	logs := srv.stdout.String()
	for _, want := range []string{
		fmt.Sprintf("token_id=%d", tok.ID),
		fmt.Sprintf("user_id=%d", root.ID),
		"token_prefix=" + secret[:8],
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("log %q is missing %q", logs, want)
		}
	}
	for _, secretPart := range []string{secret, wrong, "Authorization", "Bearer"} {
		if strings.Contains(logs, secretPart) {
			t.Errorf("log %q contains %q", logs, secretPart)
		}
	}
}

// signIn signs in to the server on port as name with key and returns the
// cookies it sets.
func signIn(t *testing.T, client *http.Client, port, name, key string) []*http.Cookie {
	t.Helper()
	form := url.Values{"username": {name}, "key": {key}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:"+port+"/sign-in", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("sign in: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || len(resp.Cookies()) == 0 {
		t.Fatalf("sign in = %d with cookies %v, want 303 with a session", resp.StatusCode, resp.Cookies())
	}
	return resp.Cookies()
}

// getWith sends a GET to the server on port with only cookies, and returns
// the answer with its body closed.
func getWith(t *testing.T, client *http.Client, port, path string, cookies []*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:"+port+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	resp.Body.Close()
	return resp
}

// servedServer is run serving in this process.
type servedServer struct {
	port           string
	stop           chan os.Signal
	codes          chan int
	stdout, stderr *lockedBuffer
}

// serveOnFreePort runs the server on the database at dbPath and returns once
// it has logged that it is listening. It retries on another port when the
// one it was given is taken before it binds, as bootOnFreePort does.
func serveOnFreePort(t *testing.T, dbPath string) *servedServer {
	t.Helper()
	for range bootAttempts {
		srv := &servedServer{
			port:   freePort(t),
			stop:   make(chan os.Signal, 2),
			codes:  make(chan int, 1),
			stdout: &lockedBuffer{},
			stderr: &lockedBuffer{},
		}
		vars := env(map[string]string{
			"INVEND_HOST": "127.0.0.1", "INVEND_PORT": srv.port, "INVEND_DB_PATH": dbPath, "INVEND_LOG_FORMAT": "text",
		})
		go func() { srv.codes <- run(srv.stop, nil, vars, srv.stdout, srv.stderr) }()

		want := "msg=listening addr=127.0.0.1:" + srv.port
		deadline := time.After(stopLimit)
	wait:
		for !strings.Contains(srv.stdout.String(), want) {
			select {
			case <-srv.codes:
				if strings.Contains(srv.stdout.String(), "start server") {
					t.Logf("port %s was taken, trying another", srv.port)
					break wait
				}
				t.Fatalf("the server exited before listening\n%s%s", srv.stdout, srv.stderr)
			case <-deadline:
				srv.stop <- os.Interrupt
				<-srv.codes
				t.Fatalf("the server never logged that it was listening\n%s", srv.stdout)
			case <-time.After(10 * time.Millisecond):
			}
		}
		if strings.Contains(srv.stdout.String(), want) {
			return srv
		}
	}
	t.Fatalf("no free port in %d attempts", bootAttempts)
	return nil
}

func TestServeReportsAPortItCannotBind(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer busy.Close()
	var stdout, stderr bytes.Buffer
	vars := map[string]string{
		"INVEND_PORT":    portOf(t, "http://"+busy.Addr().String()),
		"INVEND_DB_PATH": filepath.Join(t.TempDir(), "invend.db"),
	}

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
		closeErr    error
		wantCode    int
		wantOutcome string
	}{
		{name: "a clean stop exits 0", forced: false, wantCode: 0, wantOutcome: "clean"},
		{name: "a forced stop exits 1", forced: true, wantCode: 1, wantOutcome: "forced"},
		{name: "a failed close exits 1 and says so", closeErr: errors.New("disk gone"), wantCode: 1, wantOutcome: "failed"},
		{name: "a failed close outranks a forced stop", forced: true, closeErr: errors.New("disk gone"), wantCode: 1, wantOutcome: "failed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&out, nil))
			var code int

			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				time.Sleep(took)
				code = reportStop(logger, server.Stopped{Began: began, Forced: tt.forced}, tt.closeErr)
			})

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			var line struct {
				Msg      string `json:"msg"`
				Duration int64  `json:"duration"`
				Outcome  string `json:"outcome"`
			}
			lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n"))
			if err := json.Unmarshal(lines[len(lines)-1], &line); err != nil {
				t.Fatalf("log line %q is not JSON: %v", out.String(), err)
			}
			if logged := bytes.Contains(out.Bytes(), []byte(`"msg":"database close failed"`)); logged != (tt.closeErr != nil) {
				t.Errorf("database close failure logged = %v, want %v:\n%s", logged, tt.closeErr != nil, out.String())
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
		body       string
		wantCode   int
		wantStderr string
	}{
		{name: "a healthy server exits 0", status: http.StatusOK, body: "ok", wantCode: 0},
		{name: "an unhealthy server exits 1", status: http.StatusServiceUnavailable, wantCode: 1, wantStderr: "503"},
		{name: "a missing route exits 1", status: http.StatusNotFound, wantCode: 1, wantStderr: "404"},
		{name: "a 200 without ok exits 1", status: http.StatusOK, body: "okay", wantCode: 1, wantStderr: `"okay"`},
		{name: "a 200 with nothing exits 1", status: http.StatusOK, wantCode: 1, wantStderr: `""`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/health" {
					t.Errorf("asked for %q, want /health", r.URL.Path)
				}
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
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

// The check runs in a child process because net/http reads the proxy settings
// once per process.
func TestHealthcheckIgnoresProxySettings(t *testing.T) {
	if os.Getenv("INVEND_TEST_HEALTHCHECK_CHILD") == "1" {
		if err := healthcheck(context.Background(), os.Getenv, 300*time.Millisecond); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	var asked atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		io.WriteString(w, "ok")
	}))
	defer proxy.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestHealthcheckIgnoresProxySettings$")
	for _, kv := range os.Environ() {
		if !strings.Contains(strings.ToLower(strings.SplitN(kv, "=", 2)[0]), "proxy") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	// Loopback is never proxied, so the server is a documentation address
	// nothing answers on.
	cmd.Env = append(cmd.Env, "INVEND_TEST_HEALTHCHECK_CHILD=1", "HTTP_PROXY="+proxy.URL,
		"INVEND_HOST=192.0.2.7", "INVEND_PORT=8080")
	out, err := cmd.CombinedOutput()

	if err == nil {
		t.Errorf("healthcheck passed through the proxy; output %s", out)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the proxy was asked %d times, want 0", n)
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

// closer is a database whose Close returns err once released.
type closer struct {
	release chan struct{}
	err     error
}

func (c closer) Close() error {
	<-c.release
	return c.err
}

func TestCloseDatabaseGivesUpAfterTheLimit(t *testing.T) {
	tests := []struct {
		name     string
		blocks   bool
		err      error
		wantErr  string
		wantTook time.Duration
	}{
		{name: "a quick close succeeds"},
		{name: "a failed close is reported", err: errors.New("disk gone"), wantErr: "disk gone"},
		{name: "a hung close is abandoned at the limit", blocks: true, wantErr: "did not finish within 1s", wantTook: closeLimit},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var err error
			var took time.Duration

			synctest.Test(t, func(t *testing.T) {
				c := closer{release: make(chan struct{}), err: tt.err}
				if !tt.blocks {
					close(c.release)
				}
				began := time.Now()
				err = closeDatabase(c, closeLimit)
				took = time.Since(began)
				if tt.blocks {
					close(c.release)
				}
			})

			if took != tt.wantTook {
				t.Errorf("took %v, want %v", took, tt.wantTook)
			}
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("closeDatabase() = %v, want nil", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("closeDatabase() = %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestStorageCommandsRefuseAnythingButOnePath(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "backup without a path", args: []string{"backup"}, wantStderr: "backup needs a path"},
		{name: "restore without a path", args: []string{"restore"}, wantStderr: "restore needs a path"},
		{name: "backup with two paths", args: []string{"backup", "a.db", "b.db"}, wantStderr: `unexpected argument "b.db"`},
		{name: "restore with two paths", args: []string{"restore", "a.db", "b.db"}, wantStderr: `unexpected argument "b.db"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			var stdout, stderr bytes.Buffer
			vars := map[string]string{"INVEND_DB_PATH": filepath.Join(dir, "invend.db")}

			code := run(nil, tt.args, env(vars), &stdout, &stderr)

			if code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", stdout.String())
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("a refused command left %d files behind", len(entries))
			}
		})
	}
}

func TestBackupThenRestoreBringsTheDataBack(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "invend.db")
	backup := filepath.Join(dir, "saved.db")
	// The database setting is the only one read: a bad port must not matter.
	vars := env(map[string]string{"INVEND_DB_PATH": dbPath, "INVEND_PORT": "nope"})
	setNote(t, dbPath, "before")

	var stdout, stderr bytes.Buffer
	if code := run(nil, []string{"backup", backup}, vars, &stdout, &stderr); code != 0 {
		t.Fatalf("backup exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if want := "backed up " + dbPath + " to " + backup + "\n"; stdout.String() != want {
		t.Errorf("backup printed %q, want %q", stdout.String(), want)
	}

	setNote(t, dbPath, "after")
	stdout.Reset()
	if code := run(nil, []string{"restore", backup}, vars, &stdout, &stderr); code != 0 {
		t.Fatalf("restore exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if want := "restored " + dbPath + " from " + backup + "\n"; stdout.String() != want {
		t.Errorf("restore printed %q, want %q", stdout.String(), want)
	}
	if got := note(t, dbPath); got != "before" {
		t.Errorf("note after restore = %q, want %q", got, "before")
	}
}

func TestStorageCommandFailuresGoToStderr(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "invend.db")
	setNote(t, dbPath, "kept")
	taken := filepath.Join(dir, "taken.db")
	if err := os.WriteFile(taken, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "backup onto an existing file", args: []string{"backup", taken}, wantStderr: "already exists"},
		{name: "restore from a missing backup", args: []string{"restore", filepath.Join(dir, "absent.db")}, wantStderr: "absent.db"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(nil, tt.args, env(map[string]string{"INVEND_DB_PATH": dbPath}), &stdout, &stderr)

			if code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if !strings.HasPrefix(stderr.String(), "invend: ") || !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want an invend error containing %q", stderr.String(), tt.wantStderr)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", stdout.String())
			}
		})
	}
	if got := note(t, dbPath); got != "kept" {
		t.Errorf("note = %q, want %q", got, "kept")
	}
}

func TestResetKeyPrintsOnlyANewRootKeyWhileTheDatabaseIsOpen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "invend.db")
	// Held open throughout, as a running server would.
	database, err := db.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer database.Close()
	users := auth.NewUsers(database)
	root, oldKey, err := users.CreateRoot(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := auth.NewSessions(database).Create(
		t.Context(), audit.Actor{UserID: root.ID, Via: audit.ViaSession}, root, "Firefox on Linux"); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run(nil, []string{"reset-key"}, env(map[string]string{"INVEND_DB_PATH": dbPath, "INVEND_PORT": "nope"}), &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	if !regexp.MustCompile(`^inu_[0-9a-f]{64}
$`).MatchString(stdout.String()) {
		t.Errorf("stdout = %q, want only a key", stdout.String())
	}
	key := strings.TrimSpace(stdout.String())
	if _, err := users.Authenticate(t.Context(), "root", key); err != nil {
		t.Errorf("printed key: %v", err)
	}
	if _, err := users.Authenticate(t.Context(), "root", oldKey); !errors.Is(err, auth.ErrBadCredentials) {
		t.Errorf("old key: %v, want ErrBadCredentials", err)
	}
	var sessions int
	if err := database.QueryRowContext(t.Context(), "SELECT count(*) FROM sessions").Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Errorf("%d root sessions left, want 0", sessions)
	}
}

func TestResetKeyRecordsOneActionWithTheSessionsItEnds(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "invend.db")
	database, err := db.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer database.Close()
	root, _, err := auth.NewUsers(database).CreateRoot(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	var sessionIDs []int64
	for range 2 {
		_, sess, err := auth.NewSessions(database).Create(
			t.Context(), audit.Actor{UserID: root.ID, Via: audit.ViaSession}, root, "Firefox on Linux")
		if err != nil {
			t.Fatal(err)
		}
		sessionIDs = append(sessionIDs, sess.ID)
	}

	var stdout, stderr bytes.Buffer
	code := run(nil, []string{"reset-key"}, env(map[string]string{"INVEND_DB_PATH": dbPath}), &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", code, stderr.String())
	}
	var userID, resourceID, version int64
	var via, action, resource string
	var session, token, address sql.NullString
	err = database.QueryRowContext(t.Context(), `SELECT user_id, via, session_id, token_id, address, action,
		resource, resource_id, version FROM action_audit WHERE action = 'user.reset_key'`).Scan(
		&userID, &via, &session, &token, &address, &action, &resource, &resourceID, &version)
	if err != nil {
		t.Fatalf("read the reset action: %v", err)
	}
	if userID != root.ID || via != "cli" || action != "user.reset_key" || resource != "users" ||
		resourceID != root.ID || version != root.Version+1 {
		t.Errorf("action = %d %s %s %s %d version %d", userID, via, action, resource, resourceID, version)
	}
	if session.Valid || token.Valid || address.Valid {
		t.Errorf("session %v, token %v and address %v, want none of them", session, token, address)
	}
	rows, err := database.QueryContext(
		t.Context(), "SELECT effect, resource, resource_id FROM system_audit ORDER BY resource_id",
	)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var effects []string
	for rows.Next() {
		var effect, resource string
		var id int64
		if err := rows.Scan(&effect, &resource, &id); err != nil {
			t.Fatal(err)
		}
		effects = append(effects, fmt.Sprintf("%s %s %d", effect, resource, id))
	}
	var expected []string
	for _, id := range sessionIDs {
		expected = append(expected, fmt.Sprintf("session.ended sessions %d", id))
	}
	if !slices.Equal(effects, expected) {
		t.Errorf("effects = %v, want %v", effects, expected)
	}
}

func TestResetKeyFailures(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.db")
	setNote(t, empty, "no root here")
	missing := filepath.Join(dir, "missing.db")

	tests := []struct {
		name       string
		args       []string
		dbPath     string
		wantStderr string
	}{
		{name: "no root yet", args: []string{"reset-key"}, dbPath: empty, wantStderr: "no root account"},
		{name: "no database", args: []string{"reset-key"}, dbPath: missing, wantStderr: "missing.db"},
		{name: "an extra argument", args: []string{"reset-key", "root"}, dbPath: empty, wantStderr: `unexpected argument "root"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(nil, tt.args, env(map[string]string{"INVEND_DB_PATH": tt.dbPath}), &stdout, &stderr)

			if code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if !strings.HasPrefix(stderr.String(), "invend: ") || !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want an invend error containing %q", stderr.String(), tt.wantStderr)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", stdout.String())
			}
		})
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("reset-key created the missing database: %v", err)
	}
}

func TestResetKeyRefusesADatabaseThatNeedsMigrating(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "invend.db")
	database, err := db.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, _, err := auth.NewUsers(database).CreateRoot(t.Context(), "root"); err != nil {
		t.Fatal(err)
	}
	// Forgetting the record makes every built-in migration pending again.
	if _, err := database.ExecContext(t.Context(), "DELETE FROM schema_migrations"); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run(nil, []string{"reset-key"}, env(map[string]string{"INVEND_DB_PATH": dbPath}), &stdout, &stderr)

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "start the server once first") {
		t.Errorf("stderr = %q, want it to say the database needs migrating", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", stdout.String())
	}
	if snaps, _ := filepath.Glob(dbPath + ".before-*"); len(snaps) != 0 {
		t.Errorf("reset-key snapshotted the database to migrate it: %v", snaps)
	}
}

// setNote stores text as the database's only note, creating the database if
// needed, and closes it again so a restore can replace it.
func setNote(t *testing.T, dbPath, text string) {
	t.Helper()
	database, err := db.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer database.Close()
	for _, stmt := range []string{"CREATE TABLE IF NOT EXISTS note (text TEXT)", "DELETE FROM note"} {
		if _, err := database.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if _, err := database.ExecContext(t.Context(), "INSERT INTO note VALUES (?)", text); err != nil {
		t.Fatalf("insert: %v", err)
	}
}

func note(t *testing.T, dbPath string) string {
	t.Helper()
	database, err := db.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer database.Close()
	var text string
	if err := database.QueryRowContext(t.Context(), "SELECT text FROM note").Scan(&text); err != nil {
		t.Fatalf("read note: %v", err)
	}
	return text
}
