package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/qichendev/proxyctl/internal/manager"
)

func modeCmd(args []string) error {
	if len(args) > 1 {
		return usage()
	}
	if !manager.CanManage() {
		return errors.New("use the proxyctl image user or sudo on the host")
	}
	if err := manager.EnsureUserFiles(); err != nil {
		return err
	}
	if len(args) == 0 {
		rc, err := manager.LoadRuleConfig()
		if err != nil {
			return err
		}
		fmt.Println(rc.Mode)
		return nil
	}

	target := strings.ToLower(strings.TrimSpace(args[0]))
	if !manager.ValidRouteMode(target) {
		return errors.New("invalid mode: expected rule, global, or direct")
	}

	unlock, err := manager.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	if target == manager.RouteModeRule && !manager.RuleSetsReady() {
		fmt.Fprintln(os.Stderr, "Rule-set files not found locally; downloading geosite-cn and geoip-cn...")
		if err := manager.UpdateRuleSets(""); err != nil {
			return err
		}
	}

	oldRC, err := manager.LoadRuleConfig()
	if err != nil {
		return err
	}
	c, err := manager.Load(manager.ConfigPath())
	if err != nil {
		return err
	}
	newRC := oldRC
	newRC.Mode = target
	if err := manager.SaveRuleConfig(newRC); err != nil {
		return err
	}
	if err := manager.Apply(manager.ConfigPath(), c); err != nil {
		_ = manager.SaveRuleConfig(oldRC)
		return err
	}
	switch target {
	case manager.RouteModeRule:
		fmt.Println("Routing mode set to rule (CN direct, custom overrides first, others via proxy)")
	case manager.RouteModeGlobal:
		fmt.Println("Routing mode set to global (all non-private traffic via selected proxy)")
	case manager.RouteModeDirect:
		fmt.Println("Routing mode set to direct (all traffic direct unless overridden by custom rules)")
	}
	return nil
}

func ruleCmd(args []string) error {
	if len(args) == 0 {
		return usage()
	}
	if !manager.CanManage() {
		return errors.New("use the proxyctl image user or sudo on the host")
	}
	if err := manager.EnsureUserFiles(); err != nil {
		return err
	}

	switch args[0] {
	case "list":
		asJSON := false
		if len(args) == 2 && args[1] == "--json" {
			asJSON = true
		} else if len(args) != 1 {
			return usage()
		}
		rc, err := manager.LoadRuleConfig()
		if err != nil {
			return err
		}
		sets := manager.InspectRuleSets()
		if asJSON {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"mode":      rc.Mode,
				"rule_sets": sets,
				"rules":     rc.Rules,
			})
		}
		fmt.Printf("Routing mode: %s\n", rc.Mode)
		fmt.Println("Rule sets:")
		for _, s := range sets {
			if s.Present {
				fmt.Printf("  %-12s ready (%d bytes, updated %s)\n", s.Name, s.Size, s.ModTime)
			} else {
				fmt.Printf("  %-12s missing (run 'proxyctl rule update')\n", s.Name)
			}
		}
		fmt.Println("Custom rules (evaluated before upstream CN rules):")
		if len(rc.Rules) == 0 {
			fmt.Println("  (none)")
			return nil
		}
		fmt.Printf("  %-4s %-8s %-15s %-32s %s\n", "ID", "ACTION", "MATCHER", "VALUE", "NOTE")
		for _, r := range rc.Rules {
			fmt.Printf("  %-4d %-8s %-15s %-32s %s\n", r.ID, r.Action, r.Type, r.Value, r.Note)
		}
		return nil

	case "add":
		if len(args) < 4 {
			return usage()
		}
		action := args[1]
		matcher := args[2]
		value := args[3]
		note := ""
		rest := args[4:]
		for i := 0; i < len(rest); i++ {
			if rest[i] == "--note" && i+1 < len(rest) {
				note = rest[i+1]
				i++
			} else {
				return usage()
			}
		}
		cand, err := manager.ValidateCustomRule(manager.CustomRule{
			Action: action,
			Type:   matcher,
			Value:  value,
			Note:   note,
		})
		if err != nil {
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
		nextID := 1
		for _, existing := range oldRC.Rules {
			if existing.ID >= nextID {
				nextID = existing.ID + 1
			}
			if existing.Type == cand.Type && existing.Value == cand.Value && existing.Action == cand.Action {
				return errors.New("duplicate custom rule already exists")
			}
		}
		cand.ID = nextID

		c, err := manager.Load(manager.ConfigPath())
		if err != nil {
			return err
		}
		newRC := oldRC
		newRC.Rules = append(append([]manager.CustomRule(nil), oldRC.Rules...), cand)
		if err := manager.SaveRuleConfig(newRC); err != nil {
			return err
		}
		if err := manager.Apply(manager.ConfigPath(), c); err != nil {
			_ = manager.SaveRuleConfig(oldRC)
			return err
		}
		fmt.Printf("Added rule #%d: %s %s %s\n", cand.ID, cand.Action, cand.Type, cand.Value)
		return nil

	case "remove":
		if len(args) != 2 {
			return usage()
		}
		id, err := strconv.Atoi(args[1])
		if err != nil || id <= 0 {
			return usage()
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
		found := false
		kept := make([]manager.CustomRule, 0, len(oldRC.Rules))
		for _, r := range oldRC.Rules {
			if r.ID == id {
				found = true
				continue
			}
			kept = append(kept, r)
		}
		if !found {
			return fmt.Errorf("rule #%d not found", id)
		}
		c, err := manager.Load(manager.ConfigPath())
		if err != nil {
			return err
		}
		newRC := oldRC
		newRC.Rules = kept
		if err := manager.SaveRuleConfig(newRC); err != nil {
			return err
		}
		if err := manager.Apply(manager.ConfigPath(), c); err != nil {
			_ = manager.SaveRuleConfig(oldRC)
			return err
		}
		fmt.Printf("Removed rule #%d\n", id)
		return nil

	case "clear":
		if len(args) != 1 {
			return usage()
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
		if len(oldRC.Rules) == 0 {
			fmt.Println("No custom rules to clear")
			return nil
		}
		c, err := manager.Load(manager.ConfigPath())
		if err != nil {
			return err
		}
		newRC := oldRC
		newRC.Rules = nil
		if err := manager.SaveRuleConfig(newRC); err != nil {
			return err
		}
		if err := manager.Apply(manager.ConfigPath(), c); err != nil {
			_ = manager.SaveRuleConfig(oldRC)
			return err
		}
		fmt.Printf("Cleared %d custom rules\n", len(oldRC.Rules))
		return nil

	case "update":
		mirror := ""
		rest := args[1:]
		for i := 0; i < len(rest); i++ {
			if rest[i] == "--mirror" && i+1 < len(rest) {
				mirror = rest[i+1]
				i++
			} else {
				return usage()
			}
		}

		unlock, err := manager.Lock()
		if err != nil {
			return err
		}
		defer unlock()

		if err := manager.UpdateRuleSets(mirror); err != nil {
			return err
		}
		rc, err := manager.LoadRuleConfig()
		if err == nil && rc.Mode == manager.RouteModeRule {
			if c, err := manager.Load(manager.ConfigPath()); err == nil {
				if err := manager.Apply(manager.ConfigPath(), c); err != nil {
					return fmt.Errorf("rule sets updated, but reload failed: %w", err)
				}
			}
		}
		fmt.Println("Rule sets updated")
		return nil

	default:
		return usage()
	}
}
