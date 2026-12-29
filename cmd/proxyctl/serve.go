package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/qichendev/proxyctl/internal/manager"
)

func coreBinary(c manager.Config) string {
	if c.TunEnabled() && manager.Runtime == "docker" && os.Geteuid() != 0 {
		if _, err := os.Stat(manager.TunCorePath); err == nil {
			return manager.TunCorePath
		}
	}
	return manager.CorePath
}

func startSingBox() (*exec.Cmd, chan error, error) {
	c, err := manager.Load(manager.ConfigPath)
	if err != nil {
		return nil, nil, err
	}
	bin := coreBinary(c)
	cmd := exec.Command(bin, "run", "-c", manager.ConfigPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return cmd, done, nil
}

func stopSingBox(cmd *exec.Cmd, done chan error, timeout time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
		return
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
	}
}

func serve(args []string) error {
	if len(args) != 0 {
		return usage()
	}
	if !manager.CanManage() {
		return fmt.Errorf("use the proxyctl image user or sudo on the host")
	}

	c, err := manager.EnsureConfig(manager.ConfigPath)
	if err != nil {
		return err
	}

	// Optional container startup env: PROXYCTL_TUN=1 enables TUN if capabilities are present.
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("PROXYCTL_TUN"))); (v == "1" || v == "true") && !c.TunEnabled() {
		if err := manager.CheckTunPrereqs(); err != nil {
			fmt.Fprintln(os.Stderr, "proxyctl serve: PROXYCTL_TUN ignored:", err)
		} else {
			c.SetTunEnabled(true)
			if err := manager.Apply(manager.ConfigPath, c); err != nil {
				fmt.Fprintln(os.Stderr, "proxyctl serve: failed to enable TUN:", err)
			} else {
				fmt.Fprintln(os.Stderr, "proxyctl serve: TUN transparent proxy enabled via PROXYCTL_TUN")
			}
		}
	}

	if err := os.WriteFile(manager.ServePIDPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0600); err != nil {
		return err
	}
	defer os.Remove(manager.ServePIDPath)

	// Optional periodic subscription auto-refresh: PROXYCTL_SUB_INTERVAL=6h
	stopSub := make(chan struct{})
	defer close(stopSub)
	if raw := strings.TrimSpace(os.Getenv("PROXYCTL_SUB_INTERVAL")); raw != "" {
		if interval, err := time.ParseDuration(raw); err == nil && interval >= time.Minute {
			fmt.Fprintf(os.Stderr, "proxyctl serve: scheduled subscription refresh every %s\n", interval)
			go func() {
				ticker := time.NewTicker(interval)
				defer ticker.Stop()
				for {
					select {
					case <-stopSub:
						return
					case <-ticker.C:
						s, err := readSources()
						if err != nil || len(s) == 0 {
							continue
						}
						exe, err := os.Executable()
						if err != nil {
							exe = "/opt/proxyctl/current/proxyctl"
						}
						cmd := exec.Command(exe, "sub", "update")
						cmd.Stdout = os.Stderr
						cmd.Stderr = os.Stderr
						if err := cmd.Run(); err != nil {
							fmt.Fprintln(os.Stderr, "proxyctl serve: scheduled sub update failed:", err)
						}
					}
				}
			}()
		} else {
			fmt.Fprintf(os.Stderr, "proxyctl serve: ignoring invalid PROXYCTL_SUB_INTERVAL=%q (minimum 1m)\n", raw)
		}
	}

	sigHup := make(chan os.Signal, 2)
	sigTerm := make(chan os.Signal, 2)
	signal.Notify(sigHup, syscall.SIGHUP)
	signal.Notify(sigTerm, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigHup)
	defer signal.Stop(sigTerm)

	cmd, done, err := startSingBox()
	if err != nil {
		return err
	}

	for {
		select {
		case <-sigTerm:
			stopSingBox(cmd, done, 10*time.Second)
			return nil

		case <-sigHup:
			if err := manager.Check(manager.ConfigPath); err != nil {
				fmt.Fprintln(os.Stderr, "proxyctl serve: reload skipped:", err)
				continue
			}
			fmt.Fprintln(os.Stderr, "proxyctl serve: reloading sing-box")
			stopSingBox(cmd, done, 5*time.Second)
			nextCmd, nextDone, err := startSingBox()
			if err != nil {
				fmt.Fprintln(os.Stderr, "proxyctl serve: reload start failed:", err)
				cmd, done = nil, make(chan error, 1)
				done <- err
				continue
			}
			cmd, done = nextCmd, nextDone

		case exitErr := <-done:
			fmt.Fprintln(os.Stderr, "proxyctl serve: sing-box exited:", exitErr)
			select {
			case <-sigTerm:
				return nil
			case <-sigHup:
			case <-time.After(2 * time.Second):
			}
			nextCmd, nextDone, err := startSingBox()
			if err != nil {
				fmt.Fprintln(os.Stderr, "proxyctl serve: restart failed:", err)
				cmd, done = nil, make(chan error, 1)
				go func(e error) {
					time.Sleep(2 * time.Second)
					done <- e
				}(err)
				continue
			}
			cmd, done = nextCmd, nextDone
		}
	}
}
