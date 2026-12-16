//go:build !linux && !windows

package pibridge

import "os/exec"

func configureChildProcess(_ *exec.Cmd) (func(), error) {
	return func() {}, nil
}

func postStartChildProcess(_ *exec.Cmd) (func(), error) {
	return func() {}, nil
}
