package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/qichendev/proxyctl/internal/manager"
)

var version = "dev"

const help = `proxyctl - CLI-only sing-box manager

Usage:
  proxyctl start [rule|global|direct]              Start proxy (default: rule mode)
  proxyctl stop|enable|disable
  proxyctl restart [rule|global|direct]            Restart proxy (optionally switch mode)
  proxyctl status [--json]
  proxyctl logs [-f]
  proxyctl version
  proxyctl config check
  proxyctl sub add <url|-> [--name name]
  proxyctl sub list
  proxyctl sub update [id] [--prune]
  proxyctl sub remove <id>
  proxyctl node import <file|->                    Import native sing-box outbounds
  proxyctl node list [--json] [--filter text] [--test] [--sort delay]
                                                   Redacted node list (with optional live delay)
  proxyctl node use <tag|number|name|--fastest>    Hot-switch node (or direct)
  proxyctl node test [target] [--timeout ms] [--url url] [--json]
  proxyctl node prune [--timeout ms] [--url url]   Remove unreachable nodes
  proxyctl node remove <tag|number|name>
  proxyctl tun enable|disable|status               Toggle TUN transparent proxy
  proxyctl mode [rule|global|direct]               Show or switch routing mode
  proxyctl rule list [--json]                      Show rule sets & custom rules
  proxyctl rule add <direct|proxy|block> <matcher> <value> [--note text]
                                                   Matchers: domain, suffix, keyword, ip, process
  proxyctl rule remove <id>                        Remove a custom rule
  proxyctl rule clear                              Remove all custom rules
  proxyctl rule update [--mirror auto|direct|URL]  Update upstream geosite-cn & geoip-cn
  proxyctl env [--unset] [--shell NAME]            Print shell exports
  proxyctl exec -- <command> [args]                Run a command with proxy environment
  proxyctl update [--version vX.Y.Z] [--quiet]
  proxyctl rollback [--quiet]
  proxyctl uninstall [--purge] [--quiet]
  proxyctl help
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "proxyctl:", err)
		os.Exit(1)
	}
}

func printHelp() {
	if manager.IsDockerRuntime() {
		fmt.Print(`proxyctl - Docker
  proxyctl status [--json]                         Listener state and active node
  proxyctl version
  proxyctl config check
  proxyctl sub add <url|-> [--name name]
  proxyctl sub list
  proxyctl sub update [id] [--prune]
  proxyctl sub remove <id>
  proxyctl node import <file|->
  proxyctl node list [--json] [--filter text] [--test] [--sort delay]
  proxyctl node use <tag|number|name|--fastest>    Hot-switch without restarting
  proxyctl node test [target] [--timeout ms] [--url url] [--json]
  proxyctl node prune [--timeout ms] [--url url]
  proxyctl node remove <tag|number|name>
  proxyctl tun enable|disable|status               Container transparent proxy
  proxyctl mode [rule|global|direct]               Show or switch routing mode
  proxyctl rule list|add|remove|clear|update       Manage rule sets & custom overrides
  proxyctl env [--unset] [--shell NAME]
  proxyctl exec -- <command> [args]

Node switches apply instantly via Clash API; config changes reload sing-box in-place.
`)
		return
	}
	fmt.Print(help)
	if manager.IsUserRuntime() {
		fmt.Print("\nRuns with user privileges by default; administrator privileges are only requested for TUN mode.\n")
	} else {
		fmt.Print("\nUse sudo for configuration and service changes. No interactive UI.\n")
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printHelp()
		return nil
	}
	if manager.IsDockerRuntime() {
		switch args[0] {
		case "start", "stop", "restart", "logs":
			return fmt.Errorf("on the host run: docker %s <container>", args[0])
		case "enable", "disable":
			return errors.New("configure the Docker restart policy on the host")
		case "update", "rollback", "uninstall":
			return errors.New("manage the image and container on the Docker host")
		}
	}
	rest := args[1:]
	switch args[0] {
	case "help", "--help", "-h":
		printHelp()
		return nil
	case "version", "--version":
		if len(rest) != 0 {
			return usage()
		}
		fmt.Println("proxyctl", version)
		return manager.Command(manager.CorePath(), "version")
	case "serve":
		return serve(rest)
	case "tun":
		return tunCmd(rest)
	case "mode":
		return modeCmd(rest)
	case "rule":
		return ruleCmd(rest)
	case "status":
		if len(rest) > 1 || (len(rest) == 1 && rest[0] != "--json") {
			return usage()
		}
		_ = manager.EnsureUserFiles()
		nodeFallback := "unavailable (run with sudo)"
		if manager.IsUserRuntime() {
			nodeFallback = "uninitialized"
		}
		s := map[string]string{
			"service":   manager.Query("is-active"),
			"autostart": manager.Query("is-enabled"),
			"mixed":     "127.0.0.1:7890",
			"node":      nodeFallback,
			"version":   version,
		}
		keys := []string{"version", "service", "autostart", "mixed", "node"}
		if c, err := manager.Load(manager.ConfigPath()); err == nil {
			s["node"] = c.SelectedNode()
			if live, err := manager.CurrentNode(c); err == nil {
				s["node"] = live
				s["hot_switch"] = "ready"
			} else {
				s["hot_switch"] = "offline"
			}
			if c.TunEnabled() {
				s["mode"] = "mixed+tun"
			} else {
				s["mode"] = "mixed"
			}
			if rc, rErr := manager.LoadRuleConfig(); rErr == nil {
				s["routing"] = rc.Mode
				keys = append(keys, "mode", "routing", "hot_switch")
			} else {
				keys = append(keys, "mode", "hot_switch")
			}
		}
		if manager.IsDockerRuntime() {
			s["runtime"] = "docker"
			if manager.DockerManaged() {
				s["node_source"] = "live (in-container reload)"
			} else {
				s["node_source"] = "saved config (restart after changes)"
			}
			keys = append(keys, "runtime", "node_source")
		} else if manager.IsUserRuntime() {
			s["runtime"] = "user"
			if st, ok := manager.ControlHealth(); ok {
				if st.Elevated {
					s["privilege"] = "elevated (admin)"
				} else {
					s["privilege"] = "user"
				}
				keys = append(keys, "runtime", "privilege")
				if !st.CoreRunning && st.LastError != "" {
					s["last_error"] = manager.EnrichStartupError(st.LastError)
					keys = append(keys, "last_error")
				}
			} else {
				keys = append(keys, "runtime")
			}
		}
		if len(rest) == 1 {
			return json.NewEncoder(os.Stdout).Encode(s)
		}
		for _, k := range keys {
			fmt.Printf("%-12s %s\n", k, s[k])
		}
		return nil
	case "start", "restart":
		if len(rest) > 1 {
			return usage()
		}
		if err := manager.EnsureUserFiles(); err != nil {
			return err
		}
		unlock, err := manager.Lock()
		if err != nil {
			return err
		}
		defer unlock()

		oldRC, err := manager.LoadRuleConfig()
		if err != nil {
			return err
		}
		modeChanged := false
		activeMode := oldRC.Mode
		if len(rest) == 1 {
			target := strings.ToLower(strings.TrimSpace(rest[0]))
			if !manager.ValidRouteMode(target) {
				return errors.New("invalid mode: expected rule, global, or direct")
			}
			if target == manager.RouteModeRule && !manager.RuleSetsReady() {
				fmt.Fprintln(os.Stderr, "Rule-set files not found locally; downloading geosite-cn and geoip-cn...")
				if err := manager.UpdateRuleSets(""); err != nil {
					return err
				}
			}
			if target != oldRC.Mode {
				newRC := oldRC
				newRC.Mode = target
				if err := manager.SaveRuleConfig(newRC); err != nil {
					return err
				}
				modeChanged = true
				activeMode = target
			}
		}

		// If 'start <mode>' is invoked while already active, hot-reload in-place
		// (avoids unnecessary stop/re-elevation when TUN is active).
		if args[0] == "start" && modeChanged && manager.Query("is-active") == "active" {
			c, err := manager.Load(manager.ConfigPath())
			if err != nil {
				_ = manager.SaveRuleConfig(oldRC)
				return err
			}
			if err := manager.Apply(manager.ConfigPath(), c); err != nil {
				_ = manager.SaveRuleConfig(oldRC)
				return err
			}
			fmt.Printf("Switched routing mode to %s\n", activeMode)
			return nil
		}

		c, err := manager.EnsureConfig(manager.ConfigPath())
		if err != nil {
			if modeChanged {
				_ = manager.SaveRuleConfig(oldRC)
			}
			return err
		}
		if err = manager.Check(manager.ConfigPath()); err != nil {
			if modeChanged {
				_ = manager.SaveRuleConfig(oldRC)
			}
			return err
		}
		tun := c.TunEnabled()
		if args[0] == "start" {
			err = manager.ServiceStart(tun)
		} else {
			err = manager.ServiceRestart(tun)
		}
		if err != nil {
			if modeChanged {
				_ = manager.SaveRuleConfig(oldRC)
			}
			return err
		}
		entry := "mixed"
		if tun {
			entry = "mixed+tun"
		}
		fmt.Printf("Started (entry: %s, routing: %s)\n", entry, activeMode)
		return nil
	case "stop", "enable", "disable":
		if len(rest) != 0 {
			return usage()
		}
		if err := manager.EnsureUserFiles(); err != nil {
			return err
		}
		unlock, err := manager.Lock()
		if err != nil {
			return err
		}
		defer unlock()
		switch args[0] {
		case "stop":
			return manager.ServiceStop()
		case "enable":
			return manager.ServiceEnable()
		case "disable":
			return manager.ServiceDisable()
		}
		return nil
	case "logs":
		if len(rest) > 1 || (len(rest) == 1 && rest[0] != "-f") {
			return usage()
		}
		return manager.ServiceLogs(len(rest) == 1)
	case "config":
		if len(rest) != 1 || rest[0] != "check" {
			return usage()
		}
		if !manager.CanManage() {
			return errors.New("use the proxyctl image user or sudo on the host")
		}
		if err := manager.EnsureUserFiles(); err != nil {
			return err
		}
		if err := manager.Check(manager.ConfigPath()); err != nil {
			return err
		}
		fmt.Println("Configuration valid")
		return nil
	case "sub":
		return subscription(rest)
	case "node":
		return node(rest)
	case "env":
		return printEnv(rest)
	case "exec":
		if len(rest) < 2 || rest[0] != "--" {
			return usage()
		}
		cmd := exec.Command(rest[1], rest[2:]...)
		env := []string{}
		for _, e := range os.Environ() {
			key, _, _ := strings.Cut(e, "=")
			switch strings.ToLower(key) {
			case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
				continue
			}
			env = append(env, e)
		}
		cmd.Env = append(env,
			"http_proxy=http://127.0.0.1:7890", "https_proxy=http://127.0.0.1:7890", "all_proxy=socks5h://127.0.0.1:7890",
			"HTTP_PROXY=http://127.0.0.1:7890", "HTTPS_PROXY=http://127.0.0.1:7890", "ALL_PROXY=socks5h://127.0.0.1:7890",
			"no_proxy=localhost,127.0.0.1,::1", "NO_PROXY=localhost,127.0.0.1,::1")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	case "update", "rollback", "uninstall":
		return manager.RunLifecycleScript(args[0], rest)
	default:
		return usage()
	}
}

func printEnv(args []string) error {
	unset := false
	shell := "bash"
	if runtime.GOOS == "windows" {
		shell = "powershell"
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--unset":
			unset = true
		case "--shell":
			if i+1 >= len(args) {
				return usage()
			}
			shell = strings.ToLower(args[i+1])
			i++
		default:
			return usage()
		}
	}
	switch shell {
	case "bash", "zsh", "sh":
		if unset {
			fmt.Println("unset http_proxy https_proxy all_proxy HTTP_PROXY HTTPS_PROXY ALL_PROXY no_proxy NO_PROXY")
			return nil
		}
		fmt.Print("export http_proxy=http://127.0.0.1:7890 https_proxy=http://127.0.0.1:7890 all_proxy=socks5h://127.0.0.1:7890\n")
		fmt.Print("export HTTP_PROXY=$http_proxy HTTPS_PROXY=$https_proxy ALL_PROXY=$all_proxy no_proxy=localhost,127.0.0.1,::1 NO_PROXY=localhost,127.0.0.1,::1\n")
		return nil
	case "fish":
		if unset {
			fmt.Println("set -e http_proxy https_proxy all_proxy HTTP_PROXY HTTPS_PROXY ALL_PROXY no_proxy NO_PROXY")
			return nil
		}
		fmt.Println("set -gx http_proxy http://127.0.0.1:7890; set -gx https_proxy http://127.0.0.1:7890; set -gx all_proxy socks5h://127.0.0.1:7890")
		fmt.Println("set -gx HTTP_PROXY http://127.0.0.1:7890; set -gx HTTPS_PROXY http://127.0.0.1:7890; set -gx ALL_PROXY socks5h://127.0.0.1:7890")
		fmt.Println("set -gx no_proxy localhost,127.0.0.1,::1; set -gx NO_PROXY localhost,127.0.0.1,::1")
		return nil
	case "powershell", "pwsh":
		if unset {
			fmt.Println("Remove-Item Env:http_proxy,Env:https_proxy,Env:all_proxy,Env:HTTP_PROXY,Env:HTTPS_PROXY,Env:ALL_PROXY,Env:no_proxy,Env:NO_PROXY -ErrorAction SilentlyContinue")
			return nil
		}
		fmt.Println(`$env:http_proxy="http://127.0.0.1:7890"; $env:https_proxy="http://127.0.0.1:7890"; $env:all_proxy="socks5h://127.0.0.1:7890"`)
		fmt.Println(`$env:HTTP_PROXY=$env:http_proxy; $env:HTTPS_PROXY=$env:https_proxy; $env:ALL_PROXY=$env:all_proxy; $env:no_proxy="localhost,127.0.0.1,::1"; $env:NO_PROXY="localhost,127.0.0.1,::1"`)
		return nil
	case "cmd":
		if unset {
			for _, k := range []string{"http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "no_proxy", "NO_PROXY"} {
				fmt.Printf("set %s=\n", k)
			}
			return nil
		}
		fmt.Println("set http_proxy=http://127.0.0.1:7890")
		fmt.Println("set https_proxy=http://127.0.0.1:7890")
		fmt.Println("set all_proxy=socks5h://127.0.0.1:7890")
		fmt.Println("set HTTP_PROXY=http://127.0.0.1:7890")
		fmt.Println("set HTTPS_PROXY=http://127.0.0.1:7890")
		fmt.Println("set ALL_PROXY=socks5h://127.0.0.1:7890")
		fmt.Println("set no_proxy=localhost,127.0.0.1,::1")
		fmt.Println("set NO_PROXY=localhost,127.0.0.1,::1")
		return nil
	default:
		return usage()
	}
}

func usage() error { return errors.New("invalid command or arguments; see proxyctl help") }

type delayResult struct {
	Tag     string `json:"tag"`
	Name    string `json:"name,omitempty"`
	DelayMs int    `json:"delay_ms"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
}

func runDelayTests(c manager.Config, tags []string, names map[string]string, testURL string, timeoutMs int) []delayResult {
	results := make([]delayResult, len(tags))
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, tag := range tags {
		wg.Add(1)
		go func(idx int, t string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ms, err := manager.TestDelay(c, t, testURL, timeoutMs)
			r := delayResult{Tag: t, Name: names[t], DelayMs: ms, OK: err == nil}
			if err != nil {
				r.Error = err.Error()
			}
			results[idx] = r
		}(i, tag)
	}
	wg.Wait()
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].OK != results[j].OK {
			return results[i].OK
		}
		if results[i].OK {
			return results[i].DelayMs < results[j].DelayMs
		}
		return results[i].Tag < results[j].Tag
	})
	return results
}

func testNodesCmd(c manager.Config, names map[string]string, args []string) error {
	testURL := manager.DefaultTestURL
	timeoutMs := 5000
	asJSON := false
	target := ""
	for len(args) > 0 {
		switch {
		case args[0] == "--json":
			asJSON = true
		case args[0] == "--url" && len(args) > 1:
			testURL = args[1]
			args = args[1:]
		case args[0] == "--timeout" && len(args) > 1:
			v, err := strconv.Atoi(args[1])
			if err != nil || v <= 0 {
				return usage()
			}
			timeoutMs = v
			args = args[1:]
		case !strings.HasPrefix(args[0], "-") && target == "":
			target = args[0]
		default:
			return usage()
		}
		args = args[1:]
	}
	var tags []string
	if target != "" {
		tag, err := resolve(c, names, target)
		if err != nil {
			return err
		}
		tags = []string{tag}
	} else {
		for _, n := range c.UserOutbounds() {
			tag := n["tag"].(string)
			if tag == manager.DirectTag {
				continue
			}
			tags = append(tags, tag)
		}
		if len(tags) == 0 {
			return errors.New("no proxy nodes to test")
		}
	}
	results := runDelayTests(c, tags, names, testURL, timeoutMs)
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(results)
	}
	fmt.Printf("%-32s %-10s %s\n", "TAG", "DELAY", "NAME / ERROR")
	for _, r := range results {
		if r.OK {
			fmt.Printf("%-32s %-10s %s\n", r.Tag, fmt.Sprintf("%dms", r.DelayMs), r.Name)
		} else {
			info := r.Error
			if r.Name != "" {
				info = r.Name + " (" + r.Error + ")"
			}
			fmt.Printf("%-32s %-10s %s\n", r.Tag, "FAIL", info)
		}
	}
	return nil
}

func pruneNodesLocked(c manager.Config, s sources, testURL string, timeoutMs int) (int, error) {
	selected := activeNode(c)
	var candidates []string
	for _, n := range c.UserOutbounds() {
		tag := n["tag"].(string)
		if tag == manager.DirectTag || tag == selected {
			continue
		}
		candidates = append(candidates, tag)
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	results := runDelayTests(c, candidates, s.names(), testURL, timeoutMs)
	bad := map[string]bool{}
	for _, r := range results {
		if !r.OK {
			bad[r.Tag] = true
		}
	}
	if len(bad) == 0 {
		return 0, nil
	}
	kept := make([]manager.Outbound, 0, len(c.Outbounds))
	for _, n := range c.Outbounds {
		tag, _ := n["tag"].(string)
		if bad[tag] {
			continue
		}
		kept = append(kept, n)
	}
	c.Outbounds = kept
	for i := range s {
		for tag := range bad {
			delete(s[i].Nodes, tag)
		}
	}
	if len(s) > 0 {
		if err := writeSources(s); err != nil {
			return 0, err
		}
	}
	if err := manager.Apply(manager.ConfigPath(), c); err != nil {
		return 0, err
	}
	return len(bad), nil
}

func node(args []string) error {
	if len(args) == 0 {
		return usage()
	}
	if !manager.CanManage() {
		return errors.New("use the proxyctl image user or sudo on the host")
	}
	if err := manager.EnsureUserFiles(); err != nil {
		return err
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
	s, err := readSources()
	if err != nil {
		return err
	}
	names := s.names()
	switch args[0] {
	case "list":
		return listNodes(c, names, args[1:])
	case "test":
		return testNodesCmd(c, names, args[1:])
	case "prune":
		testURL := manager.DefaultTestURL
		timeoutMs := 5000
		rest := args[1:]
		for len(rest) > 0 {
			switch {
			case rest[0] == "--url" && len(rest) > 1:
				testURL = rest[1]
				rest = rest[1:]
			case rest[0] == "--timeout" && len(rest) > 1:
				v, err := strconv.Atoi(rest[1])
				if err != nil || v <= 0 {
					return usage()
				}
				timeoutMs = v
				rest = rest[1:]
			default:
				return usage()
			}
			rest = rest[1:]
		}
		pruned, err := pruneNodesLocked(c, s, testURL, timeoutMs)
		if err != nil {
			return err
		}
		fmt.Printf("Pruned %d unreachable nodes\n", pruned)
		return nil
	case "import":
		if len(args) != 2 {
			return usage()
		}
		var reader io.Reader = os.Stdin
		if args[1] != "-" {
			f, err := os.Open(args[1])
			if err != nil {
				return err
			}
			defer f.Close()
			reader = f
		}
		b, err := manager.ReadLimited(reader)
		if err != nil {
			return err
		}
		nodes, err := manager.ParseNodes(b)
		if err != nil {
			return err
		}
		c.Outbounds = append(c.Outbounds, nodes...)
	case "use":
		if len(args) != 2 {
			return usage()
		}
		var tag string
		if args[1] == "--fastest" {
			var tags []string
			for _, n := range c.UserOutbounds() {
				t := n["tag"].(string)
				if t != manager.DirectTag {
					tags = append(tags, t)
				}
			}
			if len(tags) == 0 {
				return errors.New("no proxy nodes available")
			}
			results := runDelayTests(c, tags, names, manager.DefaultTestURL, 5000)
			if !results[0].OK {
				return errors.New("no reachable proxy nodes found")
			}
			tag = results[0].Tag
			label := tag
			if names[tag] != "" {
				label = fmt.Sprintf("%s (%s)", names[tag], tag)
			}
			fmt.Printf("Fastest node: %s (%dms)\n", label, results[0].DelayMs)
		} else {
			tag, err = resolve(c, names, args[1])
			if err != nil {
				return err
			}
		}
		c.SetSelectedNode(tag)
		hot, err := manager.ApplyHotSwitch(manager.ConfigPath(), c, tag)
		if err != nil {
			return err
		}
		if hot {
			fmt.Printf("Switched to %s (hot)\n", tag)
		} else if manager.IsDockerRuntime() && !manager.DockerManaged() {
			fmt.Println("Configuration saved. Restart the container to apply changes.")
		} else {
			fmt.Printf("Switched to %s\n", tag)
		}
		return nil
	case "remove":
		if len(args) != 2 {
			return usage()
		}
		tag, err := resolve(c, names, args[1])
		if err != nil {
			return err
		}
		if tag == manager.DirectTag {
			return usage()
		}
		if names[tag] != "" {
			return errors.New("managed node: use sub remove <id>")
		}
		if activeNode(c) == tag || c.SelectedNode() == tag {
			return errors.New("select another node before removing the active node")
		}
		found := false
		for i, n := range c.Outbounds {
			if n["tag"] == tag {
				c.Outbounds = append(c.Outbounds[:i], c.Outbounds[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			return errors.New("node not found")
		}
	default:
		return usage()
	}
	if err = manager.Apply(manager.ConfigPath(), c); err != nil {
		return err
	}
	if manager.IsDockerRuntime() && !manager.DockerManaged() {
		fmt.Println("Configuration saved. Restart the container to apply changes.")
		return nil
	}
	fmt.Println("Configuration applied")
	return nil
}
