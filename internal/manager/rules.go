package manager

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	RouteModeGlobal = "global"
	RouteModeRule   = "rule"
	RouteModeDirect = "direct"

	GeositeCNURL = "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs"
	GeoipCNURL   = "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs"

	maxSRSBytes = 16 << 20
)

var defaultRuleMirrors = []string{
	"https://gh-proxy.com",
	"https://ghfast.top",
	"https://ghproxy.net",
}

// CustomRule defines a user-managed routing override evaluated before upstream CN rule-sets.
type CustomRule struct {
	ID     int    `json:"id"`
	Action string `json:"action"` // direct | proxy | block
	Type   string `json:"type"`   // domain | domain_suffix | domain_keyword | ip_cidr | process_name
	Value  string `json:"value"`
	Note   string `json:"note,omitempty"`
}

// RuleConfig stores the active routing mode and ordered user custom rules.
type RuleConfig struct {
	Mode  string       `json:"mode"`
	Rules []CustomRule `json:"rules,omitempty"`
}

func DefaultRuleConfig() RuleConfig {
	if RuleSetsReady() {
		return RuleConfig{Mode: RouteModeRule}
	}
	return RuleConfig{Mode: RouteModeGlobal}
}

// GlobalRuleConfig returns a minimal global-mode config with no rule-set dependency
// (used when validating individual imported outbounds).
func GlobalRuleConfig() RuleConfig {
	return RuleConfig{Mode: RouteModeGlobal}
}

func ValidRouteMode(mode string) bool {
	return mode == RouteModeGlobal || mode == RouteModeRule || mode == RouteModeDirect
}

// NormalizeRuleType maps user-friendly matcher shorthands to sing-box rule fields.
func NormalizeRuleType(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "domain", "full":
		return "domain", true
	case "domain_suffix", "suffix":
		return "domain_suffix", true
	case "domain_keyword", "keyword":
		return "domain_keyword", true
	case "ip_cidr", "ip", "cidr":
		return "ip_cidr", true
	case "process_name", "process", "app":
		return "process_name", true
	default:
		return "", false
	}
}

// ValidateCustomRule validates and canonicalizes a custom rule entry.
func ValidateCustomRule(r CustomRule) (CustomRule, error) {
	r.Action = strings.ToLower(strings.TrimSpace(r.Action))
	switch r.Action {
	case "direct", "proxy", "block":
	default:
		return r, errors.New("invalid action: expected direct, proxy, or block")
	}
	typ, ok := NormalizeRuleType(r.Type)
	if !ok {
		return r, errors.New("invalid matcher: expected domain, suffix, keyword, ip, or process")
	}
	r.Type = typ
	r.Value = strings.TrimSpace(r.Value)
	r.Note = strings.TrimSpace(r.Note)
	if r.Value == "" || len(r.Value) > 256 {
		return r, errors.New("invalid rule value")
	}
	switch r.Type {
	case "domain", "domain_suffix":
		r.Value = strings.TrimPrefix(strings.ToLower(r.Value), ".")
		if r.Value == "" || strings.ContainsAny(r.Value, " \t\r\n/:?#\\") {
			return r, fmt.Errorf("invalid domain value %q", r.Value)
		}
	case "domain_keyword":
		r.Value = strings.ToLower(r.Value)
		if strings.ContainsAny(r.Value, " \t\r\n") {
			return r, fmt.Errorf("invalid domain keyword %q", r.Value)
		}
	case "ip_cidr":
		if strings.Contains(r.Value, "/") {
			if _, network, err := net.ParseCIDR(r.Value); err != nil {
				return r, fmt.Errorf("invalid CIDR %q", r.Value)
			} else {
				r.Value = network.String()
			}
		} else {
			ip := net.ParseIP(r.Value)
			if ip == nil {
				return r, fmt.Errorf("invalid IP or CIDR %q", r.Value)
			}
			if ip.To4() != nil {
				r.Value = ip.To4().String() + "/32"
			} else {
				r.Value = ip.String() + "/128"
			}
		}
	case "process_name":
		if strings.ContainsAny(r.Value, "\r\n") {
			return r, fmt.Errorf("invalid process name %q", r.Value)
		}
	}
	return r, nil
}

func (r CustomRule) IsDomainMatcher() bool {
	return r.Type == "domain" || r.Type == "domain_suffix" || r.Type == "domain_keyword"
}

// LoadRuleConfig loads rules.json; returns default global mode if the file does not exist.
func LoadRuleConfig() (RuleConfig, error) {
	b, err := os.ReadFile(RulesConfigPath())
	if os.IsNotExist(err) {
		return DefaultRuleConfig(), nil
	}
	if err != nil {
		return DefaultRuleConfig(), err
	}
	var rc RuleConfig
	if err := json.Unmarshal(b, &rc); err != nil {
		return DefaultRuleConfig(), errors.New("invalid rules.json")
	}
	if rc.Mode == "" {
		rc.Mode = RouteModeGlobal
	}
	if !ValidRouteMode(rc.Mode) {
		return DefaultRuleConfig(), fmt.Errorf("invalid routing mode %q in rules.json", rc.Mode)
	}
	return rc, nil
}

// SaveRuleConfig atomically persists rules.json.
func SaveRuleConfig(rc RuleConfig) error {
	if !ValidRouteMode(rc.Mode) {
		return fmt.Errorf("invalid routing mode %q", rc.Mode)
	}
	data, err := json.MarshalIndent(rc, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := RulesConfigPath()
	tmp, err := Stage(path, data)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ChownToConfigOwner(path)
	return nil
}

// RuleSetsReady reports whether both geosite-cn.srs and geoip-cn.srs exist and have valid SRS headers.
func RuleSetsReady() bool {
	for _, p := range []string{GeositeCNPath(), GeoipCNPath()} {
		f, err := os.Open(p)
		if err != nil {
			return false
		}
		var hdr [4]byte
		n, err := io.ReadFull(f, hdr[:])
		f.Close()
		if err != nil || n < 4 || !bytes.Equal(hdr[:3], []byte("SRS")) {
			return false
		}
	}
	return true
}

type RuleSetInfo struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Present bool   `json:"present"`
	Size    int64  `json:"size,omitempty"`
	ModTime string `json:"updated_at,omitempty"`
}

func InspectRuleSets() []RuleSetInfo {
	items := []struct{ name, path string }{
		{"geosite-cn", GeositeCNPath()},
		{"geoip-cn", GeoipCNPath()},
	}
	out := make([]RuleSetInfo, 0, len(items))
	for _, it := range items {
		info := RuleSetInfo{Name: it.name, Path: it.path}
		if st, err := os.Stat(it.path); err == nil && !st.IsDir() {
			info.Present = true
			info.Size = st.Size()
			info.ModTime = st.ModTime().Format(time.RFC3339)
		}
		out = append(out, info)
	}
	return out
}

func ruleMirrorCandidates(mirror string) ([]string, error) {
	m := strings.TrimSpace(mirror)
	if m == "" {
		m = strings.TrimSpace(os.Getenv("PROXYCTL_GH_MIRROR"))
	}
	if m == "" || strings.EqualFold(m, "auto") {
		return append([]string{"DIRECT"}, defaultRuleMirrors...), nil
	}
	switch strings.ToLower(m) {
	case "direct", "none", "off":
		return []string{"DIRECT"}, nil
	}
	if strings.HasPrefix(m, "https://") {
		return []string{strings.TrimRight(m, "/")}, nil
	}
	return nil, errors.New("invalid --mirror value (expected auto, direct, or https://...)")
}

func fetchSRS(rawURL string, candidates []string, preferred *string) ([]byte, error) {
	ordered := make([]string, 0, len(candidates))
	if *preferred != "" {
		ordered = append(ordered, *preferred)
	}
	for _, c := range candidates {
		if c != *preferred {
			ordered = append(ordered, c)
		}
	}

	var lastErr error
	for _, src := range ordered {
		fullURL := rawURL
		label := "GitHub"
		timeout := 25 * time.Second
		if src == "DIRECT" {
			if len(candidates) > 1 {
				timeout = 10 * time.Second
			}
		} else {
			fullURL = src + "/" + rawURL
			label = src
		}
		req, err := http.NewRequest(http.MethodGet, fullURL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "proxyctl")
		client := &http.Client{Timeout: timeout}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", label, err)
			continue
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, maxSRSBytes+1))
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("%s: %w", label, readErr)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("%s: HTTP %d", label, resp.StatusCode)
			continue
		}
		if len(b) > maxSRSBytes {
			lastErr = fmt.Errorf("%s: rule-set exceeds 16 MiB", label)
			continue
		}
		// Binary sing-box rule-set (.srs) always starts with 3-byte ASCII magic "SRS" + version byte.
		if len(b) <= 4 || !bytes.Equal(b[:3], []byte("SRS")) {
			lastErr = fmt.Errorf("%s: invalid SRS binary payload", label)
			continue
		}
		*preferred = src
		return b, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no download sources available")
	}
	return nil, lastErr
}

// UpdateRuleSets downloads the latest upstream geosite-cn.srs and geoip-cn.srs
// using direct GitHub with automatic multi-mirror fallback, validates SRS magic headers,
// and atomically installs them into RulesDir().
func UpdateRuleSets(mirror string) error {
	candidates, err := ruleMirrorCandidates(mirror)
	if err != nil {
		return err
	}
	dir := RulesDir()
	dirPerm := os.FileMode(0700)
	filePerm := os.FileMode(0600)
	if IsSystemdRuntime() {
		dirPerm = 0755
		filePerm = 0644
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	if IsSystemdRuntime() {
		_ = os.Chmod(dir, 0755)
	}

	preferred := ""
	targets := []struct {
		name string
		url  string
		path string
	}{
		{"geosite-cn.srs", GeositeCNURL, GeositeCNPath()},
		{"geoip-cn.srs", GeoipCNURL, GeoipCNPath()},
	}
	for _, t := range targets {
		fmt.Fprintf(os.Stderr, "Downloading %s...\n", t.name)
		data, err := fetchSRS(t.url, candidates, &preferred)
		if err != nil {
			return fmt.Errorf("failed to download %s: %w", t.name, err)
		}
		f, err := os.CreateTemp(filepath.Dir(t.path), ".srs-*")
		if err != nil {
			return err
		}
		tmp := f.Name()
		_, wErr := f.Write(data)
		cErr := f.Close()
		if wErr != nil || cErr != nil {
			os.Remove(tmp)
			if wErr != nil {
				return wErr
			}
			return cErr
		}
		if err := os.Chmod(tmp, filePerm); err != nil {
			os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, t.path); err != nil {
			os.Remove(tmp)
			return err
		}
		ChownToConfigOwner(t.path)
		srcLabel := "GitHub"
		if preferred != "" && preferred != "DIRECT" {
			srcLabel = preferred
		}
		fmt.Fprintf(os.Stderr, "  Saved %s (%d bytes via %s)\n", t.name, len(data), srcLabel)
	}
	return nil
}
