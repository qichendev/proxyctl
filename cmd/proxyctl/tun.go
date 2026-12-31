package main

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/qichendev/proxyctl/internal/manager"
)

func tunCmd(args []string) error {
	if len(args) != 1 {
		return usage()
	}
	if !manager.CanManage() {
		return errors.New("use the proxyctl image user or sudo on the host")
	}
	if err := manager.EnsureUserFiles(); err != nil {
		return err
	}
	switch args[0] {
	case "status":
		c, err := manager.Load(manager.ConfigPath())
		if err != nil {
			return err
		}
		if c.TunEnabled() {
			iface := "proxyctl0"
			if runtime.GOOS == "darwin" {
				iface = "auto (utun)"
			}
			extra := ""
			if manager.IsUserRuntime() {
				if st, ok := manager.ControlHealth(); ok && st.Elevated {
					extra = ", privilege: elevated"
				} else if ok {
					extra = ", privilege: user (restart required for TUN)"
				}
			}
			fmt.Printf("enabled (interface: %s, address: 172.19.0.1/30%s)\n", iface, extra)
		} else {
			fmt.Println("disabled (mixed proxy only on 127.0.0.1:7890)")
		}
		return nil
	case "enable", "disable":
		enable := args[0] == "enable"
		if enable {
			if err := manager.CheckTunPrereqs(); err != nil {
				return err
			}
		}
		unlock, err := manager.Lock()
		if err != nil {
			return err
		}
		defer unlock()
		c, err := manager.Load(manager.ConfigPath())
		if err != nil {
			return err
		}
		if c.TunEnabled() == enable {
			if enable {
				fmt.Println("TUN transparent proxy is already enabled")
			} else {
				fmt.Println("TUN transparent proxy is already disabled")
			}
			return nil
		}
		c.SetTunEnabled(enable)
		msg, err := manager.ApplyTunChange(manager.ConfigPath(), c, enable)
		if err != nil {
			return err
		}
		fmt.Println(msg)
		return nil
	default:
		return usage()
	}
}
