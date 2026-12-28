package manager

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

const ConfigPath = "/etc/proxyctl/config.json"
const CorePath = "/opt/proxyctl/current/sing-box"
const Port = 7890
const MaxConfigBytes = 4 << 20

type Outbound map[string]any

type Config struct {
	Log       map[string]any    `json:"log"`
	Inbounds  []map[string]any  `json:"inbounds"`
	Outbounds []Outbound        `json:"outbounds"`
	Route     map[string]string `json:"route"`
}

var validTag = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
var allowedTypes = map[string]bool{
	"socks": true, "http": true, "shadowsocks": true, "vmess": true,
	"vless": true, "trojan": true, "hysteria2": true, "tuic": true,
}

func DefaultConfig() Config {
	return Config{
		Log: map[string]any{"level": "info"},
		Inbounds: []map[string]any{{"type": "mixed", "tag": "mixed-in",
			"listen": "127.0.0.1", "listen_port": Port, "set_system_proxy": false}},
		Outbounds: []Outbound{{"type": "direct", "tag": "direct"}},
		Route: map[string]string{"final": "direct"},
	}
}

func ReadLimited(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxConfigBytes+1))
	if err != nil { return nil, err }
	if len(b) > MaxConfigBytes { return nil, errors.New("configuration exceeds 4 MiB") }
	return b, nil
}

func decode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil { return err }
	if d.Decode(new(any)) != io.EOF { return errors.New("unexpected trailing JSON") }
	return nil
}

// Rebuild managed fields so imports cannot create public listeners, routing rules,
// privileged TUN interfaces or arbitrary experimental settings.
func Normalize(c Config) (Config, error) {
	result := DefaultConfig()
	seen := map[string]bool{"direct": true}
	for _, n := range c.Outbounds {
		tag, _ := n["tag"].(string)
		typ, _ := n["type"].(string)
		if tag == "direct" && typ == "direct" { continue }
		if !validTag.MatchString(tag) || seen[tag] {
			return Config{}, fmt.Errorf("invalid or duplicate node tag %q", tag)
		}
		if !allowedTypes[typ] { return Config{}, fmt.Errorf("unsupported outbound type %q", typ) }
		server, _ := n["server"].(string)
		if server == "" { return Config{}, fmt.Errorf("node %q requires server", tag) }
		if _, ok := n["server_port"]; !ok { return Config{}, fmt.Errorf("node %q requires server_port", tag) }
		seen[tag] = true
		result.Outbounds = append(result.Outbounds, n)
	}
	final := c.Route["final"]
	if !seen[final] { return Config{}, fmt.Errorf("unknown selected node %q", final) }
	result.Route["final"] = final
	return result, nil
}

func Load(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil { return Config{}, err }
	defer f.Close()
	b, err := ReadLimited(f)
	if err != nil { return Config{}, err }
	var c Config
	if err := decode(b, &c); err != nil { return Config{}, errors.New("invalid managed configuration JSON") }
	return Normalize(c)
}

// Import accepts a single outbound, an array, or a native sing-box document
// containing outbounds. Only supported proxy outbounds are imported.
func ParseNodes(b []byte) ([]Outbound, error) {
	b = bytes.TrimSpace(b)
	var nodes []Outbound
	if len(b) == 0 { return nil, errors.New("empty import") }
	if b[0] == '[' {
		if err := decode(b, &nodes); err != nil { return nil, errors.New("invalid outbound array") }
	} else {
		var obj map[string]json.RawMessage
		if err := decode(b, &obj); err != nil { return nil, errors.New("invalid JSON import") }
		if raw, ok := obj["outbounds"]; ok {
			if err := decode(raw, &nodes); err != nil { return nil, errors.New("invalid outbounds") }
		} else {
			var n Outbound
			if err := decode(b, &n); err != nil { return nil, errors.New("invalid outbound") }
			nodes = []Outbound{n}
		}
	}
	var result []Outbound
	for _, n := range nodes {
		typ, _ := n["type"].(string)
		if typ == "direct" || typ == "block" || typ == "selector" || typ == "urltest" || typ == "dns" { continue }
		result = append(result, n)
	}
	if len(result) == 0 { return nil, errors.New("no proxy nodes found") }
	c := DefaultConfig()
	c.Outbounds = append(c.Outbounds, result...)
	normalized, err := Normalize(c)
	if err != nil { return nil, err }
	return normalized.Outbounds[1:], nil
}

func Encode(c Config) ([]byte, error) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil { return nil, err }
	return append(b, '\n'), nil
}

// Stage creates a private file on the same filesystem for atomic replacement.
func Stage(path string, data []byte) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".proxyctl-*")
	if err != nil { return "", err }
	name := f.Name()
	ok := false
	defer func(){ f.Close(); if !ok { os.Remove(name) } }()
	if err = f.Chmod(0600); err != nil { return "", err }
	if _, err = f.Write(data); err != nil { return "", err }
	if err = f.Sync(); err != nil { return "", err }
	if err = f.Close(); err != nil { return "", err }
	ok = true
	return name, nil
}
