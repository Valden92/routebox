package api_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/Valden92/routebox/internal/config"
)

func TestConnectionDenyPreservesRoutesAndDisablesOnlySelectedRule(t *testing.T) {
	for _, kind := range []string{"domain", "app"} {
		t.Run(kind, func(t *testing.T) {
			ts, store, _ := newAPITest(t)
			if err := store.Update(func(st *config.Settings) {
				st.DomainRules = []config.DomainRule{{ID: "route", Pattern: "example.test", Path: config.RoutePersonal, Enabled: true}}
				st.AppRules = []config.AppRule{{ID: "app-route", ProcessName: "Browser", Path: config.RouteWork, Enabled: true}}
			}); err != nil {
				t.Fatal(err)
			}
			target := "example.test"
			if kind == "app" {
				target = "Browser"
			}
			request := map[string]any{"kind": kind, "target": target, "operation": "block", "confirm": true}
			code, body := doJSON(t, ts, http.MethodPost, "/api/connection-rules", request)
			if code != 200 {
				t.Fatalf("block: %d %s", code, body)
			}
			var result struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(body, &result); err != nil || result.ID == "" {
				t.Fatal("missing new rule ID", err)
			}
			snapshot := store.Get()
			if snapshot.DomainRules[0].Path != config.RoutePersonal || snapshot.AppRules[0].Path != config.RouteWork {
				t.Fatal("block overwrote prior route")
			}
			code, _ = doJSON(t, ts, http.MethodPost, "/api/connection-rules", request)
			if code != 200 || !reflect.DeepEqual(snapshot, store.Get()) {
				t.Fatal("duplicate created more rules")
			}
			expected := map[string]any{"id": result.ID, "target": target, "path": "block", "enabled": true}
			code, body = doJSON(t, ts, http.MethodPost, "/api/connection-rules", map[string]any{"kind": kind, "target": target, "operation": "disable", "confirm": true, "expected": expected})
			if code != 200 {
				t.Fatalf("unblock: %d %s", code, body)
			}
			st := store.Get()
			if kind == "domain" && (st.DomainRules[1].Enabled || st.DomainRules[0].Path != config.RoutePersonal) || kind == "app" && (st.AppRules[1].Enabled || st.AppRules[0].Path != config.RouteWork) {
				t.Fatal("unblock lost previous route")
			}
		})
	}
}

func TestConnectionDenyRejectsStaleConfirmationAndInvalidScope(t *testing.T) {
	ts, store, _ := newAPITest(t)
	if err := store.Update(func(st *config.Settings) {
		st.DomainRules = []config.DomainRule{{ID: "wide", Pattern: "*.example.test", Path: config.RouteBlock, Enabled: true}, {ID: "exact", Pattern: "ads.example.test", Path: config.RouteBlock, Enabled: true}}
	}); err != nil {
		t.Fatal(err)
	}
	expected := map[string]any{"id": "wide", "target": "*.example.test", "path": "block", "enabled": true}
	code, body := doJSON(t, ts, "POST", "/api/connection-rules", map[string]any{"kind": "domain", "target": "ads.example.test", "operation": "disable", "confirm": true, "expected": expected})
	if code != 200 || store.Get().DomainRules[0].Enabled || !store.Get().DomainRules[1].Enabled {
		t.Fatalf("selected scope not preserved: %d %s", code, body)
	}
	before := store.Get()
	cases := []map[string]any{
		{"kind": "domain", "target": "ads.example.test", "operation": "disable", "confirm": true, "expected": expected},
		{"kind": "domain", "target": "example.test", "operation": "block"},
		{"kind": "domain", "target": "*", "operation": "block", "confirm": true},
		{"kind": "domain", "target": "203.0.113.1", "operation": "block", "confirm": true},
		{"kind": "domain", "target": "*.example.test", "operation": "block", "confirm": true},
		{"kind": "app", "target": "sing-box", "operation": "block", "confirm": true},
		{"kind": "app", "target": "vpn-router-daem", "operation": "block", "confirm": true},
	}
	for _, request := range cases {
		code, _ = doJSON(t, ts, "POST", "/api/connection-rules", request)
		if code != 400 && code != 409 {
			t.Fatal("invalid request accepted", code)
		}
		if !reflect.DeepEqual(before, store.Get()) {
			t.Fatal("rejected request changed settings")
		}
	}
}
func TestApplicationDenySupportsExistingRuleEditor(t *testing.T) {
	ts, store, _ := newAPITest(t)
	code, body := doJSON(t, ts, "POST", "/api/rules", map[string]string{"processName": "Browser", "path": "block"})
	if code != 200 {
		t.Fatalf("application deny: %d %s", code, body)
	}
	rule := store.Get().AppRules[0]
	code, _ = doJSON(t, ts, "PUT", "/api/rules/"+rule.ID, map[string]any{"enabled": false})
	if code != 200 || store.Get().AppRules[0].Enabled {
		t.Fatal("application deny could not be disabled")
	}
}

func TestDisabledRouterDenyCannotBeEnabled(t *testing.T) {
	ts, store, _ := newAPITest(t)
	if err := store.Update(func(st *config.Settings) {
		st.AppRules = []config.AppRule{{ID: "own-core", ProcessName: "sing-box", Path: config.RouteBlock, Enabled: false}}
	}); err != nil {
		t.Fatal(err)
	}
	code, _ := doJSON(t, ts, "PUT", "/api/rules/own-core", map[string]any{"enabled": true})
	if code != 400 || store.Get().AppRules[0].Enabled {
		t.Fatal("router deny was enabled")
	}
	code, _ = doJSON(t, ts, "PUT", "/api/rules/own-core", map[string]any{"enabled": false})
	if code != 200 {
		t.Fatal("safe disabling was rejected")
	}
}

func TestSavingAppRouteAndDenyKeepsSeparateRules(t *testing.T) {
	for _, paths := range [][]string{{"work", "block", "personal", "block"}, {"block", "direct", "block", "work"}} {
		t.Run(paths[0], func(t *testing.T) {
			ts, store, _ := newAPITest(t)
			for _, path := range paths {
				code, body := doJSON(t, ts, http.MethodPost, "/api/rules", map[string]string{"processName": "Browser", "path": path})
				if code != 200 {
					t.Fatalf("save %s: %d %s", path, code, body)
				}
			}
			rules := store.Get().AppRules
			if len(rules) != 2 {
				t.Fatalf("want one route and one deny, got %+v", rules)
			}
			denies, routes := 0, 0
			for _, rule := range rules {
				if !rule.Enabled {
					t.Fatal("saving a route disabled a rule")
				}
				if rule.Path == config.RouteBlock {
					denies++
				} else {
					routes++
				}
			}
			if denies != 1 || routes != 1 {
				t.Fatalf("route and deny overwrote each other: %+v", rules)
			}
		})
	}
}
