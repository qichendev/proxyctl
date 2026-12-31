//go:build linux

package manager

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var ssUsersRe = regexp.MustCompile(`"([^"]+)",pid=(\d+)`)

func PortInspectHint(port int) string {
	return fmt.Sprintf("run: sudo ss -ltnp 'sport = :%d'", port)
}

func InspectPortOwner(port int) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "ss", "-H", "-ltnp", fmt.Sprintf("sport = :%d", port)).Output(); err == nil {
		if m := ssUsersRe.FindStringSubmatch(string(out)); len(m) == 3 {
			return fmt.Sprintf("%s (PID %s)", m[1], m[2])
		}
	}
	if out, err := exec.CommandContext(ctx, "lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-Fpc").Output(); err == nil {
		var pid, comm string
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "p") && pid == "" {
				pid = strings.TrimSpace(line[1:])
			} else if strings.HasPrefix(line, "c") && comm == "" {
				comm = strings.TrimSpace(line[1:])
			}
		}
		if pid != "" && comm != "" {
			return fmt.Sprintf("%s (PID %s)", comm, pid)
		}
		if pid != "" {
			return fmt.Sprintf("PID %s", pid)
		}
	}
	return ""
}
