package manager

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const Unit = "proxyctl.service"

// Runtime selects lifecycle backend:
//   - "systemd": Linux host systemd service (default on Linux)
//   - "docker":  Container supervisor (set at link time in Dockerfile via -X)
//   - "user":    Desktop user-level runtime (default on macOS and Windows)
// Declared without an initializer so Go's linker -X flag takes effect before init().
var Runtime string

func init() {
	if Runtime == "" {
		Runtime = defaultRuntime()
	}
}

var homeOverride string

func defaultRuntime() string {
	switch runtime.GOOS {
	case "darwin", "windows":
		return "user"
	default:
		return "systemd"
	}
}

// SetHomeDir overrides the user data directory (used when spawning elevated workers).
func SetHomeDir(dir string) {
	homeOverride = strings.TrimSpace(dir)
}

func IsDockerRuntime() bool  { return Runtime == "docker" }
func IsSystemdRuntime() bool { return Runtime == "systemd" }
func IsUserRuntime() bool    { return Runtime == "user" }

func userHomeBase() string {
	if homeOverride != "" {
		return homeOverride
	}
	if env := strings.TrimSpace(os.Getenv("PROXYCTL_HOME")); env != "" {
		return env
	}
	switch runtime.GOOS {
	case "windows":
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			return filepath.Join(local, "proxyctl")
		}
		if dir, err := os.UserConfigDir(); err == nil && dir != "" {
			return filepath.Join(dir, "proxyctl")
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, "Library", "Application Support", "proxyctl")
		}
	default:
		if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
			return filepath.Join(xdg, "proxyctl")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".local", "share", "proxyctl")
		}
	}
	return filepath.Join(".", ".proxyctl")
}

func BaseDir() string {
	if IsUserRuntime() {
		return userHomeBase()
	}
	return "/opt/proxyctl"
}

func ConfigDir() string {
	if IsUserRuntime() {
		return userHomeBase()
	}
	return "/etc/proxyctl"
}

func ConfigPath() string {
	return filepath.Join(ConfigDir(), "config.json")
}

func SourcePath() string {
	return filepath.Join(ConfigDir(), "subscriptions.json")
}

func RulesConfigPath() string {
	return filepath.Join(ConfigDir(), "rules.json")
}

// RulesDir holds local compiled sing-box .srs rule-set files.
// On Linux systemd, /opt/proxyctl/rules (0755) is used so DynamicUser=yes can read them.
func RulesDir() string {
	if IsSystemdRuntime() {
		return filepath.Join(BaseDir(), "rules")
	}
	return filepath.Join(ConfigDir(), "rules")
}

func GeositeCNPath() string {
	return filepath.Join(RulesDir(), "geosite-cn.srs")
}

func GeoipCNPath() string {
	return filepath.Join(RulesDir(), "geoip-cn.srs")
}

func ServePIDPath() string {
	return filepath.Join(ConfigDir(), ".serve.pid")
}

func ControlPath() string {
	return filepath.Join(ConfigDir(), ".control.json")
}

func LogPath() string {
	return filepath.Join(ConfigDir(), "proxyctl.log")
}

func LockPath() string {
	if IsSystemdRuntime() {
		return "/run/proxyctl/operation.lock"
	}
	return filepath.Join(ConfigDir(), ".operation.lock")
}

func CorePath() string {
	if !IsUserRuntime() {
		return "/opt/proxyctl/current/sing-box"
	}
	binName := "sing-box"
	if runtime.GOOS == "windows" {
		binName = "sing-box.exe"
	}
	// 1. Prefer sing-box colocated with the running proxyctl binary.
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		candidate := filepath.Join(filepath.Dir(exe), binName)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	// 2. Managed current version directory.
	managed := filepath.Join(BaseDir(), "current", binName)
	if info, err := os.Stat(managed); err == nil && !info.IsDir() {
		return managed
	}
	// 3. Fallback to PATH (e.g., Homebrew / Scoop / manual install).
	if found, err := exec.LookPath(binName); err == nil {
		return found
	}
	return managed
}

func TunCorePath() string {
	if IsDockerRuntime() {
		return "/opt/proxyctl/current/sing-box-tun"
	}
	return CorePath()
}

// EnsureUserFiles initializes the user data directory and default config on first use.
func EnsureUserFiles() error {
	if !IsUserRuntime() {
		return nil
	}
	if err := os.MkdirAll(ConfigDir(), 0700); err != nil {
		return err
	}
	cfgPath := ConfigPath()
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		c, err := Normalize(DefaultConfig())
		if err != nil {
			return err
		}
		data, err := Encode(c)
		if err != nil {
			return err
		}
		staged, err := Stage(cfgPath, data)
		if err != nil {
			return err
		}
		defer os.Remove(staged)
		if err := os.Rename(staged, cfgPath); err != nil {
			return err
		}
	}
	return nil
}
