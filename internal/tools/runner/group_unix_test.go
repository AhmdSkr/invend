//go:build !windows

package runner

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestNewTreeGivesTheCommandItsOwnGroup(t *testing.T) {
	cmd, _ := startSleeper(t)

	group, err := syscall.Getpgid(cmd.Process.Pid)

	if err != nil {
		t.Fatalf("Getpgid() = %v", err)
	}
	if group != cmd.Process.Pid {
		t.Errorf("group = %d, want the command's own pid %d", group, cmd.Process.Pid)
	}
}

func TestKillReportsATreeThatHasGone(t *testing.T) {
	cmd, processes := startSleeper(t)
	if err := processes.kill(cmd.Process); err != nil {
		t.Fatalf("kill() = %v", err)
	}
	_ = cmd.Wait()

	if err := processes.kill(cmd.Process); !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("kill() = %v, want os.ErrProcessDone", err)
	}
}
