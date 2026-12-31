package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/qichendev/proxyctl/internal/manager"
)

type source struct {
	ID        int
	Name, URL string
	Nodes     map[string]string
}
type sources []source

func readSources() (sources, error) {
	var s sources
	b, e := os.ReadFile(manager.SourcePath())
	if os.IsNotExist(e) {
		return s, nil
	}
	if e != nil || json.Unmarshal(b, &s) != nil {
		return nil, errors.New("cannot read subscription metadata")
	}
	return s, nil
}

func writeSources(s sources) error {
	next, err := json.Marshal(s)
	if err != nil {
		return err
	}
	sp := manager.SourcePath()
	tmp, err := manager.Stage(sp, next)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, sp)
}

func (s sources) names() map[string]string {
	m := map[string]string{}
	for _, v := range s {
		for k, n := range v.Nodes {
			m[k] = n
		}
	}
	return m
}

func activeNode(c manager.Config) string {
	if now, err := manager.CurrentNode(c); err == nil && now != "" {
		return now
	}
	return c.SelectedNode()
}

func listNodes(c manager.Config, names map[string]string, args []string) error {
	filter := ""
	asJSON := false
	for len(args) > 0 {
		switch {
		case args[0] == "--json":
			asJSON = true
		case args[0] == "--filter" && len(args) > 1:
			filter = strings.ToLower(args[1])
			args = args[1:]
		default:
			return usage()
		}
		args = args[1:]
	}
	selected := activeNode(c)
	rows := []map[string]any{}
	if !asJSON {
		fmt.Printf("%-32s %-16s %-9s #   NAME\n", "TAG", "TYPE", "SELECTED")
	}
	for i, n := range c.UserOutbounds() {
		tag := n["tag"].(string)
		name := names[tag]
		if !strings.Contains(strings.ToLower(tag+" "+name), filter) {
			continue
		}
		active := selected == tag
		if asJSON {
			rows = append(rows, map[string]any{"tag": tag, "type": n["type"], "selected": active, "number": i, "name": name})
		} else {
			fmt.Printf("%-32s %-16s %-9t %-3d %s\n", tag, n["type"], active, i, name)
		}
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(rows)
	}
	return nil
}

func resolve(c manager.Config, names map[string]string, q string) (string, error) {
	user := c.UserOutbounds()
	for _, n := range user {
		if n["tag"] == q {
			return q, nil
		}
	}
	if i, e := strconv.Atoi(q); e == nil && i >= 0 && i < len(user) {
		return user[i]["tag"].(string), nil
	}
	found := ""
	for _, n := range user {
		tag := n["tag"].(string)
		name := names[tag]
		if name == "" {
			name = tag
		}
		if q != "" && (name == q || strings.HasSuffix(name, " "+q)) {
			if found != "" {
				return "", errors.New("ambiguous name: use tag")
			}
			found = tag
		}
	}
	if found == "" {
		return "", errors.New("node not found")
	}
	return found, nil
}

func download(raw string) ([]byte, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "127.0.0.1")) {
		return nil, errors.New("expected HTTPS subscription URL")
	}
	req, e := http.NewRequest("GET", raw, nil)
	if e != nil {
		return nil, errors.New("invalid subscription URL")
	}
	req.Header.Set("User-Agent", "sing-box/1.13.10")
	client := http.Client{
		Timeout: 45 * time.Second,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 5 || r.URL.Scheme != "https" || r.URL.Host != u.Host {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, errors.New("subscription request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("subscription HTTP %d", resp.StatusCode)
	}
	b, e := manager.ReadLimited(resp.Body)
	if e != nil {
		return nil, errors.New("download failed or exceeds 4 MiB")
	}
	return b, nil
}

func valid(nodes []manager.Outbound) bool {
	c := manager.DefaultConfig()
	c.Outbounds = append(c.Outbounds, nodes...)
	c, e := manager.NormalizeWithRules(c, manager.DefaultRuleConfig())
	if e != nil {
		return false
	}
	b, e := manager.Encode(c)
	if e != nil {
		return false
	}
	tmp, e := manager.Stage(manager.ConfigPath(), b)
	if e != nil {
		return false
	}
	defer os.Remove(tmp)
	return manager.Check(tmp) == nil
}

func refresh(v *source) ([]manager.Outbound, error) {
	fmt.Fprintf(os.Stderr, "Downloading subscription #%d...\n", v.ID)
	b, e := download(v.URL)
	if e != nil {
		return nil, e
	}
	input := parseFeed(b)
	if len(input) > 1000 {
		return nil, errors.New("subscription exceeds 1000 entries")
	}
	v.Nodes = map[string]string{}
	var nodes []manager.Outbound
	for _, n := range input {
		name := strings.TrimSpace(str(n["tag"]))
		if !usable(n, name) {
			continue
		}
		tag := fmt.Sprintf("sub-%d-%x", v.ID, sha256.Sum256([]byte(name)))
		tag = tag[:28]
		if v.Nodes[tag] != "" {
			continue
		}
		n["tag"] = tag
		c := manager.DefaultConfig()
		c.Outbounds = append(c.Outbounds, n)
		if _, e := manager.NormalizeWithRules(c, manager.DefaultRuleConfig()); e != nil {
			continue
		}
		v.Nodes[tag] = name
		nodes = append(nodes, n)
	}
	if len(nodes) > 0 && !valid(nodes) {
		good := nodes[:0]
		for _, n := range nodes {
			if valid([]manager.Outbound{n}) {
				good = append(good, n)
			} else {
				delete(v.Nodes, n["tag"].(string))
			}
		}
		nodes = good
	}
	if len(nodes) == 0 {
		return nil, errors.New("no valid proxy nodes; configuration unchanged")
	}
	fmt.Fprintf(os.Stderr, "%d valid nodes, %d skipped\n", len(nodes), len(input)-len(nodes))
	return nodes, nil
}

func subscription(a []string) error {
	if len(a) == 0 {
		return usage()
	}
	if !manager.CanManage() {
		return errors.New("use sudo or the image user")
	}
	if err := manager.EnsureUserFiles(); err != nil {
		return err
	}
	unlock, e := manager.Lock()
	if e != nil {
		return e
	}
	defer unlock()
	s, e := readSources()
	if e != nil {
		return e
	}
	c, e := manager.Load(manager.ConfigPath())
	if e != nil {
		return e
	}
	old, _ := json.Marshal(s)
	target := 0
	doPrune := false
	switch a[0] {
	case "list":
		if len(a) != 1 {
			return usage()
		}
		fmt.Println("ID NAME NODES")
		for _, v := range s {
			fmt.Println(v.ID, v.Name, len(v.Nodes))
		}
		return nil
	case "add":
		if len(a) != 2 && !(len(a) == 4 && a[2] == "--name") {
			return usage()
		}
		raw := a[1]
		if raw == "-" {
			b, e := manager.ReadLimited(os.Stdin)
			if e != nil {
				return e
			}
			raw = strings.TrimSpace(string(b))
		}
		if len(raw) > 8192 {
			return usage()
		}
		target = 1
		for _, v := range s {
			if v.URL == raw {
				return errors.New("already subscribed")
			}
			if v.ID >= target {
				target = v.ID + 1
			}
		}
		name := fmt.Sprintf("sub-%d", target)
		if len(a) == 4 {
			name = a[3]
		}
		if !regexp.MustCompile(`^[\pL\pN_.-]{1,64}$`).MatchString(name) {
			return errors.New("invalid subscription name")
		}
		for _, v := range s {
			if v.Name == name {
				return errors.New("duplicate subscription name")
			}
		}
		s = append(s, source{ID: target, Name: name, URL: raw})
	case "remove":
		if len(a) != 2 {
			return usage()
		}
		target, e = strconv.Atoi(a[1])
		if e != nil || target <= 0 {
			return usage()
		}
	case "update":
		rest := a[1:]
		for _, arg := range rest {
			if arg == "--prune" {
				doPrune = true
				continue
			}
			if target != 0 {
				return usage()
			}
			target, e = strconv.Atoi(arg)
			if e != nil || target <= 0 {
				return usage()
			}
		}
	default:
		return usage()
	}

	changed := false
	var keep sources
	for _, v := range s {
		if target != 0 && target != v.ID {
			keep = append(keep, v)
			continue
		}
		changed = true
		rest := c.Outbounds[:0]
		for _, n := range c.Outbounds {
			tag, _ := n["tag"].(string)
			if v.Nodes[tag] == "" {
				rest = append(rest, n)
			}
		}
		c.Outbounds = rest
		if a[0] == "remove" {
			continue
		}
		nodes, e := refresh(&v)
		if e != nil {
			return e
		}
		keep = append(keep, v)
		c.Outbounds = append(c.Outbounds, nodes...)
	}
	if !changed {
		return errors.New("subscription not found")
	}
	c, e = manager.Normalize(c)
	if e != nil {
		return errors.New("active node missing or tag conflict; select another node first")
	}
	data, e := manager.Encode(c)
	if e != nil || len(data) > manager.MaxConfigBytes {
		return errors.New("configuration too large")
	}
	next, _ := json.Marshal(keep)
	sp := manager.SourcePath()
	backup, e := manager.Stage(sp, old)
	if e != nil {
		return e
	}
	defer os.Remove(backup)
	tmp, e := manager.Stage(sp, next)
	if e != nil {
		return e
	}
	defer os.Remove(tmp)
	if e = os.Rename(tmp, sp); e != nil {
		return e
	}
	if e = manager.Apply(manager.ConfigPath(), c); e != nil {
		return errors.Join(e, os.Rename(backup, sp))
	}
	if doPrune {
		pruned, err := pruneNodesLocked(c, keep, manager.DefaultTestURL, 5000)
		if err != nil {
			fmt.Fprintln(os.Stderr, "prune warning:", err)
		} else {
			fmt.Fprintf(os.Stderr, "Pruned %d unreachable nodes\n", pruned)
		}
	}
	if manager.IsDockerRuntime() && !manager.DockerManaged() {
		fmt.Println("Subscriptions saved. Restart the container to apply changes.")
	} else {
		fmt.Println("Subscriptions applied")
	}
	return nil
}
