// Command checkcommits checks every commit on the branch rather than only the
// tip, because CI sees only main and a broken middle commit would otherwise go
// unnoticed. Commits are checked as committed: uncommitted changes are not part
// of a run.
//
// Usage: go run ./internal/tools/checkcommits [base]
//
// It walks base..HEAD. Without a base it walks what main doesn't have yet, or
// the whole history where there is no main.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/tools/runner"
)

const logPath = "dist/check-commits.log"

// removeLimit bounds the cleanup, which can't use the run's context because a
// Ctrl+C has already cancelled that by the time it is needed.
const removeLimit = time.Minute

// Windows refuses to delete a file for a moment after the process holding it has
// ended, so removal gets a few tries.
const (
	removeTries = 10
	removeWait  = 500 * time.Millisecond
)

func main() {
	os.Exit(runner.Main(logPath, func(ctx context.Context, root string, out io.Writer) error {
		base, err := baseFrom(os.Args[1:])
		if err != nil {
			return err
		}
		return checkAll(ctx, root, "", base, out)
	}))
}

func baseFrom(args []string) (string, error) {
	switch len(args) {
	case 0:
		return "", nil
	case 1:
		return args[0], nil
	default:
		return "", fmt.Errorf("unexpected argument %q: usage is checkcommits [base]", args[1])
	}
}

type commit struct {
	sha     string
	short   string
	subject string
}

// checkAll checks each commit in turn in a throwaway worktree, stopping at the
// first failure. The worktree lives in a new directory under tempRoot, or the
// system's temporary directory if tempRoot is empty, and is gone when it returns,
// however the run ended, so that no stale worktree stays registered in the
// repository.
func checkAll(ctx context.Context, root, tempRoot, base string, out io.Writer) (err error) {
	revisions, err := revisionRange(ctx, root, base)
	if err != nil {
		return err
	}
	commits, err := listCommits(ctx, root, revisions)
	if err != nil {
		return err
	}
	if len(commits) == 0 {
		fmt.Fprintln(out, "No commits in", revisions)
		return nil
	}

	worktree, err := os.MkdirTemp(tempRoot, "invend-check-commits-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, removeWorktree(root, worktree)) }()

	if err := runner.Run(ctx, out, root, "git", "worktree", "add", "--quiet", "--detach", worktree, "HEAD"); err != nil {
		return err
	}

	for i, c := range commits {
		place := fmt.Sprintf("[%d/%d]", i+1, len(commits))
		fmt.Fprintln(out, place, c.short, c.subject)
		if err := checkCommit(ctx, worktree, c.sha, out); err != nil {
			return fmt.Errorf("at %s %s: %w", place, c.sha, err)
		}
	}
	fmt.Fprintf(out, "All %d commits passed\n", len(commits))
	return nil
}

func revisionRange(ctx context.Context, root, base string) (string, error) {
	if base != "" {
		return base + "..HEAD", nil
	}
	// Only a failed lookup means there is no main, and git says that with exit
	// 1 and no output. Any other failure surfaces from the listing that follows.
	if _, err := runner.Output(ctx, root, "git", "rev-parse", "--quiet", "--verify", "refs/heads/main"); err != nil {
		return "HEAD", nil
	}
	return "main..HEAD", nil
}

// listCommits returns revisions oldest first, the order they were built on each
// other. The fields are split on NUL because a subject can hold anything else.
func listCommits(ctx context.Context, root, revisions string) ([]commit, error) {
	listing, err := runner.Output(ctx, root, "git", "log", "--reverse", "--topo-order", "--format=%H%x00%h%x00%s", revisions, "--")
	if err != nil {
		return nil, err
	}
	if listing == "" {
		return nil, nil
	}
	var commits []commit
	for line := range strings.SplitSeq(listing, "\n") {
		fields := strings.SplitN(strings.TrimSuffix(line, "\r"), "\x00", 3)
		if len(fields) != 3 {
			return nil, fmt.Errorf("unexpected git log line %q", line)
		}
		commits = append(commits, commit{sha: fields[0], short: fields[1], subject: fields[2]})
	}
	return commits, nil
}

// checkCommit runs the check the commit itself carries, because that is what
// passing meant when it was made. Only its core step: the others are too slow to
// repeat for every commit. A check.sh from before the steps ignores the argument.
func checkCommit(ctx context.Context, worktree, sha string, out io.Writer) error {
	if err := runner.Run(ctx, out, worktree, "git", "checkout", "--quiet", "--force", "--detach", sha); err != nil {
		return err
	}
	// Output left by the previous commit must not stand in for this one's.
	if err := runner.Run(ctx, out, worktree, "git", "clean", "-ffdxq"); err != nil {
		return err
	}

	if _, err := os.Stat(filepath.Join(worktree, "scripts", "check.sh")); err == nil {
		return runner.Run(ctx, out, worktree, "sh", "scripts/check.sh", "core")
	}
	fmt.Fprintln(out, "no scripts/check.sh here, running build, vet and test")
	for _, args := range [][]string{{"build", "./..."}, {"vet", "./..."}, {"test", "-count=1", "./..."}} {
		if err := runner.Run(ctx, out, worktree, "go", args...); err != nil {
			return err
		}
	}
	return nil
}

// removeWorktree deletes the directory and its registration. A worktree that was
// only half created is not one git will remove, so the directory is deleted
// directly either way and prune then drops whatever git still lists.
func removeWorktree(root, worktree string) error {
	ctx, cancel := context.WithTimeout(context.Background(), removeLimit)
	defer cancel()

	// Its failure needs no report: the deletion below decides the outcome.
	_ = runner.Run(ctx, io.Discard, root, "git", "worktree", "remove", "--force", worktree)
	var removed error
	for range removeTries {
		if removed = os.RemoveAll(worktree); removed == nil {
			break
		}
		time.Sleep(removeWait)
	}
	return errors.Join(removed, runner.Run(ctx, io.Discard, root, "git", "worktree", "prune"))
}
