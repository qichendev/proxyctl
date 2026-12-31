//go:build windows

package manager

import (
	"context"
	"encoding/csv"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

func PortInspectHint(port int) string {
	return fmt.Sprintf("run: netstat -ano | findstr :%d", port)
}

func InspectPortOwner(port int) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "netstat.exe", "-ano", "-p", "TCP")
	PrepareChild(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	suffix := fmt.Sprintf(":%d", port)
	pid := ""
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		if !strings.EqualFold(fields[0], "TCP") || !strings.EqualFold(fields[3], "LISTENING") {
			continue
		}
		local := fields[1]
		if strings.HasSuffix(local, suffix) {
			pid = fields[4]
			break
		}
	}
	if pid == "" || pid == "0" {
		return ""
	}
	tcmd := exec.CommandContext(ctx, "tasklist.exe", "/FI", "PID eq "+pid, "/FO", "CSV", "/NH")
	PrepareChild(tcmd)
	if tout, err := tcmd.Output(); err == nil {
		r := csv.NewReader(strings.NewReader(strings.TrimSpace(string(tout))))
		if rec, err := r.Read(); err == nil && len(rec) >= 2 && rec[1] == pid {
			return fmt.Sprintf("%s (PID %s)", rec[0], pid)
		}
	}
	return fmt.Sprintf("PID %s", pid)
}
