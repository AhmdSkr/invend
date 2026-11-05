package runner

import (
	"os/exec"
	"testing"
	"time"
)

func assertExits(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(stopLimit):
		t.Fatal("the process outlived its tree")
	}
}

func TestKillEndsTheTree(t *testing.T) {
	cmd, processes := startSleeper(t)

	if err := processes.kill(cmd.Process); err != nil {
		t.Fatalf("kill() = %v", err)
	}

	assertExits(t, cmd)
}

// TestCloseEndsWhatIsLeft is what keeps a tree from outliving a tool that is
// killed outright, when only Windows is left to close the job.
func TestCloseEndsWhatIsLeft(t *testing.T) {
	cmd, processes := startSleeper(t)

	processes.close()

	assertExits(t, cmd)
}
