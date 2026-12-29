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
	"syscall"
	"time"
)

const (
	Unit         = "proxyctl.service"
	LockPath     = "/run/proxyctl/operation.lock"
	ServePIDPath = "/etc/proxyctl/.serve.pid"
)

// Set at link time only in the container image.
var Runtime = "systemd"

func CanManage() bool {
	if Runtime == "docker" {
		return os.Geteuid() == 10001 || os.Geteuid() == 0
	}
	return os.Geteuid() == 0
}

func Lock() (func(), error) {
	if !CanManage() {
		return nil, errors.New("use the proxyctl image user or sudo on the host")
	}
	path := LockPath
	if Runtime == "docker" {
		path = "/etc/proxyctl/.operation.lock"
	} else {
		if err := os.Mkdir("/run/proxyctl", 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
	}
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another proxyctl operation is running")
	}
	return func() { syscall.Flock(fd, syscall.LOCK_UN); f.Close() }, nil
}

func Command(path string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	return cmd.Run()
}

func Systemctl(args ...string) error {
	return Command("/usr/bin/systemctl", append(args, Unit)...)
}

func Query(arg string) string {
	if Runtime == "docker" {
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

func Check(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Avoid printing potentially credential-bearing validation details.
	if err := exec.CommandContext(ctx, CorePath, "check", "-c", path).Run(); err != nil {
		return errors.New("sing-box configuration check failed; configuration unchanged")
	}
	return nil
}

// EnsureConfig normalizes an existing config on disk if needed (e.g. migrating legacy
// config.json or initializing a per-instance clash_api secret on first startup).
func EnsureConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := decode(raw, &c); err != nil {
		return Config{}, errors.New("invalid managed configuration JSON")
	}
	needsWrite := c.selector() == nil || c.APISecret() == ""
	c, err = Normalize(c)
	if err != nil {
		return Config{}, err
	}
	if !needsWrite {
		return c, nil
	}
	data, err := Encode(c)
	if err != nil {
		return Config{}, err
	}
	staged, err := Stage(path, data)
	if err != nil {
		return Config{}, err
	}
	defer os.Remove(staged)
	if err := Check(staged); err != nil {
		return Config{}, err
	}
	if err := os.Rename(staged, path); err != nil {
		return Config{}, err
	}
	return c, nil
}

func Healthy() error {
	for i := 0; i < 25; i++ {
		active := Runtime == "docker" || Query("is-active") == "active"
		if active {
			c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", Port), 300*time.Millisecond)
			if err == nil {
				c.Close()
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("service did not become ready; inspect proxyctl logs")
}

func servePID() int {
	b, err := os.ReadFile(ServePIDPath)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return 0
	}
	return pid
}

// DockerManaged reports whether proxyctl serve is supervising sing-box in the container.
func DockerManaged() bool {
	return Runtime == "docker" && servePID() > 0
}

// ReloadDocker signals proxyctl serve to reload sing-box without restarting the container.
func ReloadDocker() error {
	pid := servePID()
	if pid == 0 {
		return errors.New("container supervisor is not running")
	}
	if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
		return err
	}
	// Give the supervisor a brief moment to stop the old child before probing readiness.
	time.Sleep(300 * time.Millisecond)
	return Healthy()
}

// CheckTunPrereqs verifies container prerequisites (/dev/net/tun and CAP_NET_ADMIN).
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
	if Runtime == "docker" && os.Geteuid() != 0 {
		if _, err := os.Stat(TunCorePath); err != nil {
			return errors.New("tun-capable sing-box binary missing; rebuild container image or run as root")
		}
	}
	return nil
}

// ApplyHotSwitch writes the updated selected node to disk and hot-switches the running
// sing-box selector via Clash API without restarting the process.
// Returns (hotSwitched, error).
func ApplyHotSwitch(path string, c Config, tag string) (bool, error) {
	c, err := Normalize(c)
	if err != nil {
		return false, err
	}
	data, err := Encode(c)
	if err != nil {
		return false, err
	}
	staged, err := Stage(path, data)
	if err != nil {
		return false, err
	}
	defer os.Remove(staged)
	if err = Check(staged); err != nil {
		return false, err
	}
	if err = os.Rename(staged, path); err != nil {
		return false, err
	}

	if err = SelectNode(c, tag); err == nil {
		return true, nil
	}

	// Fallback if running sing-box has not loaded clash_api yet (e.g. upgrading legacy config).
	if Runtime == "docker" {
		if DockerManaged() {
			if rErr := ReloadDocker(); rErr == nil {
				return false, nil
			}
		}
		return false, nil
	}
	if Query("is-active") != "active" {
		return false, nil
	}
	if err = Systemctl("restart"); err == nil {
		err = Healthy()
	}
	return false, err
}

// Apply validates, atomically replaces config.json, and reloads sing-box (via SIGHUP in Docker
// when supervised by proxyctl serve, or systemctl restart on systemd) with automatic rollback on failure.
func Apply(path string, c Config) error {
	c, err := Normalize(c)
	if err != nil {
		return err
	}
	data, err := Encode(c)
	if err != nil {
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	staged, err := Stage(path, data)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	if err = Check(staged); err != nil {
		return err
	}
	wasActive := (Runtime != "docker" && Query("is-active") == "active") || DockerManaged()
	if err = os.Rename(staged, path); err != nil {
		return err
	}
	if !wasActive {
		return nil
	}

	if Runtime == "docker" {
		if err = ReloadDocker(); err == nil {
			return nil
		}
		if old == nil {
			return fmt.Errorf("reload failed, no previous configuration: %w", err)
		}
		rollback, rbErr := Stage(path, old)
		if rbErr == nil {
			defer os.Remove(rollback)
			rbErr = os.Rename(rollback, path)
		}
		if rbErr == nil {
			rbErr = ReloadDocker()
		}
		if rbErr != nil {
			return fmt.Errorf("apply failed (%v), rollback failed (%v)", err, rbErr)
		}
		return fmt.Errorf("apply failed; previous configuration restored: %w", err)
	}

	if err = Systemctl("restart"); err == nil {
		err = Healthy()
	}
	if err == nil {
		return nil
	}
	// Preserve the prior configuration and attempt to restore service.
	if old == nil {
		return fmt.Errorf("restart failed, no previous configuration: %w", err)
	}
	rollback, rbErr := Stage(path, old)
	if rbErr == nil {
		defer os.Remove(rollback)
		rbErr = os.Rename(rollback, path)
	}
	if rbErr == nil {
		_ = Systemctl("reset-failed")
		rbErr = Systemctl("restart")
	}
	if rbErr == nil {
		rbErr = Healthy()
	}
	if rbErr != nil {
		return fmt.Errorf("apply failed (%v), rollback failed (%v)", err, rbErr)
	}
	return fmt.Errorf("apply failed; previous configuration restored: %w", err)
}
