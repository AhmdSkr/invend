// Package runner is what the repository's development tools share: a log the
// user can read during and after a run, a stop on Ctrl+C, and child commands
// that can't outlive the tool.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// waitDelay bounds the wait for a command's output to close once it has been
// stopped, so a process that escaped the stop can't hang the tool.
const waitDelay = 5 * time.Second

// Body is a tool's work. It writes everything it reports to out and must return
// only after cleaning up, even when ctx is cancelled.
type Body func(ctx context.Context, root string, out io.Writer) error

// Main runs body from the module root, with its output shown and copied to
// logPath, a path relative to that root, and returns the exit code. The signal
// handler stays registered until Main returns, so a second Ctrl+C can't kill the
// tool halfway through its cleanup.
func Main(logPath string, body Body) int {
	// A pipe reader such as tee dies on the same Ctrl+C, and the default for a
	// broken stdout is to die with it, before the cleanup has run.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root, err := Root(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return logged(ctx, filepath.Join(root, logPath), os.Stdout, func(ctx context.Context, out io.Writer) error {
		return body(ctx, root, out)
	})
}

// Root returns the directory of the module the current directory is in, so a
// tool finds its files wherever it is started from.
func Root(ctx context.Context) (string, error) {
	gomod, err := Output(ctx, "", "go", "env", "GOMOD")
	if err != nil {
		return "", err
	}
	if gomod == "" || gomod == os.DevNull {
		return "", errors.New("not inside a Go module")
	}
	return filepath.Dir(gomod), nil
}

// logged runs body with its output going to both stdout and a fresh log file,
// and turns its result into an exit code.
func logged(ctx context.Context, logPath string, stdout io.Writer, body func(context.Context, io.Writer) error) int {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	file, err := os.Create(logPath)
	if err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	defer file.Close()

	out := tee{log: file, screen: stdout}
	fmt.Fprintln(out, "Log:", logPath)
	if err := body(ctx, out); err != nil {
		fmt.Fprintln(out, "FAILED:", err)
		return 1
	}
	return 0
}

// tee copies output to the log and the screen with no buffering, so both can be
// read while a run is going. Only the log can fail a write: a closed screen must
// not stop a tool that still has cleanup to report.
type tee struct {
	log    io.Writer
	screen io.Writer
}

func (t tee) Write(p []byte) (int, error) {
	n, err := t.log.Write(p)
	_, _ = t.screen.Write(p)
	return n, err
}

// command prepares a command that writes to out and, when ctx ends, is stopped
// along with everything it started. Stopping only the direct child would leave
// its children running, still holding files the tool is about to remove.
func command(ctx context.Context, out io.Writer, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = waitDelay
	return cmd
}

// execute runs cmd to the end with its whole tree stoppable. ctx must be the
// context cmd was made with.
func execute(ctx context.Context, cmd *exec.Cmd) error {
	processes, err := newTree(cmd)
	if err != nil {
		return err
	}
	defer processes.close()
	cmd.Cancel = func() error { return processes.kill(cmd.Process) }

	if err := cmd.Start(); err != nil {
		return err
	}
	if err := processes.attach(cmd.Process); err != nil {
		// A process that can't be stopped with its tree must not run at all.
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	// A cancel that landed before attach can have missed the process.
	if ctx.Err() != nil {
		_ = processes.kill(cmd.Process)
	}
	return cmd.Wait()
}

// Run runs a command, streaming its output to out.
func Run(ctx context.Context, out io.Writer, dir, name string, args ...string) error {
	if err := execute(ctx, command(ctx, out, dir, name, args...)); err != nil {
		return fmt.Errorf("%s: %w", commandLine(name, args), err)
	}
	return nil
}

// Output runs a command and returns its trimmed stdout. Its stderr is kept out
// of the result and goes into the error, where it says what went wrong.
func Output(ctx context.Context, dir, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := command(ctx, nil, dir, name, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := execute(ctx, cmd); err != nil {
		return "", fmt.Errorf("%s: %w: %s", commandLine(name, args), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func commandLine(name string, args []string) string {
	return strings.Join(append([]string{name}, args...), " ")
}
