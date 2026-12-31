package manager

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

const (
	Port           = 7890
	DefaultAPIAddr = "127.0.0.1:9090"
	SelectorTag    = "proxy"
	DirectTag      = "direct"
	MaxConfigBytes = 4 << 20
)

type Outbound map[string]any

type Config struct {
	Log          map[string]any   `json:"log"`
	DNS          map[string]any   `json:"dns,omitempty"`
	Inbounds     []map[string]any `json:"inbounds"`
	Outbounds    []Outbound       `json:"outbounds"`
	Route        map[string]any   `json:"route"`
	Experimental map[string]any   `json:"experimental,omitempty"`
}

var allowedTypes = map[string]bool{
	"socks": true, "http": true, "shadowsocks": true, "vmess": true,
	"vless": true, "trojan": true, "hysteria2": true, "tuic": true,
}

// ValidTag accepts readable UTF-8 node tags (including Chinese and Emoji) while
// blocking control characters, URI/path separators, reserved tags and extreme lengths.
func ValidTag(tag string) bool {
	if tag == "" || len(tag) > 128 || strings.TrimSpace(tag) != tag {
		return false
	}
	if tag == DirectTag || tag == SelectorTag {
		return false
	}
	if strings.Contains(tag, "://") || strings.ContainsAny(tag, "/?#\\") {
		return false
	}
	for _, r := range tag {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func randomSecret() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "proxyctl-fallback-secret"
	}
	return hex.EncodeToString(b[:])
}

func validLoopbackAddr(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return false
	}
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}

func resolveAPIAddr(existing string) string {
	if env := strings.TrimSpace(os.Getenv("PROXYCTL_API_ADDR")); validLoopbackAddr(env) {
		return env
	}
	if validLoopbackAddr(existing) {
		return existing
	}
	return DefaultAPIAddr
}

func DefaultConfig() Config {
	return Config{
		Log: map[string]any{"level": "info"},
		Inbounds: []map[string]any{{
			"type": "mixed", "tag": "mixed-in",
			"listen": "127.0.0.1", "listen_port": Port, "set_system_proxy": false,
		}},
		Outbounds: []Outbound{
			{"type": DirectTag, "tag": DirectTag},
			{"type": "selector", "tag": SelectorTag, "outbounds": []string{DirectTag}, "default": DirectTag},
		},
		Route: map[string]any{"final": SelectorTag},
	}
}

func (c Config) selector() Outbound {
	for _, n := range c.Outbounds {
		if tag, _ := n["tag"].(string); tag == SelectorTag {
			if typ, _ := n["type"].(string); typ == "selector" {
				return n
			}
		}
	}
	return nil
}

// SelectedNode returns the active outbound tag (either from the managed selector
// or migrated from legacy route.final).
func (c Config) SelectedNode() string {
	if sel := c.selector(); sel != nil {
		if def, _ := sel["default"].(string); def != "" {
			return def
		}
	}
	if final, _ := c.Route["final"].(string); final != "" && final != SelectorTag {
		return final
	}
	return DirectTag
}

// SetSelectedNode sets the selected node tag on the managed selector.
func (c *Config) SetSelectedNode(tag string) {
	if sel := c.selector(); sel != nil {
		sel["default"] = tag
		return
	}
	if c.Route == nil {
		c.Route = map[string]any{}
	}
	c.Route["final"] = tag
}

// TunEnabled reports whether the managed TUN inbound is enabled.
func (c Config) TunEnabled() bool {
	for _, in := range c.Inbounds {
		if typ, _ := in["type"].(string); typ == "tun" {
			return true
		}
	}
	return false
}

// SetTunEnabled toggles the managed TUN inbound marker (finalized by Normalize).
func (c *Config) SetTunEnabled(enabled bool) {
	filtered := make([]map[string]any, 0, len(c.Inbounds)+1)
	for _, in := range c.Inbounds {
		if typ, _ := in["type"].(string); typ == "tun" {
			continue
		}
		filtered = append(filtered, in)
	}
	if enabled {
		filtered = append(filtered, map[string]any{"type": "tun", "tag": "tun-in"})
	}
	c.Inbounds = filtered
}

func (c Config) clashAPI() map[string]any {
	if c.Experimental == nil {
		return nil
	}
	m, _ := c.Experimental["clash_api"].(map[string]any)
	return m
}

func (c Config) APIAddr() string {
	if api := c.clashAPI(); api != nil {
		if addr, _ := api["external_controller"].(string); addr != "" {
			return addr
		}
	}
	return resolveAPIAddr("")
}

func (c Config) APISecret() string {
	if api := c.clashAPI(); api != nil {
		if sec, _ := api["secret"].(string); sec != "" {
			return sec
		}
	}
	return ""
}

// UserOutbounds returns direct plus all user-managed proxy nodes (excluding the internal selector).
func (c Config) UserOutbounds() []Outbound {
	out := make([]Outbound, 0, len(c.Outbounds))
	for _, n := range c.Outbounds {
		tag, _ := n["tag"].(string)
		typ, _ := n["type"].(string)
		if tag == SelectorTag && typ == "selector" {
			continue
		}
		out = append(out, n)
	}
	return out
}

func (c Config) HasNode(tag string) bool {
	for _, n := range c.UserOutbounds() {
		if t, _ := n["tag"].(string); t == tag {
			return true
		}
	}
	return false
}

func ReadLimited(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxConfigBytes {
		return nil, errors.New("configuration exceeds 4 MiB")
	}
	return b, nil
}

func decode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}

// Normalize rebuilds managed fields (inbounds, selector, clash_api, optional TUN/DNS/route)
// using the persisted rules.json configuration.
func Normalize(c Config) (Config, error) {
	rc, err := LoadRuleConfig()
	if err != nil {
		return Config{}, err
	}
	return NormalizeWithRules(c, rc)
}

// NormalizeWithRules rebuilds managed fields using an explicit RuleConfig.
func NormalizeWithRules(c Config, rc RuleConfig) (Config, error) {
	selected := c.SelectedNode()
	tun := c.TunEnabled()
	existingAddr := ""
	existingSecret := ""
	if api := c.clashAPI(); api != nil {
		existingAddr, _ = api["external_controller"].(string)
		existingSecret, _ = api["secret"].(string)
	}
	if existingSecret == "" {
		existingSecret = randomSecret()
	}
	if rc.Mode == "" {
		rc.Mode = RouteModeGlobal
	}
	if !ValidRouteMode(rc.Mode) {
		return Config{}, fmt.Errorf("invalid routing mode %q", rc.Mode)
	}

	result := Config{
		Log: map[string]any{"level": "info"},
		Inbounds: []map[string]any{{
			"type": "mixed", "tag": "mixed-in",
			"listen": "127.0.0.1", "listen_port": Port, "set_system_proxy": false,
		}},
		Outbounds: []Outbound{{"type": DirectTag, "tag": DirectTag}},
		Route:     map[string]any{"final": SelectorTag},
		Experimental: map[string]any{
			"clash_api": map[string]any{
				"external_controller": resolveAPIAddr(existingAddr),
				"secret":              existingSecret,
			},
		},
	}

	seen := map[string]bool{DirectTag: true}
	selectorTags := []string{DirectTag}
	for _, n := range c.Outbounds {
		tag, _ := n["tag"].(string)
		typ, _ := n["type"].(string)
		if tag == DirectTag && typ == DirectTag {
			continue
		}
		if tag == SelectorTag && typ == "selector" {
			continue
		}
		if !ValidTag(tag) || seen[tag] {
			return Config{}, fmt.Errorf("invalid or duplicate node tag %q", tag)
		}
		if !allowedTypes[typ] {
			return Config{}, fmt.Errorf("unsupported outbound type %q", typ)
		}
		server, _ := n["server"].(string)
		if server == "" {
			return Config{}, fmt.Errorf("node %q requires server", tag)
		}
		if _, ok := n["server_port"]; !ok {
			return Config{}, fmt.Errorf("node %q requires server_port", tag)
		}
		seen[tag] = true
		selectorTags = append(selectorTags, tag)
		result.Outbounds = append(result.Outbounds, n)
	}

	if !seen[selected] {
		return Config{}, fmt.Errorf("unknown selected node %q", selected)
	}

	result.Outbounds = append(result.Outbounds, Outbound{
		"type":      "selector",
		"tag":       SelectorTag,
		"outbounds": selectorTags,
		"default":   selected,
	})

	if tun {
		tunInbound := map[string]any{
			"type":         "tun",
			"tag":          "tun-in",
			"address":      []string{"172.19.0.1/30"},
			"auto_route":   true,
			"strict_route": true,
			"stack":        "mixed",
		}
		// macOS requires utun[0-9]* interface names (or omitted for kernel auto-assignment).
		if runtime.GOOS != "darwin" {
			tunInbound["interface_name"] = "proxyctl0"
		}
		result.Inbounds = append(result.Inbounds, tunInbound)
	}

	needRouting := tun || rc.Mode != RouteModeGlobal || len(rc.Rules) > 0
	if needRouting {
		if rc.Mode == RouteModeRule && !RuleSetsReady() {
			return Config{}, errors.New("rule-set files missing (geosite-cn.srs / geoip-cn.srs); run 'proxyctl rule update'")
		}

		// Build DNS rules: custom domain rules first (highest priority), then upstream geosite-cn.
		var dnsRules []map[string]any
		for _, r := range rc.Rules {
			if !r.IsDomainMatcher() {
				continue
			}
			switch r.Action {
			case "proxy":
				dnsRules = append(dnsRules, map[string]any{
					r.Type:   []string{r.Value},
					"server": "dns-remote",
				})
			case "direct":
				dnsRules = append(dnsRules, map[string]any{
					r.Type:   []string{r.Value},
					"server": "dns-local",
				})
			}
		}
		if rc.Mode == RouteModeRule {
			dnsRules = append(dnsRules, map[string]any{
				"rule_set": "geosite-cn",
				"server":   "dns-local",
			})
		}

		dnsFinal := "dns-remote"
		if rc.Mode == RouteModeDirect {
			dnsFinal = "dns-local"
		}
		dnsObj := map[string]any{
			"servers": []map[string]any{
				{
					"type": "local",
					"tag":  "dns-local",
				},
				{
					"type":   "https",
					"tag":    "dns-remote",
					"server": "1.1.1.1",
					"detour": SelectorTag,
				},
			},
			"final": dnsFinal,
		}
		if len(dnsRules) > 0 {
			dnsObj["rules"] = dnsRules
		}
		result.DNS = dnsObj

		// Build route rules strictly top-to-bottom:
		// 1. sniff & hijack-dns
		// 2. private IPs -> direct
		// 3. user custom rules (override upstream!)
		// 4. upstream geosite-cn & geoip-cn -> direct (in rule mode)
		routeRules := []map[string]any{
			{"action": "sniff"},
			{"protocol": "dns", "action": "hijack-dns"},
			{"ip_is_private": true, "outbound": DirectTag},
		}
		for _, r := range rc.Rules {
			entry := map[string]any{
				r.Type: []string{r.Value},
			}
			switch r.Action {
			case "block":
				entry["action"] = "reject"
			case "direct":
				entry["outbound"] = DirectTag
			case "proxy":
				entry["outbound"] = SelectorTag
			default:
				continue
			}
			routeRules = append(routeRules, entry)
		}
		if rc.Mode == RouteModeRule {
			routeRules = append(routeRules, map[string]any{
				"rule_set": []string{"geosite-cn", "geoip-cn"},
				"outbound": DirectTag,
			})
		}

		finalOutbound := SelectorTag
		if rc.Mode == RouteModeDirect {
			finalOutbound = DirectTag
		}
		routeObj := map[string]any{
			"default_domain_resolver": "dns-local",
			"rules":                   routeRules,
			"final":                   finalOutbound,
		}
		if tun {
			routeObj["auto_detect_interface"] = true
		}
		if rc.Mode == RouteModeRule {
			routeObj["rule_set"] = []map[string]any{
				{
					"type":   "local",
					"tag":    "geosite-cn",
					"format": "binary",
					"path":   GeositeCNPath(),
				},
				{
					"type":   "local",
					"tag":    "geoip-cn",
					"format": "binary",
					"path":   GeoipCNPath(),
				},
			}
		}
		result.Route = routeObj
	}

	return result, nil
}

func Load(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	b, err := ReadLimited(f)
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := decode(b, &c); err != nil {
		return Config{}, errors.New("invalid managed configuration JSON")
	}
	return Normalize(c)
}

// ParseNodes accepts a single outbound, an array, or a native sing-box document
// containing outbounds. Only supported proxy outbounds are imported.
func ParseNodes(b []byte) ([]Outbound, error) {
	b = bytes.TrimSpace(b)
	var nodes []Outbound
	if len(b) == 0 {
		return nil, errors.New("empty import")
	}
	if b[0] == '[' {
		if err := decode(b, &nodes); err != nil {
			return nil, errors.New("invalid outbound array")
		}
	} else {
		var obj map[string]json.RawMessage
		if err := decode(b, &obj); err != nil {
			return nil, errors.New("invalid JSON import")
		}
		if raw, ok := obj["outbounds"]; ok {
			if err := decode(raw, &nodes); err != nil {
				return nil, errors.New("invalid outbounds")
			}
		} else {
			var n Outbound
			if err := decode(b, &n); err != nil {
				return nil, errors.New("invalid outbound")
			}
			nodes = []Outbound{n}
		}
	}
	var result []Outbound
	for _, n := range nodes {
		typ, _ := n["type"].(string)
		if typ == DirectTag || typ == "block" || typ == "selector" || typ == "urltest" || typ == "dns" {
			continue
		}
		result = append(result, n)
	}
	if len(result) == 0 {
		return nil, errors.New("no proxy nodes found")
	}
	c := DefaultConfig()
	c.Outbounds = append(c.Outbounds, result...)
	normalized, err := NormalizeWithRules(c, DefaultRuleConfig())
	if err != nil {
		return nil, err
	}
	user := normalized.UserOutbounds()
	return user[1:], nil
}

func Encode(c Config) ([]byte, error) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Stage creates a private file on the same filesystem for atomic replacement.
func Stage(path string, data []byte) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".proxyctl-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	ok := false
	defer func() {
		f.Close()
		if !ok {
			os.Remove(name)
		}
	}()
	if err = f.Chmod(0600); err != nil {
		return "", err
	}
	if _, err = f.Write(data); err != nil {
		return "", err
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	ok = true
	return name, nil
}
