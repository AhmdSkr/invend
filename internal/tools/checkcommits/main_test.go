package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// stopLimit bounds waits that should end quickly, so a hang fails the test with
// a message instead of running until the global test timeout.
const stopLimit = 30 * time.Second

// git runs git in dir with its own identity, so a test can't pick up signing or
// anything else from the user's configuration.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	identity := []string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}
	cmd := exec.Command("git", append(identity, args...)...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "--quiet", "--initial-branch=work")
	return dir
}

// commitFiles commits files, given as path to content, and returns the full sha.
func commitFiles(t *testing.T, repo, subject string, files map[string]string) string {
	t.Helper()
	for path, content := range files {
		full := filepath.Join(repo, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, repo, "add", "--all")
	git(t, repo, "commit", "--quiet", "--allow-empty", "--message", subject)
	return git(t, repo, "rev-parse", "HEAD")
}

// recordingCheck is a check.sh that notes each run in the file $RECORD names.
const recordingCheck = "[ \"$1\" = core ] || exit 1\necho \"$(git rev-parse HEAD)\" >> \"$RECORD\"\n"

// recordRuns points recordingCheck at a new file, returning a function that
// reads the commits checked so far.
func recordRuns(t *testing.T) func() []string {
	t.Helper()
	record := filepath.Join(t.TempDir(), "record")
	t.Setenv("RECORD", filepath.ToSlash(record))
	return func() []string {
		content, err := os.ReadFile(record)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(content))
	}
}

// assertNoWorktreeLeft fails if a run left its worktree on disk or registered
// in the repository.
func assertNoWorktreeLeft(t *testing.T, repo, tempRoot string) {
	t.Helper()
	left, err := os.ReadDir(tempRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("%d entries left in the temporary directory, first %q", len(left), left[0].Name())
	}
	if listed := git(t, repo, "worktree", "list", "--porcelain"); strings.Count(listed, "worktree ") != 1 {
		t.Errorf("worktrees still registered:\n%s", listed)
	}
}

func TestBaseFrom(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    string
		wantErr bool
	}{
		{name: "no argument means the default range", want: ""},
		{name: "one argument is the base", args: []string{"abc123"}, want: "abc123"},
		{name: "two arguments are refused", args: []string{"a", "b"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := baseFrom(tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("baseFrom() error = %v, want error %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("baseFrom() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCheckAllChecksEveryCommitOldestFirstAndReportsProgress(t *testing.T) {
	repo := newRepo(t)
	runs := recordRuns(t)
	first := commitFiles(t, repo, "add the check", map[string]string{"scripts/check.sh": recordingCheck})
	second := commitFiles(t, repo, "second: with a colon", nil)
	third := commitFiles(t, repo, "third", nil)
	tempRoot := t.TempDir()
	var out bytes.Buffer

	if err := checkAll(t.Context(), repo, tempRoot, "", &out); err != nil {
		t.Fatalf("checkAll() = %v\n%s", err, out.String())
	}

	if got, want := strings.Join(runs(), " "), strings.Join([]string{first, second, third}, " "); got != want {
		t.Errorf("checked %q, want %q", got, want)
	}
	for _, want := range []string{
		fmt.Sprintf("[1/3] %s add the check\n", first[:7]),
		fmt.Sprintf("[2/3] %s second: with a colon\n", second[:7]),
		fmt.Sprintf("[3/3] %s third\n", third[:7]),
		"All 3 commits passed\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q is missing %q", out.String(), want)
		}
	}
	assertNoWorktreeLeft(t, repo, tempRoot)
}

func TestCheckAllWalksFromTheBase(t *testing.T) {
	repo := newRepo(t)
	runs := recordRuns(t)
	base := commitFiles(t, repo, "base", map[string]string{"scripts/check.sh": recordingCheck})
	after := commitFiles(t, repo, "after", nil)

	if err := checkAll(t.Context(), repo, t.TempDir(), base, io.Discard); err != nil {
		t.Fatalf("checkAll() = %v", err)
	}

	if got := strings.Join(runs(), " "); got != after {
		t.Errorf("checked %q, want only %q", got, after)
	}
}

func TestCheckAllDefaultsToWhatMainDoesNotHave(t *testing.T) {
	repo := newRepo(t)
	runs := recordRuns(t)
	commitFiles(t, repo, "on main", map[string]string{"scripts/check.sh": recordingCheck})
	git(t, repo, "branch", "main")
	ahead := commitFiles(t, repo, "ahead of main", nil)

	if err := checkAll(t.Context(), repo, t.TempDir(), "", io.Discard); err != nil {
		t.Fatalf("checkAll() = %v", err)
	}

	if got := strings.Join(runs(), " "); got != ahead {
		t.Errorf("checked %q, want only %q", got, ahead)
	}
}

func TestCheckAllWithNothingToCheckPasses(t *testing.T) {
	repo := newRepo(t)
	commitFiles(t, repo, "only", nil)
	git(t, repo, "branch", "main")
	var out bytes.Buffer

	if err := checkAll(t.Context(), repo, t.TempDir(), "", &out); err != nil {
		t.Fatalf("checkAll() = %v", err)
	}

	if !strings.Contains(out.String(), "No commits in main..HEAD") {
		t.Errorf("output %q does not say there was nothing to do", out.String())
	}
}

func TestCheckAllRefusesABaseThatDoesNotExist(t *testing.T) {
	repo := newRepo(t)
	commitFiles(t, repo, "only", nil)

	if err := checkAll(t.Context(), repo, t.TempDir(), "no-such-ref", io.Discard); err == nil {
		t.Error("checkAll() = nil, want an error")
	}
}

func TestCheckAllStopsAtTheFirstFailureAndRemovesTheWorktree(t *testing.T) {
	repo := newRepo(t)
	runs := recordRuns(t)
	first := commitFiles(t, repo, "good", map[string]string{"scripts/check.sh": recordingCheck})
	bad := commitFiles(t, repo, "bad", map[string]string{"scripts/check.sh": recordingCheck + "exit 1\n"})
	commitFiles(t, repo, "fixed", map[string]string{"scripts/check.sh": recordingCheck})
	tempRoot := t.TempDir()

	err := checkAll(t.Context(), repo, tempRoot, "", io.Discard)

	if err == nil {
		t.Fatal("checkAll() = nil, want the failure")
	}
	if want := "at [2/3] " + bad; !strings.Contains(err.Error(), want) {
		t.Errorf("checkAll() = %q, want it to contain %q", err, want)
	}
	if got, want := strings.Join(runs(), " "), first+" "+bad; got != want {
		t.Errorf("checked %q, want %q: nothing after the failure may run", got, want)
	}
	assertNoWorktreeLeft(t, repo, tempRoot)
}

func TestCheckAllFallsBackToBuildVetAndTestWithoutACheckScript(t *testing.T) {
	const goMod = "module example.com/old\n\ngo 1.27\n"
	const goFile = "package old\n\nimport \"fmt\"\n\nfunc Answer() string { return fmt.Sprint(42) }\n"

	const passingTest = "package old\n\nimport \"testing\"\n\nfunc TestAnswer(t *testing.T) {}\n"

	tests := []struct {
		name     string
		source   string
		testFile string
		wantErr  bool
	}{
		{name: "a passing commit passes", source: goFile, testFile: passingTest},
		{name: "a failing test fails it", source: goFile, testFile: "package old\n\nimport \"testing\"\n\nfunc TestAnswer(t *testing.T) { t.Fatal(\"no\") }\n", wantErr: true},
		{name: "a vet problem fails it", source: goFile + "\nfunc Bad() string { return fmt.Sprintf(\"%d\", \"x\") }\n", testFile: passingTest, wantErr: true},
		{name: "a build problem fails it", source: "package old\n\nfunc Answer() int { return \"no\" }\n", testFile: passingTest, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newRepo(t)
			commitFiles(t, repo, "old commit", map[string]string{"go.mod": goMod, "old.go": tt.source, "old_test.go": tt.testFile})
			var out bytes.Buffer

			err := checkAll(t.Context(), repo, t.TempDir(), "", &out)

			if (err != nil) != tt.wantErr {
				t.Fatalf("checkAll() = %v, want error %v\n%s", err, tt.wantErr, out.String())
			}
			if !strings.Contains(out.String(), "no scripts/check.sh here") {
				t.Errorf("output %q does not say it fell back", out.String())
			}
		})
	}
}

func TestCheckAllChecksEachCommitAsCommitted(t *testing.T) {
	repo := newRepo(t)
	check := "test -f committed\ntest ! -f uncommitted\ntest ! -f left-behind\necho x > left-behind\n"
	commitFiles(t, repo, "first", map[string]string{
		"scripts/check.sh": check,
		"committed":        "",
		".gitignore":       "left-behind\n",
	})
	commitFiles(t, repo, "second", nil)
	if err := os.WriteFile(filepath.Join(repo, "uncommitted"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer

	if err := checkAll(t.Context(), repo, t.TempDir(), "", &out); err != nil {
		t.Errorf("checkAll() = %v: an uncommitted file or the last commit's output got in\n%s", err, out.String())
	}
}

// hangingCheck beats into $BEAT from a child of the script until stopped, so a
// stop that reaches only the script can be seen.
const hangingCheck = "sh -c 'while :; do echo beat >> \"$BEAT\"; sleep 0.05; done' &\nwait\n"

func hangingRepo(t *testing.T) (repo, beat string) {
	t.Helper()
	repo = newRepo(t)
	commitFiles(t, repo, "hangs", map[string]string{"go.mod": "module example.com/hangs\n", "scripts/check.sh": hangingCheck})
	beat = filepath.Join(t.TempDir(), "beat")
	t.Setenv("BEAT", filepath.ToSlash(beat))
	return repo, beat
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
		t.Errorf("%s grew from %d to %d bytes: the check outlived the stop", path, len(before), len(after))
	}
}

func TestCheckAllRemovesTheWorktreeWhenCancelled(t *testing.T) {
	repo, beat := hangingRepo(t)
	tempRoot := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- checkAll(ctx, repo, tempRoot, "", io.Discard) }()
	waitForFile(t, beat)

	cancel()

	select {
	case err := <-finished:
		if err == nil {
			t.Error("checkAll() = nil, want the cancellation reported")
		}
	case <-time.After(stopLimit):
		t.Fatal("checkAll() did not return after the cancel")
	}
	assertStopsGrowing(t, beat)
	assertNoWorktreeLeft(t, repo, tempRoot)
}

// lockedBuffer collects a process's output while the test reads it.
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

// TestInterruptRemovesTheWorktree proves the whole path a Ctrl+C takes through
// the built tool, signal handler included. Windows can't send one to a single
// process, so it has only the cancellation test above.
func TestInterruptRemovesTheWorktree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process can't be sent an interrupt on Windows")
	}
	tool := filepath.Join(t.TempDir(), "checkcommits")
	if output, err := exec.Command("go", "build", "-buildvcs=false", "-o", tool, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, output)
	}
	repo, beat := hangingRepo(t)
	tempRoot := t.TempDir()
	var logs lockedBuffer
	cmd := exec.Command(tool)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "TMPDIR="+tempRoot)
	cmd.Stdout = &logs
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-finished
	})
	waitForFile(t, beat)

	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("signal: %v", err)
	}

	select {
	case err := <-finished:
		finished <- err
		if err == nil {
			t.Errorf("the tool exited 0 after an interrupt\n%s", logs.String())
		}
	case <-time.After(stopLimit):
		t.Fatalf("the tool did not stop on an interrupt\n%s", logs.String())
	}
	assertStopsGrowing(t, beat)
	assertNoWorktreeLeft(t, repo, tempRoot)
}
