package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/qichendev/proxyctl/internal/manager"
)

var version = "dev"

const help = `proxyctl - CLI-only sing-box manager

Usage:
  proxyctl start|stop|restart|enable|disable
  proxyctl status [--json]
  proxyctl logs [-f]
  proxyctl version
  proxyctl config check
  proxyctl sub add <url|-> [--name name]
  proxyctl sub list
  proxyctl sub update [id]
  proxyctl sub remove <id>
  proxyctl node import <file|->       Import native sing-box outbounds
  proxyctl node list [--json] [--filter text]         Redacted node list
  proxyctl node use <tag|number|name>             Select a node (or direct)
  proxyctl node remove <tag>
  proxyctl env [--unset]              Print shell exports
  proxyctl exec -- <command> [args]   Run a command with proxy environment
  proxyctl update [--version vX.Y.Z] [--quiet]
  proxyctl rollback [--quiet]
  proxyctl uninstall [--purge] [--quiet]
  proxyctl help

Use sudo for configuration and service changes. No interactive UI.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 { os.Exit(exit.ExitCode()) }
		fmt.Fprintln(os.Stderr, "proxyctl:", err)
		os.Exit(1)
	}
}

func printHelp() {
	if manager.Runtime != "docker" { fmt.Print(help); return }
	fmt.Print(`proxyctl - Docker
  proxyctl status [--json]      Listener state and saved node
  proxyctl version
  proxyctl config check
  proxyctl sub add <url|-> [--name name]
  proxyctl sub list
  proxyctl sub update [id]
  proxyctl sub remove <id>
  proxyctl node import <file|->
  proxyctl node list [--json] [--filter text]
  proxyctl node use <tag|number|name>
  proxyctl node remove <tag>
  proxyctl env [--unset]
  proxyctl exec -- <command> [args]

Restart the container after changing nodes. Use docker logs on the host.
`)
}

func run(args []string) error {
	if len(args)==0 { printHelp(); return nil }
	if manager.Runtime == "docker" {
		switch args[0] {
		case "start","stop","restart","logs":
			return fmt.Errorf("on the host run: docker %s <container>", args[0])
		case "enable","disable":
			return errors.New("configure the Docker restart policy on the host")
		case "update","rollback","uninstall":
			return errors.New("manage the image and container on the Docker host")
		}
	}
	rest := args[1:]
	switch args[0] {
	case "help", "--help", "-h": printHelp(); return nil
	case "version", "--version":
		if len(rest)!=0 { return usage() }
		fmt.Println("proxyctl", version)
		return manager.Command(manager.CorePath,"version")
	case "status":
		if len(rest)>1 || (len(rest)==1 && rest[0]!="--json") { return usage() }
		s := map[string]string{"service":manager.Query("is-active"),"autostart":manager.Query("is-enabled"),
			"mixed":"127.0.0.1:7890","node":"unavailable (run with sudo)","version":version}
		if c,err:=manager.Load(manager.ConfigPath); err==nil { s["node"]=c.Route["final"] }
		keys := []string{"version","service","autostart","mixed","node"}
		if manager.Runtime == "docker" {
			s["runtime"]="docker"
			s["node_source"]="saved config (restart after changes)"
			keys=append(keys,"runtime","node_source")
		}
		if len(rest)==1 { return json.NewEncoder(os.Stdout).Encode(s) }
		for _, k:=range keys { fmt.Printf("%-12s %s\n",k,s[k]) }
		return nil
	case "start","stop","restart","enable","disable":
		if len(rest)!=0 { return usage() }
		unlock,err:=manager.Lock(); if err!=nil { return err }; defer unlock()
		if args[0]=="start" || args[0]=="restart" { if err=manager.Check(manager.ConfigPath); err!=nil { return err } }
		if err=manager.Systemctl(args[0]); err!=nil { return err }
		if args[0]=="start" || args[0]=="restart" { return manager.Healthy() }
		return nil
	case "logs":
		if len(rest)>1 || (len(rest)==1 && rest[0]!="-f") { return usage() }
		// Follow should remain live until interrupted, not time out.
		a:=append([]string{"-u",manager.Unit,"-n","100","--no-pager"},rest...)
		cmd:=exec.Command("/usr/bin/journalctl",a...); cmd.Stdout=os.Stdout; cmd.Stderr=os.Stderr
		return cmd.Run()
	case "config":
		if len(rest)!=1 || rest[0]!="check" { return usage() }
		if !manager.CanManage() {return errors.New("use the proxyctl image user or sudo on the host")}
		if err:=manager.Check(manager.ConfigPath); err!=nil {return err}; fmt.Println("Configuration valid"); return nil
	case "sub": return subscription(rest)
	case "node": return node(rest)
	case "env":
		if len(rest)>1 || (len(rest)==1 && rest[0]!="--unset") { return usage() }
		if len(rest)==1 { fmt.Println("unset http_proxy https_proxy all_proxy HTTP_PROXY HTTPS_PROXY ALL_PROXY no_proxy NO_PROXY"); return nil }
		fmt.Print("export http_proxy=http://127.0.0.1:7890 https_proxy=http://127.0.0.1:7890 all_proxy=socks5h://127.0.0.1:7890\n")
		fmt.Print("export HTTP_PROXY=$http_proxy HTTPS_PROXY=$https_proxy ALL_PROXY=$all_proxy no_proxy=localhost,127.0.0.1,::1 NO_PROXY=localhost,127.0.0.1,::1\n")
		return nil
	case "exec":
		if len(rest)<2 || rest[0]!="--" { return usage() }
		cmd:=exec.Command(rest[1],rest[2:]...)
		env:=[]string{}
		for _, e:=range os.Environ(){ key,_,_:=strings.Cut(e,"="); switch strings.ToLower(key){case "http_proxy","https_proxy","all_proxy","no_proxy": continue}; env=append(env,e) }
		cmd.Env=append(env,"http_proxy=http://127.0.0.1:7890","https_proxy=http://127.0.0.1:7890","all_proxy=socks5h://127.0.0.1:7890","HTTP_PROXY=http://127.0.0.1:7890","HTTPS_PROXY=http://127.0.0.1:7890","ALL_PROXY=socks5h://127.0.0.1:7890","no_proxy=localhost,127.0.0.1,::1","NO_PROXY=localhost,127.0.0.1,::1")
		cmd.Stdin,cmd.Stdout,cmd.Stderr=os.Stdin,os.Stdout,os.Stderr
		return cmd.Run()
	case "update","rollback","uninstall":
		if os.Geteuid()!=0 {return errors.New("this operation requires sudo")}
		path:="/opt/proxyctl/current/install.sh"
		var a []string
		switch args[0]{
		case "update": a=append([]string{"--update"},rest...)
		case "rollback": a=append([]string{"--rollback"},rest...)
		case "uninstall": path="/opt/proxyctl/current/uninstall.sh"; a=rest
		}
		cmd:=exec.Command("/bin/bash",append([]string{path},a...)...)
		cmd.Stdin,cmd.Stdout,cmd.Stderr=os.Stdin,os.Stdout,os.Stderr
		return cmd.Run()
	default: return usage()
	}
}

func usage() error { return errors.New("invalid command or arguments; see proxyctl help") }

func node(args []string) error {
	if len(args)==0 {return usage()}
	if !manager.CanManage() {return errors.New("use the proxyctl image user or sudo on the host")}
	unlock,err:=manager.Lock(); if err!=nil{return err}; defer unlock()
	c,err:=manager.Load(manager.ConfigPath); if err!=nil{return err}
	s,err:=readSources(); if err!=nil{return err}
	names:=s.names()
	switch args[0]{
	case "list": return listNodes(c,names,args[1:])
	case "import":
		if len(args)!=2{return usage()}
		var reader io.Reader=os.Stdin
		if args[1]!="-" { f,err:=os.Open(args[1]); if err!=nil{return err}; defer f.Close(); reader=f }
		b,err:=manager.ReadLimited(reader); if err!=nil{return err}
		nodes,err:=manager.ParseNodes(b); if err!=nil{return err}
		c.Outbounds=append(c.Outbounds,nodes...)
	case "use":
		if len(args)!=2{return usage()}; tag,e:=resolve(c,names,args[1]); if e!=nil{return e}; c.Route["final"]=tag
	case "remove":
		if len(args)!=2 || args[1]=="direct"{return usage()}
		if names[args[1]]!="" {return errors.New("managed node: use sub remove <id>")}
		if c.Route["final"]==args[1]{return errors.New("select another node before removing the active node")}
		found:=false
		for i,n:=range c.Outbounds {if n["tag"]==args[1]{c.Outbounds=append(c.Outbounds[:i],c.Outbounds[i+1:]...); found=true; break}}
		if !found{return errors.New("node not found")}
	default:return usage()
	}
	if err=manager.Apply(manager.ConfigPath,c); err!=nil{return err}
	if manager.Runtime=="docker" {fmt.Println("Configuration saved. Restart the container to apply changes."); return nil}
	fmt.Println("Configuration applied")
	return nil
}
