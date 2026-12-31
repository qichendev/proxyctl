package manager

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// CheckPortAvailable verifies that a local TCP listen address is free.
// If it is occupied, it inspects the OS process table and returns an actionable error
// naming the process/application holding the port.
func CheckPortAvailable(addr, purpose string) error {
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		_ = ln.Close()
		return nil
	}
	_, portStr, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return fmt.Errorf("%s address %s is already in use: %w", purpose, addr, err)
	}
	port, convErr := strconv.Atoi(portStr)
	if convErr != nil || port <= 0 {
		return fmt.Errorf("%s address %s is already in use: %w", purpose, addr, err)
	}
	owner := InspectPortOwner(port)
	if owner != "" {
		return fmt.Errorf("%s port %s is already in use by %s (stop that app/process first, then retry)", purpose, addr, owner)
	}
	return fmt.Errorf("%s port %s is already in use (another process is listening on port %d; %s)", purpose, addr, port, PortInspectHint(port))
}

// CheckPortsAvailable validates that both the mixed proxy port and Clash API port are free.
func CheckPortsAvailable(c Config) error {
	mixedAddr := fmt.Sprintf("127.0.0.1:%d", Port)
	if err := CheckPortAvailable(mixedAddr, "mixed proxy"); err != nil {
		return err
	}
	if apiAddr := strings.TrimSpace(c.APIAddr()); apiAddr != "" && apiAddr != mixedAddr {
		if err := CheckPortAvailable(apiAddr, "Clash API"); err != nil {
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
