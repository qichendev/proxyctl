//go:build windows

package manager

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
	"unsafe"
)

var (
	advapi32                = syscall.NewLazyDLL("advapi32.dll")
	procOpenProcessToken    = advapi32.NewProc("OpenProcessToken")
	procGetTokenInformation = advapi32.NewProc("GetTokenInformation")

	kernel32Proc           = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentProcess  = kernel32Proc.NewProc("GetCurrentProcess")
	procGenerateConsoleEvt = kernel32Proc.NewProc("GenerateConsoleCtrlEvent")
)

const (
	tokenQuery              = 0x0008
	tokenElevationInfoClass = 20
	createNoWindow          = 0x08000000
	createNewProcessGroup   = 0x00000200
	detachedProcess         = 0x00000008
	ctrlBreakEvent          = 1
)

type tokenElevation struct {
	TokenIsElevated uint32
}

func IsElevated() bool {
	hProc, _, _ := procGetCurrentProcess.Call()
	var token syscall.Handle
	r1, _, _ := procOpenProcessToken.Call(hProc, tokenQuery, uintptr(unsafe.Pointer(&token)))
	if r1 == 0 {
		return false
	}
	defer syscall.CloseHandle(token)

	var elev tokenElevation
	var outLen uint32
	r1, _, _ = procGetTokenInformation.Call(
		uintptr(token),
		tokenElevationInfoClass,
		uintptr(unsafe.Pointer(&elev)),
		uintptr(unsafe.Sizeof(elev)),
		uintptr(unsafe.Pointer(&outLen)),
	)
	if r1 == 0 {
		return false
	}
	return elev.TokenIsElevated != 0
}

func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func SignalHUP(pid int) error {
	return errors.New("SIGHUP is not supported on Windows")
}

func PrepareDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | createNewProcessGroup | detachedProcess,
	}
}

func PrepareChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | createNewProcessGroup,
	}
}

func StopChild(cmd *exec.Cmd, done <-chan error, timeout time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// Attempt graceful CTRL_BREAK_EVENT first when a console is shared so sing-box
	// can clean up Wintun/routes; if no console is attached (detached mode), kill immediately.
	r1, _, _ := procGenerateConsoleEvt.Call(ctrlBreakEvent, uintptr(cmd.Process.Pid))
	if r1 == 0 {
		_ = cmd.Process.Kill()
		<-done
		return
	}
	select {
	case <-done:
		return
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
	}
}

func NotifyReloadSignals(ch chan<- os.Signal) {}

func NotifyTermSignals(ch chan<- os.Signal) {
	signal.Notify(ch, os.Interrupt)
}

func ChownToConfigOwner(path string) {}
