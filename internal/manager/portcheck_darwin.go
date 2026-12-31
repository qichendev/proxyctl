//go:build darwin

package manager

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func PortInspectHint(port int) string {
	return fmt.Sprintf("run: sudo lsof -nP -iTCP:%d -sTCP:LISTEN", port)
}

func InspectPortOwner(port int) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-Fpc").Output()
	if err != nil && len(out) == 0 {
		return ""
	}
	var pid, comm string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "p") && pid == "" {
			pid = strings.TrimSpace(line[1:])
		} else if strings.HasPrefix(line, "c") && comm == "" {
			comm = strings.TrimSpace(line[1:])
		}
		if pid != "" && comm != "" {
			break
		}
	}
	if pid == "" {
		return ""
	}
	fullPath := ""
	if psOut, err := exec.CommandContext(ctx, "/bin/ps", "-p", pid, "-o", "comm=").Output(); err == nil {
		fullPath = strings.TrimSpace(string(psOut))
	}
	appName := extractMacAppName(fullPath)
	switch {
	case appName != "" && comm != "":
		return fmt.Sprintf("%s (%s, PID %s)", appName, comm, pid)
	case fullPath != "" && fullPath != comm:
		return fmt.Sprintf("%s (PID %s, %s)", comm, pid, fullPath)
	case comm != "":
		return fmt.Sprintf("%s (PID %s)", comm, pid)
	default:
		return fmt.Sprintf("PID %s", pid)
	}
}

func extractMacAppName(path string) string {
	idx := strings.Index(path, ".app/")
	if idx < 0 {
		return ""
	}
	return filepath.Base(path[:idx+4])
}
