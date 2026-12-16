//go:build darwin

package pilogin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type darwinPTYProcess struct {
	master   *os.File
	cmd      *exec.Cmd
	exitCode int
	waitErr  error
	done     chan struct{}
}

func startPTYCommand(binary string, args []string, env []string) (ptyProcess, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	fd := int(master.Fd())
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
		_ = master.Close()
		return nil, fmt.Errorf("TIOCPTYGRANT: %w", err)
	}
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
		_ = master.Close()
		return nil, fmt.Errorf("TIOCPTYUNLK: %w", err)
	}
	var nameBuf [128]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&nameBuf[0]))); errno != 0 {
		_ = master.Close()
		return nil, fmt.Errorf("TIOCPTYGNAME: %w", errno)
	}
	nul := bytes.IndexByte(nameBuf[:], 0)
	if nul <= 0 {
		_ = master.Close()
		return nil, errors.New("TIOCPTYGNAME returned empty slave path")
	}
	slavePath := string(nameBuf[:nul])
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		return nil, fmt.Errorf("open %s: %w", slavePath, err)
	}
	_ = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 160})

	exe, finalArgs := resolveCommand(binary, args)
	cmd := exec.Command(exe, finalArgs...)
	cmd.Env = env
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, err
	}
	_ = slave.Close()

	p := &darwinPTYProcess{
		master: master,
		cmd:    cmd,
		done:   make(chan struct{}),
	}
	go p.await()
	return p, nil
}

func (p *darwinPTYProcess) await() {
	err := p.cmd.Wait()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = 1
		}
	}
	p.exitCode = code
	p.waitErr = err
	close(p.done)
}

func (p *darwinPTYProcess) Read(buf []byte) (int, error) {
	n, err := p.master.Read(buf)
	if err != nil && errors.Is(err, syscall.EIO) {
		if n > 0 {
			return n, nil
		}
		return 0, io.EOF
	}
	return n, err
}

func (p *darwinPTYProcess) Write(buf []byte) (int, error) {
	return p.master.Write(buf)
}

func (p *darwinPTYProcess) Wait() (int, error) {
	<-p.done
	return p.exitCode, p.waitErr
}

func (p *darwinPTYProcess) Done() <-chan struct{} {
	return p.done
}

func (p *darwinPTYProcess) Terminate() error {
	select {
	case <-p.done:
		return nil
	default:
	}
	if p.cmd.Process == nil {
		return nil
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
		return nil
	case <-time.After(2 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
		return nil
	}
}

func (p *darwinPTYProcess) Close() error {
	_ = p.Terminate()
	return p.master.Close()
}
