//go:build windows

package manager

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const winRunKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

var (
	shell32           = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteW = shell32.NewProc("ShellExecuteW")
)

func CanManage() bool {
	return true
}

func Query(arg string) string {
	switch arg {
	case "is-enabled":
		cmd := exec.Command("reg.exe", "query", winRunKey, "/v", "proxyctl")
		PrepareChild(cmd)
		if err := cmd.Run(); err == nil {
			return "enabled"
		}
		return "disabled"
	default:
		if st, ok := ControlHealth(); ok {
			if st.CoreRunning {
				return "active"
			}
			return "failed"
		}
		return "inactive"
	}
}

func quoteWinArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			slashes++
			continue
		}
		if c == '"' {
			b.WriteString(strings.Repeat(`\`, slashes*2+1))
			b.WriteByte('"')
			slashes = 0
			continue
		}
		if slashes > 0 {
			b.WriteString(strings.Repeat(`\`, slashes))
			slashes = 0
		}
		b.WriteByte(c)
	}
	if slashes > 0 {
		b.WriteString(strings.Repeat(`\`, slashes*2))
	}
	b.WriteByte('"')
	return b.String()
}

func shellExecuteRunAs(exe string, args []string, cwd string) error {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quoteWinArg(a)
	}
	params := strings.Join(quoted, " ")

	verbPtr, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	exePtr, err := syscall.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	paramsPtr, err := syscall.UTF16PtrFromString(params)
	if err != nil {
		return err
	}
	cwdPtr, err := syscall.UTF16PtrFromString(cwd)
	if err != nil {
		return err
	}

	const swHide = 0
	r1, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(paramsPtr)),
		uintptr(unsafe.Pointer(cwdPtr)),
		swHide,
	)
	if r1 <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("UAC elevation failed or cancelled: %w", callErr)
		}
		return fmt.Errorf("UAC elevation failed or cancelled (code %d)", r1)
	}
	return nil
}

func StartServe(elevated bool) error {
	if err := EnsureUserFiles(); err != nil {
		return err
	}
	if cfg, err := Load(ConfigPath()); err == nil {
		if err := CheckPortsAvailable(cfg); err != nil {
			return err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	homeDir := ConfigDir()
	logPath := LogPath()
	args := []string{"serve", "--home", homeDir, "--log-file", logPath}

	if elevated && !IsElevated() {
		fmt.Fprintln(os.Stderr, "proxyctl: TUN mode requires administrator privileges; requesting UAC elevation...")
		if err := shellExecuteRunAs(exe, args, homeDir); err != nil {
			return err
		}
		if err := HealthyTimeout(25 * time.Second); err != nil {
			_ = ServiceStop()
			return err
		}
		return nil
	}

	cmd := exec.Command(exe, args...)
	cmd.Dir = homeDir
	PrepareDetached(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	if err := HealthyTimeout(10 * time.Second); err != nil {
		_ = ServiceStop()
		return err
	}
	return nil
}

func ServiceStart(tun bool) error {
	if st, ok := ControlHealth(); ok {
		if st.Elevated == tun && st.CoreRunning {
			return Healthy()
		}
		if err := ServiceStop(); err != nil {
			return err
		}
	}
	return StartServe(tun)
}

func ServiceStop() error {
	st, ok := ControlHealth()
	if !ok {
		return nil
	}
	if err := ControlStop(); err != nil {
		return err
	}
	deadline := time.Now().Add(15 * time.Second)
	stopped := false
	for time.Now().Before(deadline) {
		if _, alive := ControlHealth(); !alive && !ProcessAlive(st.PID) {
			stopped = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !stopped {
		return fmt.Errorf("supervisor PID %d did not stop within timeout", st.PID)
	}
	// Wait briefly for the OS kernel and sing-box child to finish releasing local ports.
	if cfg, err := Load(ConfigPath()); err == nil {
		portDeadline := time.Now().Add(5 * time.Second)
		var lastPortErr error
		for time.Now().Before(portDeadline) {
			lastPortErr = CheckPortsAvailable(cfg)
			if lastPortErr == nil {
				return nil
			}
			time.Sleep(150 * time.Millisecond)
		}
		if lastPortErr != nil {
			return fmt.Errorf("stopped PID %d, but port remained unavailable: %w", st.PID, lastPortErr)
		}
	}
	return nil
}

func ServiceRestart(tun bool) error {
	if err := ServiceStop(); err != nil {
		return err
	}
	return StartServe(tun)
}

func ServiceEnable() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	val := fmt.Sprintf("%s serve --home %s --log-file %s",
		quoteWinArg(exe), quoteWinArg(ConfigDir()), quoteWinArg(LogPath()))
	cmd := exec.Command("reg.exe", "add", winRunKey, "/v", "proxyctl", "/t", "REG_SZ", "/d", val, "/f")
	PrepareChild(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to enable login autostart: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func ServiceDisable() error {
	cmd := exec.Command("reg.exe", "delete", winRunKey, "/v", "proxyctl", "/f")
	PrepareChild(cmd)
	if err := cmd.Run(); err != nil {
		// Ignore error if registry value was already absent.
		if Query("is-enabled") == "disabled" {
			return nil
		}
		return err
	}
	return nil
}

func ServiceLogs(follow bool) error {
	return TailLogFile(LogPath(), 100, follow)
}

func CheckTunPrereqs() error {
	if _, err := os.Stat(CorePath()); err != nil {
		return fmt.Errorf("sing-box.exe not found at %s", CorePath())
	}
	return nil
}

func RunLifecycleScript(action string, args []string) error {
	base := BaseDir()
	script := filepath.Join(base, "current", "install.ps1")
	psArgs := []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File"}
	var extra []string
	switch action {
	case "update":
		extra = append(extra, "-Update")
	case "rollback":
		extra = append(extra, "-Rollback")
	case "uninstall":
		script = filepath.Join(base, "current", "uninstall.ps1")
	default:
		return fmt.Errorf("unknown lifecycle action: %s", action)
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--version":
			if i+1 < len(args) {
				extra = append(extra, "-Version", args[i+1])
				i++
			}
		case "--mirror":
			if i+1 < len(args) {
				extra = append(extra, "-Mirror", args[i+1])
				i++
			}
		case "--quiet":
			extra = append(extra, "-Quiet")
		case "--purge":
			extra = append(extra, "-Purge")
		default:
			extra = append(extra, args[i])
		}
	}
	if _, err := os.Stat(script); err != nil {
		return fmt.Errorf("lifecycle script not found at %s; reinstall using install.ps1", script)
	}
	if action == "uninstall" {
		// Copy uninstall.ps1 to temp and spawn asynchronously so proxyctl.exe exits first
		// and releases its Windows file lock before versions\ is removed.
		data, err := os.ReadFile(script)
		if err != nil {
			return err
		}
		tmpFile, err := os.CreateTemp("", "proxyctl-uninstall-*.ps1")
		if err != nil {
			return err
		}
		tmpScript := tmpFile.Name()
		if _, err := tmpFile.Write(data); err != nil {
			tmpFile.Close()
			os.Remove(tmpScript)
			return err
		}
		tmpFile.Close()
		psArgs = append(psArgs, tmpScript)
		psArgs = append(psArgs, extra...)
		psArgs = append(psArgs, "-WaitPid", fmt.Sprintf("%d", os.Getpid()), "-SelfDelete")
		cmd := exec.Command("powershell.exe", psArgs...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			os.Remove(tmpScript)
			return err
		}
		_ = cmd.Process.Release()
		return nil
	}
	psArgs = append(psArgs, script)
	psArgs = append(psArgs, extra...)
	cmd := exec.Command("powershell.exe", psArgs...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
