//go:build linux

package pibridge

import (
	"os/exec"
	"syscall"
)

func configureChildProcess(cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Pdeathsig: syscall.SIGTERM,
	}
	return func() {}, nil
}

func postStartChildProcess(_ *exec.Cmd) (func(), error) {
	return func() {}, nil
}
