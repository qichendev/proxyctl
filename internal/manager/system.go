package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
	"net"
)

const Unit = "proxyctl.service"
const LockPath = "/run/proxyctl/operation.lock"

// Set at link time only in the container image.
var Runtime = "systemd"

func CanManage() bool {
	if Runtime == "docker" {
		return os.Geteuid() == 10001
	}
	return os.Geteuid() == 0
}

func Lock() (func(), error) {
	if !CanManage() { return nil, errors.New("use the proxyctl image user or sudo on the host") }
	path := LockPath
	if Runtime == "docker" {
		path = "/etc/proxyctl/.operation.lock"
	} else {
	if err := os.Mkdir("/run/proxyctl", 0700); err != nil && !os.IsExist(err) { return nil, err }
	}
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil { return nil, err }
	f := os.NewFile(uintptr(fd), path)
	if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another proxyctl operation is running")
	}
	return func(){ syscall.Flock(fd, syscall.LOCK_UN); f.Close() }, nil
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
		if arg == "is-enabled" { return "managed by Docker" }
		conn, err := net.DialTimeout("tcp", "127.0.0.1:7890", time.Second)
		if err != nil { return "listener unavailable" }
		conn.Close()
		return "listening"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "/usr/bin/systemctl", arg, Unit).Output()
	for len(out) > 0 && (out[len(out)-1] == '\n' || out[len(out)-1] == '\r') { out = out[:len(out)-1] }
	if len(out) == 0 { return "unknown" }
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

func Healthy() error {
	for i := 0; i < 20; i++ {
		if Query("is-active") == "active" {
			c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", Port), 300*time.Millisecond)
			if err == nil { c.Close(); return nil }
		}
		time.Sleep(250*time.Millisecond)
	}
	return errors.New("service did not become ready; inspect proxyctl logs")
}

func Apply(path string, c Config) error {
	c, err := Normalize(c)
	if err != nil { return err }
	data, err := Encode(c)
	if err != nil { return err }
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) { return err }
	staged, err := Stage(path, data)
	if err != nil { return err }
	defer os.Remove(staged)
	if err = Check(staged); err != nil { return err }
	wasActive := Runtime != "docker" && Query("is-active") == "active"
	if err = os.Rename(staged,path); err != nil { return err }
	if !wasActive { return nil }
	if err = Systemctl("restart"); err == nil { err = Healthy() }
	if err == nil { return nil }
	// Preserve the prior configuration and attempt to restore service.
	if old == nil { return fmt.Errorf("restart failed, no previous configuration: %w", err) }
	rollback, rbErr := Stage(path, old)
	if rbErr == nil {
		defer os.Remove(rollback)
		rbErr = os.Rename(rollback,path)
	}
	if rbErr == nil { _ = Systemctl("reset-failed"); rbErr = Systemctl("restart") }
	if rbErr == nil { rbErr = Healthy() }
	if rbErr != nil { return fmt.Errorf("apply failed (%v), rollback failed (%v)", err, rbErr) }
	return fmt.Errorf("apply failed; previous configuration restored: %w", err)
}
