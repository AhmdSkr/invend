package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stopLimit bounds waits that should end quickly, so a hang fails the test with
// a message instead of running until the global test timeout.
const stopLimit = 15 * time.Second

func TestRootFindsTheModuleFromASubdirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)

	got, err := Root(t.Context())

	if err != nil {
		t.Fatalf("Root() = %v", err)
	}
	if !sameDir(t, got, dir) {
		t.Errorf("Root() = %q, want %q", got, dir)
	}
}

func TestRootFailsOutsideAModule(t *testing.T) {
	t.Chdir(t.TempDir())

	if got, err := Root(t.Context()); err == nil {
		t.Errorf("Root() = %q, want an error", got)
	}
}

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	infoA, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	infoB, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(infoA, infoB)
}

func TestLoggedShowsAndKeepsOutputAndReturnsTheExitCode(t *testing.T) {
	tests := []struct {
		name     string
		bodyErr  error
		wantCode int
		wantLine string
	}{
		{name: "a passing run exits 0", wantCode: 0, wantLine: "working"},
		{name: "a failing run exits 1 and says why", bodyErr: errors.New("it broke"), wantCode: 1, wantLine: "FAILED: it broke"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "tool.log")
			if err := os.WriteFile(logPath, []byte("left by the last run\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var screen bytes.Buffer

			code := logged(t.Context(), logPath, &screen, func(_ context.Context, out io.Writer) error {
				fmt.Fprintln(out, "working")
				return tt.bodyErr
			})

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			kept, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(kept) != screen.String() {
				t.Errorf("log %q differs from the screen %q", kept, screen.String())
			}
			if !strings.Contains(string(kept), tt.wantLine) {
				t.Errorf("log %q is missing %q", kept, tt.wantLine)
			}
			if strings.Contains(string(kept), "left by the last run") {
				t.Errorf("log %q kept the last run's output", kept)
			}
		})
	}
}

func TestLoggedCreatesTheLogDirectory(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "dist", "tool.log")

	code := logged(t.Context(), logPath, io.Discard, func(context.Context, io.Writer) error { return nil })

	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Errorf("log: %v", err)
	}
}

func TestLoggedFailsWhenTheLogCannotBeCreated(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ran := false

	code := logged(t.Context(), filepath.Join(blocked, "tool.log"), io.Discard, func(context.Context, io.Writer) error {
		ran = true
		return nil
	})

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if ran {
		t.Error("the body ran with nowhere to log")
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestTeeKeepsLoggingWhenTheScreenIsGone(t *testing.T) {
	var log bytes.Buffer
	out := tee{log: &log, screen: brokenWriter{}}

	if _, err := fmt.Fprintln(out, "cleaning up"); err != nil {
		t.Fatalf("write = %v, want a closed screen to be ignored", err)
	}

	if !strings.Contains(log.String(), "cleaning up") {
		t.Errorf("log %q is missing the line", log.String())
	}
}

func TestRunRunsInTheGivenDirectory(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer

	if err := Run(t.Context(), &out, dir, "sh", "-c", "pwd"); err != nil {
		t.Fatalf("Run() = %v", err)
	}

	if !strings.HasSuffix(strings.TrimSpace(out.String()), filepath.Base(dir)) {
		t.Errorf("pwd = %q, want it to end in %q", out.String(), filepath.Base(dir))
	}
}

func TestRunStreamsOutputAndReportsFailure(t *testing.T) {
	tests := []struct {
		name    string
		script  string
		wantOut string
		wantErr bool
	}{
		{name: "stdout and stderr both arrive", script: "echo to-out; echo to-err >&2", wantOut: "to-out\nto-err\n"},
		{name: "a failure is an error naming the command", script: "echo before; exit 3", wantOut: "before\n", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer

			err := Run(t.Context(), &out, "", "sh", "-c", tt.script)

			if out.String() != tt.wantOut {
				t.Errorf("output = %q, want %q", out.String(), tt.wantOut)
			}
			if (err != nil) != tt.wantErr {
				t.Fatalf("Run() = %v, want error %v", err, tt.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "sh -c") {
				t.Errorf("Run() = %q, want it to name the command", err)
			}
		})
	}
}

func TestRunStopsEverythingTheCommandStartedWhenCancelled(t *testing.T) {
	beat := filepath.Join(t.TempDir(), "beat")
	// The loop runs in a child of the shell, so killing only the shell leaves it
	// beating.
	loop := fmt.Sprintf("while :; do echo beat >> %q; sleep 0.05; done", filepath.ToSlash(beat))
	script := fmt.Sprintf("sh -c '%s' & wait", loop)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- Run(ctx, io.Discard, "", "sh", "-c", script) }()
	waitForFile(t, beat)

	cancel()

	select {
	case err := <-finished:
		if err == nil {
			t.Error("Run() = nil, want the cancellation reported")
		}
	case <-time.After(stopLimit):
		t.Fatal("Run() did not return after the cancel")
	}
	assertStopsGrowing(t, beat)
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(stopLimit)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// assertStopsGrowing fails if a process is still writing to path. It is watched
// from outside because nothing else shows a grandchild on every platform.
func assertStopsGrowing(t *testing.T, path string) {
	t.Helper()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("%s grew from %d to %d bytes: something outlived the stop", path, len(before), len(after))
	}
}

func TestOutputReturnsStdoutAlone(t *testing.T) {
	got, err := Output(t.Context(), "", "sh", "-c", "echo answer; echo noise >&2")

	if err != nil {
		t.Fatalf("Output() = %v", err)
	}
	if got != "answer" {
		t.Errorf("Output() = %q, want %q", got, "answer")
	}
}

func TestOutputPutsStderrInTheError(t *testing.T) {
	_, err := Output(t.Context(), "", "sh", "-c", "echo no such thing >&2; exit 1")

	if err == nil {
		t.Fatal("Output() = nil, want an error")
	}
	if !strings.Contains(err.Error(), "no such thing") {
		t.Errorf("Output() = %q, want it to carry stderr", err)
	}
}

// startSleeper starts a process in a tree for the platform test files to stop.
func startSleeper(t *testing.T) (*exec.Cmd, *tree) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	processes, err := newTree(cmd)
	if err != nil {
		t.Fatalf("newTree() = %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		processes.close()
	})
	if err := processes.attach(cmd.Process); err != nil {
		t.Fatalf("attach() = %v", err)
	}
	return cmd, processes
}
