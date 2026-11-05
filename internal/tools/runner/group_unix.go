//go:build !windows

package runner

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// tree is a process group, which is what lets everything a command started be
// ended together. It holds nothing because a group is named after the process
// leading it.
type tree struct{}

// newTree gives the command a group of its own. That also means a terminal's
// Ctrl+C no longer reaches the command directly, so the tool's own stop has to.
func newTree(cmd *exec.Cmd) (*tree, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &tree{}, nil
}

// attach has nothing to do: the group formed as the process started.
func (*tree) attach(*os.Process) error { return nil }

// kill ends every process in the tree, at once.
func (*tree) kill(leader *os.Process) error {
	err := syscall.Kill(-leader.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

// close has nothing to release: a group ends with its last process.
func (*tree) close() {}
