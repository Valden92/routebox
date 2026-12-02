package singbox_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/singbox"
)

func TestApplicationDenyWinsOverAllowedDomainsAndOtherApplicationRoutes(t *testing.T) {
	st := config.DefaultSettings(t.TempDir())
	st.DomainRules = []config.DomainRule{{ID: "allow", Pattern: "example.test", Path: config.RouteDirect, Enabled: true}}
	st.AppRules = []config.AppRule{{ID: "allow-app", ProcessName: "Browser", Path: config.RouteDirect, Enabled: true}, {ID: "deny-app", ProcessName: "Browser", Path: config.RouteBlock, Enabled: true}, {ID: "core", ProcessName: "sing-box", Path: config.RouteBlock, Enabled: true}}
	files, err := singbox.LiveRuleFiles(st, false, false)
	if err != nil {
		t.Fatal(err)
	}
	var blocked struct {
		Rules []map[string]any `json:"rules"`
	}
	if err = json.Unmarshal(files["block-apps.json"], &blocked); err != nil {
		t.Fatal(err)
	}
	matches := func(name string) bool {
		for _, rule := range blocked.Rules {
			body, _ := json.Marshal(rule)
			var generic map[string]any
			_ = json.Unmarshal(body, &generic)
			if matchHeadless(t, generic, "example.test", name) {
				return true
			}
		}
		return false
	}
	if !matches("Browser") || matches("Other") || matches("sing-box") {
		t.Fatal("incorrect application block scope")
	}
	for _, live := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "core.json")
		snapshot := singbox.RouterNetworkSnapshot{MainInterface: "fixture0"}
		if live {
			err = singbox.WriteLiveRouterConfig(path, nil, st, "tun100", snapshot, t.TempDir(), newTestClashController(t))
		} else {
			err = singbox.WriteRouterConfigWithSnapshot(path, nil, st, "tun100", snapshot, newTestClashController(t))
		}
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		var cfg struct {
			Route struct {
				Rules []map[string]any `json:"rules"`
			} `json:"route"`
		}
		if err = json.Unmarshal(body, &cfg); err != nil {
			t.Fatal(err)
		}
		reject, allow := -1, -1
		for i, rule := range cfg.Route.Rules {
			if rule["action"] == "reject" {
				reject = i
			}
			if _, exists := rule["outbound"]; exists && allow < 0 {
				allow = i
			}
		}
		if reject < 0 || reject >= allow {
			t.Fatalf("deny must precede all bypass/allow routes: live=%v %d %d", live, reject, allow)
		}
	}
}
