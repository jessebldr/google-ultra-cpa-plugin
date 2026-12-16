//go:build windows

package pibridge

import (
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

func configureChildProcess(_ *exec.Cmd) (func(), error) {
	return func() {}, nil
}

// postStartChildProcess binds the child node.exe to a kill-on-close Win32 Job Object so an abrupt
// CPA termination cannot leave an orphaned Node sidecar process behind on Windows.
func postStartChildProcess(cmd *exec.Cmd) (func(), error) {
	if cmd == nil || cmd.Process == nil {
		return func() {}, nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return func() {}, nil
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return func() {}, nil
	}
	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return func() {}, nil
	}
	defer windows.CloseHandle(procHandle)

	if err := windows.AssignProcessToJobObject(job, procHandle); err != nil {
		_ = windows.CloseHandle(job)
		return func() {}, nil
	}
	return func() { _ = windows.CloseHandle(job) }, nil
}
