package manager

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// PortIsListening reports whether any process is actively accepting TCP connections on addr.
// Unlike net.Listen from a non-root user on macOS/BSD, this returns false for stale root-owned
// TIME_WAIT sockets while still reliably detecting active listeners owned by any user (including root).
func PortIsListening(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// CheckPortAvailable verifies that a local TCP listen address has no active listener.
// When elevated is true, stale cross-UID TIME_WAIT sockets (e.g. from a just-stopped root
// sing-box on macOS) are allowed because the new elevated root process can rebind them via SO_REUSEADDR.
func CheckPortAvailable(addr, purpose string, elevated bool) error {
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		_ = ln.Close()
		return nil
	}
	// If no process is actively listening (ECONNREFUSED), the bind error is from a stale
	// cross-UID TIME_WAIT socket on macOS/BSD; an elevated root process can rebind immediately.
	if elevated && !PortIsListening(addr) {
		return nil
	}
	_, portStr, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return fmt.Errorf("%s address %s is unavailable: %w", purpose, addr, err)
	}
	port, convErr := strconv.Atoi(portStr)
	if convErr != nil || port <= 0 {
		return fmt.Errorf("%s address %s is unavailable: %w", purpose, addr, err)
	}
	owner := InspectPortOwner(port)
	if owner != "" {
		return fmt.Errorf("%s port %s is already in use by %s (stop that app/process first, then retry)", purpose, addr, owner)
	}
	if !PortIsListening(addr) {
		return fmt.Errorf("%s port %s is temporarily in TIME_WAIT from a recently stopped elevated session (%v); wait a few seconds and retry", purpose, addr, err)
	}
	return fmt.Errorf("%s port %s is already in use (%v; %s)", purpose, addr, err, PortInspectHint(port))
}

// CheckPortsAvailable validates that both the mixed proxy port and Clash API port are free.
func CheckPortsAvailable(c Config, elevated bool) error {
	mixedAddr := fmt.Sprintf("127.0.0.1:%d", Port)
	if err := CheckPortAvailable(mixedAddr, "mixed proxy", elevated); err != nil {
		return err
	}
	if apiAddr := strings.TrimSpace(c.APIAddr()); apiAddr != "" && apiAddr != mixedAddr {
		if err := CheckPortAvailable(apiAddr, "Clash API", elevated); err != nil {
			return err
		}
	}
	return nil
}

// EnrichStartupError augments a sing-box startup error with port-owner info when applicable.
func EnrichStartupError(raw string) string {
	msg := strings.TrimSpace(raw)
	if msg == "" {
		return "unknown startup error (inspect 'proxyctl logs')"
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "address already in use") || strings.Contains(lower, "only one usage of each socket address") {
		port := Port
		if strings.Contains(msg, ":9090") {
			port = 9090
		}
		if owner := InspectPortOwner(port); owner != "" {
			return fmt.Sprintf("%s (occupied by %s)", msg, owner)
		}
		return fmt.Sprintf("%s (%s)", msg, PortInspectHint(port))
	}
	return msg
}
