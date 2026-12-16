//go:build windows

package pilogin

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procUpdateProcThreadAttribute = windows.NewLazySystemDLL("kernel32.dll").NewProc("UpdateProcThreadAttribute")

type windowsPTYProcess struct {
	hpc       windows.Handle
	proc      windows.Handle
	thread    windows.Handle
	hostInW   *os.File
	hostOutR  *os.File
	closeOnce sync.Once
	exitCode  int
	waitErr   error
	done      chan struct{}
}

func startPTYCommand(binary string, args []string, env []string) (ptyProcess, error) {
	ptyInR, hostInW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create ConPTY input pipe: %w", err)
	}
	hostOutR, ptyOutW, err := os.Pipe()
	if err != nil {
		_ = ptyInR.Close()
		_ = hostInW.Close()
		return nil, fmt.Errorf("create ConPTY output pipe: %w", err)
	}

	var hpc windows.Handle
	err = windows.CreatePseudoConsole(
		windows.Coord{X: 160, Y: 40},
		windows.Handle(ptyInR.Fd()),
		windows.Handle(ptyOutW.Fd()),
		0,
		&hpc,
	)
	_ = ptyInR.Close()
	_ = ptyOutW.Close()
	if err != nil {
		_ = hostInW.Close()
		_ = hostOutR.Close()
		return nil, fmt.Errorf("CreatePseudoConsole: %w", err)
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		windows.ClosePseudoConsole(hpc)
		_ = hostInW.Close()
		_ = hostOutR.Close()
		return nil, fmt.Errorf("NewProcThreadAttributeList: %w", err)
	}
	defer attrList.Delete()

	// Win32 UpdateProcThreadAttribute expects the HPCON handle value itself as lpValue for
	// PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE; calling the proc with uintptr(hpc) avoids converting
	// an OS handle integer through unsafe.Pointer.
	r1, _, e1 := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(attrList.List())),
		0,
		uintptr(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE),
		uintptr(hpc),
		unsafe.Sizeof(hpc),
		0,
		0,
	)
	if r1 == 0 {
		windows.ClosePseudoConsole(hpc)
		_ = hostInW.Close()
		_ = hostOutR.Close()
		return nil, fmt.Errorf("UpdateProcThreadAttribute(PSEUDOCONSOLE): %w", e1)
	}

	exe, finalArgs := resolveCommand(binary, args)
	resolvedExe, lookErr := exec.LookPath(exe)
	if lookErr == nil && resolvedExe != "" {
		exe = resolvedExe
	}
	lower := strings.ToLower(exe)
	var cmdSlice []string
	if strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
		comspec := os.Getenv("COMSPEC")
		if comspec == "" {
			comspec = "cmd.exe"
		}
		cmdSlice = append([]string{comspec, "/c", exe}, finalArgs...)
	} else {
		cmdSlice = append([]string{exe}, finalArgs...)
	}

	cmdLine16, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(cmdSlice))
	if err != nil {
		windows.ClosePseudoConsole(hpc)
		_ = hostInW.Close()
		_ = hostOutR.Close()
		return nil, err
	}

	var envPtr *uint16
	if len(env) > 0 {
		envBlock := encodeUTF16EnvBlock(env)
		envPtr = &envBlock[0]
	}

	si := &windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb: uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
		},
		ProcThreadAttributeList: attrList.List(),
	}
	pi := new(windows.ProcessInformation)
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_DEFAULT_ERROR_MODE)
	if err := windows.CreateProcess(nil, cmdLine16, nil, nil, false, flags, envPtr, nil, &si.StartupInfo, pi); err != nil {
		windows.ClosePseudoConsole(hpc)
		_ = hostInW.Close()
		_ = hostOutR.Close()
		return nil, fmt.Errorf("CreateProcess: %w", err)
	}

	p := &windowsPTYProcess{
		hpc:      hpc,
		proc:     pi.Process,
		thread:   pi.Thread,
		hostInW:  hostInW,
		hostOutR: hostOutR,
		done:     make(chan struct{}),
	}
	go p.await()
	return p, nil
}

func encodeUTF16EnvBlock(env []string) []uint16 {
	var joined strings.Builder
	for _, entry := range env {
		if entry == "" || strings.IndexByte(entry, 0) >= 0 {
			continue
		}
		joined.WriteString(entry)
		joined.WriteByte(0)
	}
	joined.WriteByte(0)
	return utf16.Encode([]rune(joined.String()))
}

func (p *windowsPTYProcess) await() {
	_, err := windows.WaitForSingleObject(p.proc, windows.INFINITE)
	var code uint32
	if getErr := windows.GetExitCodeProcess(p.proc, &code); getErr == nil {
		p.exitCode = int(code)
	} else {
		p.exitCode = 1
		if err == nil {
			err = getErr
		}
	}
	p.waitErr = err
	close(p.done)
}

func (p *windowsPTYProcess) Read(buf []byte) (int, error) {
	return p.hostOutR.Read(buf)
}

func (p *windowsPTYProcess) Write(buf []byte) (int, error) {
	return p.hostInW.Write(buf)
}

func (p *windowsPTYProcess) Wait() (int, error) {
	<-p.done
	return p.exitCode, p.waitErr
}

func (p *windowsPTYProcess) Done() <-chan struct{} {
	return p.done
}

func (p *windowsPTYProcess) Terminate() error {
	select {
	case <-p.done:
		return nil
	default:
	}
	_ = windows.TerminateProcess(p.proc, 1)
	<-p.done
	return nil
}

func (p *windowsPTYProcess) Close() error {
	p.closeOnce.Do(func() {
		_ = p.Terminate()
		windows.ClosePseudoConsole(p.hpc)
		_ = p.hostInW.Close()
		_ = p.hostOutR.Close()
		_ = windows.CloseHandle(p.thread)
		_ = windows.CloseHandle(p.proc)
	})
	return nil
}
