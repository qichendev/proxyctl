//go:build linux

package manager

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func CanManage() bool {
	if IsDockerRuntime() {
		return os.Geteuid() == 10001 || os.Geteuid() == 0
	}
	if IsUserRuntime() {
		return true
	}
	return os.Geteuid() == 0
}

func Systemctl(args ...string) error {
	return Command("/usr/bin/systemctl", append(args, Unit)...)
}

func Query(arg string) string {
	if IsDockerRuntime() {
		if arg == "is-enabled" {
			return "managed by Docker"
		}
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", Port), time.Second)
		if err != nil {
			return "listener unavailable"
		}
		conn.Close()
		return "listening"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "/usr/bin/systemctl", arg, Unit).Output()
	for len(out) > 0 && (out[len(out)-1] == '\n' || out[len(out)-1] == '\r') {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return "unknown"
	}
	return string(out)
}

func ServiceStart(_ bool) error {
	if Query("is-active") != "active" {
		if cfg, err := Load(ConfigPath()); err == nil {
			if err := CheckPortsAvailable(cfg, IsElevated()); err != nil {
				return err
			}
		}
	}
	if err := Systemctl("start"); err != nil {
		return err
	}
	return Healthy()
}

func ServiceStop() error {
	return Systemctl("stop")
}

func ServiceRestart(_ bool) error {
	_ = Systemctl("reset-failed")
	if err := Systemctl("restart"); err != nil {
		return err
	}
	return Healthy()
}

func ServiceEnable() error {
	return Systemctl("enable")
}

func ServiceDisable() error {
	return Systemctl("disable")
}

func ServiceLogs(follow bool) error {
	args := []string{"-u", Unit, "-n", "100", "--no-pager"}
	if follow {
		args = append(args, "-f")
	}
	cmd := exec.Command("/usr/bin/journalctl", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func StartServe(_ bool) error {
	return errors.New("background serve is managed by systemd or Docker on Linux")
}

// CheckTunPrereqs verifies Linux/container prerequisites (/dev/net/tun and CAP_NET_ADMIN).
func CheckTunPrereqs() error {
	if _, err := os.Stat("/dev/net/tun"); err != nil {
		return errors.New("/dev/net/tun not found; start container with: --cap-add=NET_ADMIN --device=/dev/net/tun")
	}
	// Check bounding capability bit 12 (CAP_NET_ADMIN = 1 << 12 = 0x1000).
	b, err := os.ReadFile("/proc/self/status")
	if err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "CapBnd:") {
				hexStr := strings.TrimSpace(strings.TrimPrefix(line, "CapBnd:"))
				if v, err := strconv.ParseUint(hexStr, 16, 64); err == nil {
					if v&(1<<12) == 0 {
						return errors.New("CAP_NET_ADMIN capability missing; start container with: --cap-add=NET_ADMIN --device=/dev/net/tun")
					}
				}
				break
			}
		}
	}
	if IsDockerRuntime() && os.Geteuid() != 0 {
		if _, err := os.Stat(TunCorePath()); err != nil {
			return errors.New("tun-capable sing-box binary missing; rebuild container image or run as root")
		}
	}
	return nil
}

func RunLifecycleScript(action string, args []string) error {
	if os.Geteuid() != 0 {
		return errors.New("this operation requires sudo")
	}
	path := "/opt/proxyctl/current/install.sh"
	var a []string
	switch action {
	case "update":
		a = append([]string{"--update"}, args...)
	case "rollback":
		a = append([]string{"--rollback"}, args...)
	case "uninstall":
		path = "/opt/proxyctl/current/uninstall.sh"
		a = args
	default:
		return fmt.Errorf("unknown lifecycle action: %s", action)
	}
	cmd := exec.Command("/bin/bash", append([]string{path}, a...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
