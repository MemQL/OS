package setup

import (
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tether keeps a program that this one starts from opening a window.
func tether(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// hold puts the program, and whatever it starts, into a job that ends with this
// program, however this one ends.
func hold(p *os.Process) (release func()) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return func() {}
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err == nil {
		var h windows.Handle
		if h, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(p.Pid)); err == nil {
			err = windows.AssignProcessToJobObject(job, h)
			_ = windows.CloseHandle(h)
		}
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return func() {}
	}
	return func() { _ = windows.CloseHandle(job) }
}

// Windows has no polite way to end a program without a window.
func stop(p *os.Process) { _ = p.Kill() }

// start opens an app of the person's as a click would, in front of them or not.
func start(app string, inFront bool) error {
	open, _ := windows.UTF16PtrFromString("open")
	name, err := windows.UTF16PtrFromString(app)
	if err != nil {
		return err
	}
	how := int32(windows.SW_SHOWMINNOACTIVE)
	if inFront {
		how = windows.SW_SHOWNORMAL
	}
	return windows.ShellExecute(0, open, name, nil, nil, how)
}

// booted is when this machine started.
var booted = func() time.Time { return time.Now().Add(-windows.DurationSinceBoot()) }
