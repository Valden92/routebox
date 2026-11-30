package api_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/Valden92/routebox/internal/config"
)

func TestApplicationRuleCreateUpdateAndDelete(t *testing.T) {
	ts, store, _ := newAPITest(t)
	var id string
	for i, path := range []string{"personal", "personal", "direct", "work"} {
		code, raw := doJSON(t, ts, http.MethodPost, "/api/rules", map[string]string{"processName": "Fixture", "path": path})
		var result struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		}
		if code != 200 || json.Unmarshal(raw, &result) != nil {
			t.Fatalf("add: %d %s", code, raw)
		}
		want := "updated"
		if i == 0 {
			want, id = "created", result.ID
		}
		if i == 1 {
			want = "unchanged"
		}
		rules := store.Get().AppRules
		if len(rules) != 1 || result.ID != id || result.Status != want || string(rules[0].Path) != path || !rules[0].Enabled {
			t.Fatalf("step %d: result=%+v rules=%+v", i, result, rules)
		}
	}
	for _, patch := range []map[string]any{{"enabled": false}, {"path": "personal"}, {"enabled": true}} {
		code, raw := doJSON(t, ts, http.MethodPut, "/api/rules/"+id, patch)
		if code != 200 {
			t.Fatalf("update: %d %s", code, raw)
		}
	}
	// List and disk reload include saved rules even with no live application.
	code, raw := doJSON(t, ts, http.MethodGet, "/api/rules", nil)
	var list struct {
		Apps []config.AppRule `json:"apps"`
	}
	if code != 200 || json.Unmarshal(raw, &list) != nil || !reflect.DeepEqual(list.Apps, store.Get().AppRules) {
		t.Fatalf("list: %d %s", code, raw)
	}
	reloaded, err := config.NewStore(store.Get().DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded.Get().AppRules, list.Apps) {
		t.Fatal("saved rule did not survive reload")
	}
	if code, raw = doJSON(t, ts, http.MethodDelete, "/api/rules/"+id, nil); code != 200 || len(store.Get().AppRules) != 0 {
		t.Fatalf("delete: %d %s", code, raw)
	}
}

func TestApplicationRuleAddPreservesExistingRulesAndRejectsUnknownRoutes(t *testing.T) {
	ts, store, _ := newAPITest(t)
	if err := store.Update(func(st *config.Settings) {
		st.DomainRules = []config.DomainRule{{ID: "domain", Pattern: "fixture.test", Path: config.RouteDirect, Enabled: true}}
		st.AppRules = []config.AppRule{
			{ID: "old-first", ProcessName: "Fixture", Path: config.RoutePersonal, Enabled: false},
			{ID: "old-duplicate", ProcessName: "Fixture", Path: config.RouteDirect, Enabled: true},
			{ID: "other", ProcessName: "Other", Path: config.RouteWork, Enabled: true},
			{ID: "path-rule", ProcessName: "Scoped", ExecPath: "/opt/scoped", Path: config.RouteDirect, Enabled: true},
		}
	}); err != nil {
		t.Fatal(err)
	}
	before := store.Get()
	for _, path := range []string{"", "block", "unknown"} {
		code, raw := doJSON(t, ts, http.MethodPost, "/api/rules", map[string]string{"processName": "Fixture", "path": path})
		if code != 400 || !reflect.DeepEqual(before, store.Get()) {
			t.Fatalf("invalid route mutated settings: %d %s", code, raw)
		}
	}
	code, raw := doJSON(t, ts, http.MethodPost, "/api/rules", map[string]string{"processName": "Fixture", "path": "work"})
	if code != 200 {
		t.Fatalf("add: %d %s", code, raw)
	}
	after := store.Get()
	if len(after.AppRules) != len(before.AppRules) || !after.AppRules[0].Enabled || after.AppRules[0].Path != config.RouteWork {
		t.Fatal("existing name was not updated in place")
	}
	if !reflect.DeepEqual(before.AppRules[1:], after.AppRules[1:]) || !reflect.DeepEqual(before.DomainRules, after.DomainRules) {
		t.Fatal("other saved rules were modified")
	}
	// Removing an old duplicate removes only that ID, not every rule for the process.
	code, raw = doJSON(t, ts, http.MethodDelete, "/api/rules/old-duplicate", nil)
	if code != 200 || len(store.Get().AppRules) != 3 || store.Get().AppRules[0].ID != "old-first" {
		t.Fatalf("delete duplicate: %d %s", code, raw)
	}
}
