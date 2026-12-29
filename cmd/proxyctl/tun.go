package main

import (
	"errors"
	"fmt"

	"github.com/qichendev/proxyctl/internal/manager"
)

func tunCmd(args []string) error {
	if len(args) != 1 {
		return usage()
	}
	if !manager.CanManage() {
		return errors.New("use the proxyctl image user or sudo on the host")
	}
	switch args[0] {
	case "status":
		c, err := manager.Load(manager.ConfigPath)
		if err != nil {
			return err
		}
		if c.TunEnabled() {
			fmt.Println("enabled (interface: proxyctl0, address: 172.19.0.1/30)")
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
		c, err := manager.Load(manager.ConfigPath)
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
		if err := manager.Apply(manager.ConfigPath, c); err != nil {
			return err
		}
		if enable {
			if manager.Runtime == "docker" && !manager.DockerManaged() {
				fmt.Println("TUN enabled in config. Restart the container to apply changes.")
			} else {
				fmt.Println("TUN transparent proxy enabled")
			}
		} else {
			if manager.Runtime == "docker" && !manager.DockerManaged() {
				fmt.Println("TUN disabled in config. Restart the container to apply changes.")
			} else {
				fmt.Println("TUN transparent proxy disabled")
			}
		}
		return nil
	default:
		return usage()
	}
}
