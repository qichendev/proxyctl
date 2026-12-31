//go:build !windows

package manager

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func IsElevated() bool {
	return os.Geteuid() == 0
}

func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func SignalHUP(pid int) error {
	return syscall.Kill(pid, syscall.SIGHUP)
}

func PrepareDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func PrepareChild(cmd *exec.Cmd) {}

func StopChild(cmd *exec.Cmd, done <-chan error, timeout time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
		return
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
	}
}

func NotifyReloadSignals(ch chan<- os.Signal) {
	signal.Notify(ch, syscall.SIGHUP)
}

func NotifyTermSignals(ch chan<- os.Signal) {
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
}

// ChownToConfigOwner restores ownership to the invoking non-root user when running
// an elevated supervisor (e.g. macOS TUN mode via sudo) so normal CLI commands
// can still read .control.json and logs without sudo.
func ChownToConfigOwner(path string) {
	if !IsUserRuntime() || os.Geteuid() != 0 {
		return
	}
	if uidStr, gidStr := os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID"); uidStr != "" && gidStr != "" {
		uid, err1 := strconv.Atoi(uidStr)
		gid, err2 := strconv.Atoi(gidStr)
		if err1 == nil && err2 == nil && uid > 0 {
			_ = os.Chown(path, uid, gid)
			return
		}
	}
	if info, err := os.Stat(ConfigDir()); err == nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid > 0 {
			_ = os.Chown(path, int(st.Uid), int(st.Gid))
		}
	}
}
