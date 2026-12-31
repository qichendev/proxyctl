//go:build darwin

package manager

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const darwinLaunchAgentLabel = "dev.qichen.proxyctl"

func CanManage() bool {
	return true
}

func darwinPlistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot determine home directory")
	}
	return filepath.Join(home, "Library", "LaunchAgents", darwinLaunchAgentLabel+".plist"), nil
}

func Query(arg string) string {
	switch arg {
	case "is-enabled":
		p, err := darwinPlistPath()
		if err != nil {
			return "unknown"
		}
		if _, err := os.Stat(p); err == nil {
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

	if elevated && !IsElevated() {
		fmt.Fprintln(os.Stderr, "proxyctl: TUN mode requires administrator privileges; requesting elevation via sudo...")
		cmd := exec.Command(
			"/usr/bin/sudo",
			"PROXYCTL_HOME="+homeDir,
			exe, "serve", "--daemon", "--home", homeDir, "--log-file", logPath,
		)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("administrator elevation failed or cancelled: %w", err)
		}
		if err := HealthyTimeout(20 * time.Second); err != nil {
			_ = ServiceStop()
			return err
		}
		return nil
	}

	cmd := exec.Command(exe, "serve", "--home", homeDir, "--log-file", logPath)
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
	// Wait longer than legacy 10s StopChild timeout so upgrades from older versions
	// cleanly finish tearing down TUN and releasing port 7890 before restarting.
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

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
	return r.Replace(s)
}

func ServiceEnable() error {
	plistPath, err := darwinPlistPath()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0755); err != nil {
		return err
	}
	content := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>serve</string>
		<string>--home</string>
		<string>%s</string>
		<string>--log-file</string>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
</dict>
</plist>
`, darwinLaunchAgentLabel, xmlEscape(exe), xmlEscape(ConfigDir()), xmlEscape(LogPath()))
	return os.WriteFile(plistPath, []byte(content), 0644)
}

func ServiceDisable() error {
	plistPath, err := darwinPlistPath()
	if err != nil {
		return err
	}
	uid := fmt.Sprintf("gui/%d/%s", os.Getuid(), darwinLaunchAgentLabel)
	_ = exec.Command("/bin/launchctl", "bootout", uid).Run()
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func ServiceLogs(follow bool) error {
	return TailLogFile(LogPath(), 100, follow)
}

func CheckTunPrereqs() error {
	if _, err := os.Stat(CorePath()); err != nil {
		return fmt.Errorf("sing-box binary not found at %s", CorePath())
	}
	return nil
}

func RunLifecycleScript(action string, args []string) error {
	base := BaseDir()
	path := filepath.Join(base, "current", "install.sh")
	var a []string
	switch action {
	case "update":
		a = append([]string{"--update"}, args...)
	case "rollback":
		a = append([]string{"--rollback"}, args...)
	case "uninstall":
		path = filepath.Join(base, "current", "uninstall.sh")
		a = args
	default:
		return fmt.Errorf("unknown lifecycle action: %s", action)
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("lifecycle script not found at %s; reinstall using install.sh", path)
	}
	cmd := exec.Command("/bin/bash", append([]string{path}, a...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
