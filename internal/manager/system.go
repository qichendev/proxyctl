package manager

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"time"
)

func Command(path string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	return cmd.Run()
}

func Check(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, CorePath(), "check", "-c", path)
	PrepareChild(cmd)
	// Avoid printing potentially credential-bearing validation details.
	if err := cmd.Run(); err != nil {
		return errors.New("sing-box configuration check failed; configuration unchanged")
	}
	return nil
}

// EnsureConfig normalizes an existing config on disk if needed (e.g. migrating legacy
// config.json, initializing clash_api secret, or syncing routing mode/rules).
func EnsureConfig(path string) (Config, error) {
	if err := EnsureUserFiles(); err != nil {
		return Config{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := decode(raw, &c); err != nil {
		return Config{}, errors.New("invalid managed configuration JSON")
	}
	c, err = Normalize(c)
	if err != nil {
		return Config{}, err
	}
	data, err := Encode(c)
	if err != nil {
		return Config{}, err
	}
	if bytes.Equal(bytes.TrimSpace(raw), bytes.TrimSpace(data)) {
		return c, nil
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
	return HealthyTimeout(5 * time.Second)
}

func HealthyTimeout(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	if IsUserRuntime() {
		cfg, cfgErr := Load(ConfigPath())
		var lastObservedErr string
		for time.Now().Before(deadline) {
			st, ok := ControlHealth()
			if ok {
				if !st.CoreRunning && st.LastError != "" {
					return fmt.Errorf("sing-box failed to start: %s", EnrichStartupError(st.LastError))
				}
				if st.LastError != "" {
					lastObservedErr = st.LastError
				}
				if st.CoreRunning {
					c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", Port), 300*time.Millisecond)
					if err == nil {
						closeProbeNoTimeWait(c)
						// Verify proxyctl's own authenticated Clash API so another app on port 7890 cannot spoof readiness.
						if cfgErr != nil {
							return nil
						}
						if _, apiErr := CurrentNode(cfg); apiErr == nil {
							return nil
						}
					}
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
		if st, ok := ControlHealth(); ok && st.LastError != "" {
			return fmt.Errorf("sing-box failed to start: %s", EnrichStartupError(st.LastError))
		}
		if lastObservedErr != "" {
			return fmt.Errorf("sing-box failed to start: %s", EnrichStartupError(lastObservedErr))
		}
		return errors.New("service did not become ready; inspect 'proxyctl logs'")
	}

	for time.Now().Before(deadline) {
		active := IsDockerRuntime() || Query("is-active") == "active"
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
	b, err := os.ReadFile(ServePIDPath())
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0
	}
	if !ProcessAlive(pid) {
		return 0
	}
	return pid
}

// DockerManaged reports whether proxyctl serve is supervising sing-box in the container.
func DockerManaged() bool {
	if !IsDockerRuntime() {
		return false
	}
	if _, ok := ControlHealth(); ok {
		return true
	}
	return servePID() > 0
}

// SupervisorRunning reports whether a proxyctl serve supervisor is active.
func SupervisorRunning() bool {
	if _, ok := ControlHealth(); ok {
		return true
	}
	return IsDockerRuntime() && servePID() > 0
}

// ReloadSupervisor signals proxyctl serve to reload sing-box without restarting the container/process.
func ReloadSupervisor() error {
	if _, ok := ControlHealth(); ok {
		if err := ControlReload(); err != nil {
			return err
		}
		return Healthy()
	}
	pid := servePID()
	if pid == 0 {
		return errors.New("supervisor is not running")
	}
	if err := SignalHUP(pid); err != nil {
		return err
	}
	// Give the supervisor a brief moment to stop the old child before probing readiness.
	time.Sleep(300 * time.Millisecond)
	return Healthy()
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
	if IsDockerRuntime() || IsUserRuntime() {
		if SupervisorRunning() {
			if rErr := ReloadSupervisor(); rErr == nil {
				return false, nil
			}
		}
		return false, nil
	}
	if Query("is-active") != "active" {
		return false, nil
	}
	err = ServiceRestart(c.TunEnabled())
	return false, err
}

// Apply validates, atomically replaces config.json, and reloads sing-box (via control API /
// SIGHUP when supervised by proxyctl serve, or systemctl restart on systemd) with automatic
// rollback on failure.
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
	wasActive := (IsSystemdRuntime() && Query("is-active") == "active") || SupervisorRunning()
	if err = os.Rename(staged, path); err != nil {
		return err
	}
	if !wasActive {
		return nil
	}

	if IsDockerRuntime() || IsUserRuntime() {
		if err = ReloadSupervisor(); err == nil {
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
			rbErr = ReloadSupervisor()
		}
		if rbErr != nil {
			return fmt.Errorf("apply failed (%v), rollback failed (%v)", err, rbErr)
		}
		return fmt.Errorf("apply failed; previous configuration restored: %w", err)
	}

	err = ServiceRestart(c.TunEnabled())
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
		rbErr = ServiceRestart(false)
	}
	if rbErr != nil {
		return fmt.Errorf("apply failed (%v), rollback failed (%v)", err, rbErr)
	}
	return fmt.Errorf("apply failed; previous configuration restored: %w", err)
}

// ApplyTunChange applies a TUN enable/disable transition.
// In user runtime (macOS/Windows), enabling TUN on a running non-elevated supervisor
// cleanly stops it and requests on-demand elevation; disabling TUN cleanly drops back
// to an unprivileged user supervisor without requesting elevation.
func ApplyTunChange(path string, c Config, enable bool) (string, error) {
	if !IsUserRuntime() {
		if err := Apply(path, c); err != nil {
			return "", err
		}
		if enable {
			if IsDockerRuntime() && !DockerManaged() {
				return "TUN enabled in config. Restart the container to apply changes.", nil
			}
			return "TUN transparent proxy enabled", nil
		}
		if IsDockerRuntime() && !DockerManaged() {
			return "TUN disabled in config. Restart the container to apply changes.", nil
		}
		return "TUN transparent proxy disabled", nil
	}

	c, err := Normalize(c)
	if err != nil {
		return "", err
	}
	data, err := Encode(c)
	if err != nil {
		return "", err
	}
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	staged, err := Stage(path, data)
	if err != nil {
		return "", err
	}
	defer os.Remove(staged)
	if err = Check(staged); err != nil {
		return "", err
	}

	st, running := ControlHealth()
	if err = os.Rename(staged, path); err != nil {
		return "", err
	}
	if !running {
		if enable {
			return "TUN enabled in config. Run 'proxyctl start' (will request administrator privileges) to activate.", nil
		}
		return "TUN disabled in config.", nil
	}

	restoreOld := func(elevated bool) error {
		if old == nil {
			return errors.New("no previous configuration")
		}
		rb, rbErr := Stage(path, old)
		if rbErr != nil {
			return rbErr
		}
		defer os.Remove(rb)
		if rbErr = os.Rename(rb, path); rbErr != nil {
			return rbErr
		}
		return StartServe(elevated)
	}

	if enable {
		if st.Elevated {
			if err := ReloadSupervisor(); err != nil {
				_ = restoreOld(true)
				return "", fmt.Errorf("reload failed; previous configuration restored: %w", err)
			}
			return "TUN transparent proxy enabled", nil
		}
		// Transition from unprivileged user serve -> elevated serve on demand.
		if err := ServiceStop(); err != nil {
			_ = restoreOld(false)
			return "", fmt.Errorf("failed to stop user supervisor before elevation: %w", err)
		}
		if err := StartServe(true); err != nil {
			rbErr := restoreOld(false)
			if rbErr != nil {
				return "", fmt.Errorf("failed to start elevated TUN service (%v); rollback failed (%v)", err, rbErr)
			}
			return "", fmt.Errorf("failed to start elevated TUN service; restored user mode: %w", err)
		}
		return "TUN transparent proxy enabled (elevated)", nil
	}

	// Disabling TUN: if currently elevated, stop elevated supervisor and drop back to unprivileged user mode (no elevation needed).
	if st.Elevated {
		if err := ServiceStop(); err != nil {
			return "", fmt.Errorf("failed to stop elevated supervisor: %w", err)
		}
		if err := CheckPortsAvailable(c, false); errors.Is(err, ErrPortTimeWait) {
			fmt.Fprintln(os.Stderr, "proxyctl: waiting for OS to release port 7890 from elevated session (TIME_WAIT)...")
			waitDeadline := time.Now().Add(35 * time.Second)
			for time.Now().Before(waitDeadline) {
				if CheckPortsAvailable(c, false) == nil {
					break
				}
				time.Sleep(500 * time.Millisecond)
			}
		}
		if err := StartServe(false); err != nil {
			return "", fmt.Errorf("TUN disabled, failed to restart unprivileged service: %w", err)
		}
		return "TUN transparent proxy disabled (returned to user privileges)", nil
	}
	if err := ReloadSupervisor(); err != nil {
		return "", err
	}
	return "TUN transparent proxy disabled", nil
}

// TailLogFile prints the last n lines of path and optionally follows appended output.
func TailLogFile(path string, n int, follow bool) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintln(os.Stderr, "No log file yet (service has not been started).")
			return nil
		}
		return err
	}
	defer f.Close()

	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
	}
	for _, l := range lines {
		fmt.Println(l)
	}
	if !follow {
		return sc.Err()
	}

	sig := make(chan os.Signal, 1)
	NotifyTermSignals(sig)
	defer signal.Stop(sig)

	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			fmt.Print(line)
		}
		if err == nil {
			continue
		}
		if !errors.Is(err, io.EOF) {
			return err
		}
		select {
		case <-sig:
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
}
