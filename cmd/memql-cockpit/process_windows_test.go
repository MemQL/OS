package main

import "golang.org/x/sys/windows"

// runs is whether a program that a test started is still there, and end ends it.
func runs(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	still, _ := windows.WaitForSingleObject(h, 0)
	return still == uint32(windows.WAIT_TIMEOUT)
}

// end ends it at once only when a test is over. Before that a program on Windows
// ends by itself, as its folder says so.
func end(pid int, now bool) {
	if !now {
		return
	}
	if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
		_ = windows.TerminateProcess(h, 1)
		_ = windows.CloseHandle(h)
	}
}

// logout ends it as a logout does, which on Windows asks a program without a window nothing.
func logout(pid int) { end(pid, true) }
