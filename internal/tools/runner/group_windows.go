package runner

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// The Windows calls and values a job object needs. They are declared here
// because the standard library's syscall package doesn't have them.
var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	createJobObject          = kernel32.NewProc("CreateJobObjectW")
	setInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	terminateJobObject       = kernel32.NewProc("TerminateJobObject")
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x2000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
)

// extendedLimitInformation is JOBOBJECT_EXTENDED_LIMIT_INFORMATION.
type extendedLimitInformation struct {
	perProcessUserTimeLimit int64
	perJobUserTimeLimit     int64
	limitFlags              uint32
	minimumWorkingSetSize   uintptr
	maximumWorkingSetSize   uintptr
	activeProcessLimit      uint32
	affinity                uintptr
	priorityClass           uint32
	schedulingClass         uint32
	ioCounters              [6]uint64
	processMemoryLimit      uintptr
	jobMemoryLimit          uintptr
	peakProcessMemoryUsed   uintptr
	peakJobMemoryUsed       uintptr
}

// tree is a job object. Walking parent processes doesn't work here: Git Bash's
// shells break the chain, so taskkill /T leaves their children running. Everything
// a job's process starts joins the job, and because the job is set to kill on
// close, Windows ends it all even if the tool itself is killed outright.
type tree struct {
	job syscall.Handle
}

func newTree(*exec.Cmd) (*tree, error) {
	job, _, err := createJobObject.Call(0, 0)
	if job == 0 {
		return nil, fmt.Errorf("create job object: %w", err)
	}
	info := extendedLimitInformation{limitFlags: jobObjectLimitKillOnJobClose}
	ok, _, err := setInformationJobObject.Call(job, jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return nil, fmt.Errorf("configure job object: %w", err)
	}
	return &tree{job: syscall.Handle(job)}, nil
}

// attach puts the started process in the job. It can't be done before the
// process exists, but this runs far sooner than a new process can start another.
func (t *tree) attach(process *os.Process) error {
	handle, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(process.Pid))
	if err != nil {
		return fmt.Errorf("open process: %w", err)
	}
	defer syscall.CloseHandle(handle)
	if ok, _, err := assignProcessToJobObject.Call(uintptr(t.job), uintptr(handle)); ok == 0 {
		return fmt.Errorf("assign process to job object: %w", err)
	}
	return nil
}

// kill ends every process in the tree, at once.
func (t *tree) kill(*os.Process) error {
	if ok, _, err := terminateJobObject.Call(uintptr(t.job), 1); ok == 0 {
		return fmt.Errorf("terminate job object: %w", err)
	}
	return nil
}

// close releases the job, ending anything still in it. A second call does
// nothing, since the handle's number may by then belong to something else.
func (t *tree) close() {
	if t.job != 0 {
		_ = syscall.CloseHandle(t.job)
		t.job = 0
	}
}
