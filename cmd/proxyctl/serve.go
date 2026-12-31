package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/qichendev/proxyctl/internal/manager"
)

func coreBinary(c manager.Config) string {
	if c.TunEnabled() && manager.IsDockerRuntime() && !manager.IsElevated() {
		if _, err := os.Stat(manager.TunCorePath()); err == nil {
			return manager.TunCorePath()
		}
	}
	return manager.CorePath()
}

func openLogOutput(path string) (*os.File, io.Writer, error) {
	if path == "" {
		return nil, os.Stderr, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, nil, err
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if info, err := os.Stat(path); err == nil && info.Size() > 5<<20 {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, nil, err
	}
	manager.ChownToConfigOwner(path)
	return f, f, nil
}

func startSingBox(out io.Writer) (*exec.Cmd, chan error, error) {
	cfgPath := manager.ConfigPath()
	c, err := manager.Load(cfgPath)
	if err != nil {
		return nil, nil, err
	}
	bin := coreBinary(c)
	cmd := exec.Command(bin, "run", "-c", cfgPath)
	cmd.Dir = manager.ConfigDir()
	cmd.Stdout = out
	cmd.Stderr = out
	manager.PrepareChild(cmd)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return cmd, done, nil
}

func serve(args []string) error {
	daemon := false
	homeDir := ""
	logFile := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--daemon":
			daemon = true
		case "--home":
			if i+1 >= len(args) {
				return usage()
			}
			homeDir = args[i+1]
			i++
		case "--log-file":
			if i+1 >= len(args) {
				return usage()
			}
			logFile = args[i+1]
			i++
		default:
			return usage()
		}
	}
	if homeDir != "" {
		manager.SetHomeDir(homeDir)
	}
	if daemon {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		childArgs := []string{"serve"}
		if homeDir != "" {
			childArgs = append(childArgs, "--home", homeDir)
		}
		if logFile != "" {
			childArgs = append(childArgs, "--log-file", logFile)
		}
		cmd := exec.Command(exe, childArgs...)
		manager.PrepareDetached(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		_ = cmd.Process.Release()
		return nil
	}

	if !manager.CanManage() {
		return fmt.Errorf("use the proxyctl image user or sudo on the host")
	}

	logF, logOut, err := openLogOutput(logFile)
	if err != nil {
		return err
	}
	if logF != nil {
		defer logF.Close()
	}

	cfgPath := manager.ConfigPath()
	c, err := manager.EnsureConfig(cfgPath)
	if err != nil {
		return err
	}
	if manager.IsUserRuntime() && c.TunEnabled() && !manager.IsElevated() {
		fmt.Fprintln(logOut, "proxyctl serve: TUN is enabled in config but running without administrator privileges; run 'proxyctl start' to elevate or 'proxyctl tun disable'")
		return fmt.Errorf("TUN mode requires administrator privileges; run 'proxyctl start' to elevate or 'proxyctl tun disable'")
	}

	// Optional container startup env: PROXYCTL_TUN=1 enables TUN if capabilities are present.
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("PROXYCTL_TUN"))); (v == "1" || v == "true") && !c.TunEnabled() {
		if err := manager.CheckTunPrereqs(); err != nil {
			fmt.Fprintln(logOut, "proxyctl serve: PROXYCTL_TUN ignored:", err)
		} else {
			c.SetTunEnabled(true)
			if err := manager.Apply(cfgPath, c); err != nil {
				fmt.Fprintln(logOut, "proxyctl serve: failed to enable TUN:", err)
			} else {
				fmt.Fprintln(logOut, "proxyctl serve: TUN transparent proxy enabled via PROXYCTL_TUN")
			}
		}
	}

	pidPath := manager.ServePIDPath()
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0600); err != nil {
		return err
	}
	manager.ChownToConfigOwner(pidPath)
	defer os.Remove(pidPath)

	reloadReq := make(chan chan error, 2)
	stopReq := make(chan struct{}, 1)

	stopControl, err := manager.StartControlServer(
		func() error {
			res := make(chan error, 1)
			reloadReq <- res
			return <-res
		},
		func() {
			select {
			case stopReq <- struct{}{}:
			default:
			}
		},
	)
	if err != nil {
		return err
	}
	defer stopControl()

	// Optional periodic subscription auto-refresh: PROXYCTL_SUB_INTERVAL=6h
	stopSub := make(chan struct{})
	defer close(stopSub)
	if raw := strings.TrimSpace(os.Getenv("PROXYCTL_SUB_INTERVAL")); raw != "" {
		if interval, err := time.ParseDuration(raw); err == nil && interval >= time.Minute {
			fmt.Fprintf(logOut, "proxyctl serve: scheduled subscription refresh every %s\n", interval)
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
							exe = filepath.Join(manager.BaseDir(), "current", "proxyctl")
						}
						cmd := exec.Command(exe, "sub", "update")
						cmd.Stdout = logOut
						cmd.Stderr = logOut
						manager.PrepareChild(cmd)
						if err := cmd.Run(); err != nil {
							fmt.Fprintln(logOut, "proxyctl serve: scheduled sub update failed:", err)
						}
					}
				}
			}()
		} else {
			fmt.Fprintf(logOut, "proxyctl serve: ignoring invalid PROXYCTL_SUB_INTERVAL=%q (minimum 1m)\n", raw)
		}
	}

	sigHup := make(chan os.Signal, 2)
	sigTerm := make(chan os.Signal, 2)
	manager.NotifyReloadSignals(sigHup)
	manager.NotifyTermSignals(sigTerm)
	defer signal.Stop(sigHup)
	defer signal.Stop(sigTerm)

	cmd, done, err := startSingBox(logOut)
	if err != nil {
		return err
	}

	doReload := func() error {
		if err := manager.Check(cfgPath); err != nil {
			fmt.Fprintln(logOut, "proxyctl serve: reload skipped:", err)
			return err
		}
		fmt.Fprintln(logOut, "proxyctl serve: reloading sing-box")
		manager.StopChild(cmd, done, 5*time.Second)
		nextCmd, nextDone, err := startSingBox(logOut)
		if err != nil {
			fmt.Fprintln(logOut, "proxyctl serve: reload start failed:", err)
			cmd, done = nil, make(chan error, 1)
			done <- err
			return err
		}
		cmd, done = nextCmd, nextDone
		return nil
	}

	for {
		select {
		case <-sigTerm:
			manager.StopChild(cmd, done, 10*time.Second)
			return nil

		case <-stopReq:
			manager.StopChild(cmd, done, 10*time.Second)
			return nil

		case reply := <-reloadReq:
			reply <- doReload()

		case <-sigHup:
			_ = doReload()

		case exitErr := <-done:
			fmt.Fprintln(logOut, "proxyctl serve: sing-box exited:", exitErr)
			select {
			case <-sigTerm:
				return nil
			case <-stopReq:
				return nil
			case reply := <-reloadReq:
				reply <- doReload()
				continue
			case <-sigHup:
			case <-time.After(2 * time.Second):
			}
			nextCmd, nextDone, err := startSingBox(logOut)
			if err != nil {
				fmt.Fprintln(logOut, "proxyctl serve: restart failed:", err)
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
