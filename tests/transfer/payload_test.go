package transfer_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/subscription"
	"github.com/Valden92/routebox/internal/transfer"
)

func payloadFixture(t *testing.T) (config.Settings, map[string]subscription.Cache, map[string]string) {
	t.Helper()
	st := config.DefaultSettings(t.TempDir())
	st.SingBoxPath = "/source-machine/private/core"
	st.APIListen = "127.0.0.1:49999"
	st.PersonalVPN = config.PersonalVPN{ActiveSubscriptionID: "source-sub", Enabled: true, AutoConnect: true}
	st.Subscriptions = []config.Subscription{{ID: "source-sub", Name: "Local VPN", URL: "local://source-profile", Source: "ovpn", Enabled: true, SelectedNodeID: "source-node", NodeSelectCounts: map[string]int{"source-node": 7}}}
	st.DomainRules = []config.DomainRule{{ID: "domain-rule", Pattern: "example.invalid", Path: config.RouteBlock, Source: "manual", Enabled: true}}
	st.AppRules = []config.AppRule{{ID: "app-rule", ProcessName: "Fixture", Path: config.RouteDirect, Enabled: true}}
	cache := subscription.Cache{SubscriptionID: "source-sub", Nodes: []subscription.Node{{ID: "source-node", Name: "Local profile", Protocol: "openvpn", Host: "vpn.example.invalid", Port: 1194, RawURI: "openvpn://local", ConfigText: "inline-local-profile", CA: []string{"inline-ca"}, Key: []string{"inline-private-key"}, Username: "fixture-user", Password: "fixture-secret"}}}
	return st, map[string]subscription.Cache{"source-sub": cache}, map[string]string{"vpn-router-autoselect-sites": "https://check.example.invalid/", "vpn-router-node-sort": `{"source-sub":"ping"}`}
}

func TestPortablePayloadIncludesLocalNodesWithoutMachineOrRuntimeSettings(t *testing.T) {
	st, caches, ui := payloadFixture(t)
	p, err := transfer.Build(st, caches, ui, 1200)
	if err != nil {
		t.Fatal(err)
	}
	data, err := transfer.Encode(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"apiListen", "singBoxPath", "singBoxConfigPath", "mainInterface", "systemVpn", "encrypted", st.DataDir, st.SingBoxPath} {
		if strings.Contains(string(data), forbidden) {
			t.Fatal("machine/runtime data exported", forbidden)
		}
	}
	decoded, err := transfer.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	node := decoded.Subscriptions[0].Cache.Nodes[0]
	if node.ConfigText != "inline-local-profile" || node.Key[0] != "inline-private-key" || node.Password != "fixture-secret" || decoded.Preferences.EventHistoryLimit != 1200 {
		t.Fatal("local profile lost information")
	}
	caches["source-sub"].Nodes[0].Password = "outside mutation"
	ui["vpn-router-autoselect-sites"] = "outside mutation"
	if p.Subscriptions[0].Cache.Nodes[0].Password != "fixture-secret" || p.UI["vpn-router-autoselect-sites"] == "outside mutation" {
		t.Fatal("payload shares mutable input")
	}
}

func TestPrepareUsesFreshCacheIDsAndKeepsTargetHostAndRuntime(t *testing.T) {
	st, caches, ui := payloadFixture(t)
	p, err := transfer.Build(st, caches, ui, 1200)
	if err != nil {
		t.Fatal(err)
	}
	target := config.DefaultSettings(t.TempDir())
	target.Encrypted = true
	target.MainInterface = "target-interface"
	target.SystemVPN.NMConnectionID = "Target VPN"
	result, err := transfer.Prepare(p, target)
	if err != nil {
		t.Fatal(err)
	}
	actual := result.Settings
	if actual.MainInterface != target.MainInterface || actual.SystemVPN != target.SystemVPN || actual.APIListen != target.APIListen || actual.SingBoxPath != target.SingBoxPath || actual.DataDir != target.DataDir || !actual.Encrypted || actual.PersonalVPN.Enabled {
		t.Fatal("target host/runtime overwritten")
	}
	sub := actual.Subscriptions[0]
	if sub.ID == st.Subscriptions[0].ID || !transfer.ValidID(sub.ID) || actual.PersonalVPN.ActiveSubscriptionID != sub.ID || result.Caches[sub.ID].SubscriptionID != sub.ID {
		t.Fatal("cache/active subscription not remapped")
	}
	if actual.DomainRules[0].ID == st.DomainRules[0].ID || actual.AppRules[0].ID == st.AppRules[0].ID {
		t.Fatal("rule IDs were reused")
	}
	var sorting map[string]string
	if err = json.Unmarshal([]byte(result.UI["vpn-router-node-sort"]), &sorting); err != nil || sorting[sub.ID] != "ping" || sorting["source-sub"] != "" {
		t.Fatal("UI preference IDs not remapped", err)
	}
	if !actual.PersonalVPN.AutoConnect || actual.PersonalVPN.FragmentTLS() != st.PersonalVPN.FragmentTLS() {
		t.Fatal("routing preferences not transferred")
	}
}

func TestPayloadValidationRejectsUnsafeReferencesAndUnknownFields(t *testing.T) {
	st, caches, ui := payloadFixture(t)
	p, err := transfer.Build(st, caches, ui, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*transfer.Payload)
	}{
		{"path ID", func(p *transfer.Payload) { p.Subscriptions[0].Subscription.ID = "../../outside" }},
		{"wrong cache owner", func(p *transfer.Payload) { p.Subscriptions[0].Cache.SubscriptionID = "other" }},
		{"missing selected node", func(p *transfer.Payload) { p.Subscriptions[0].Subscription.SelectedNodeID = "missing" }},
		{"missing active subscription", func(p *transfer.Payload) { p.Preferences.ActiveSubscriptionID = "missing" }},
		{"local cache missing", func(p *transfer.Payload) {
			p.Subscriptions[0].Cache.Nodes = nil
			p.Subscriptions[0].Subscription.SelectedNodeID = ""
		}},
		{"unknown UI token", func(p *transfer.Payload) { p.UI["api-token"] = "secret" }},
		{"unsupported route", func(p *transfer.Payload) { p.DomainRules[0].Path = "unknown" }},
		{"unsupported app action", func(p *transfer.Payload) { p.AppRules[0].Path = "invalid-action" }},
		{"zero history limit", func(p *transfer.Payload) { p.Preferences.EventHistoryLimit = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, encodeErr := transfer.Encode(p)
			if encodeErr != nil {
				t.Fatal(encodeErr)
			}
			copy, decodeErr := transfer.Decode(body)
			if decodeErr != nil {
				t.Fatal(decodeErr)
			}
			tc.mutate(&copy)
			if validateErr := transfer.Validate(copy); validateErr == nil {
				t.Fatal("invalid payload accepted")
			}
		})
	}
	body, err := transfer.Encode(p)
	if err != nil {
		t.Fatal(err)
	}
	withPath := append([]byte(`{"singBoxPath":"/untrusted/executable",`), body[1:]...)
	if _, err = transfer.Decode(withPath); err == nil {
		t.Fatal("unexpected binary override accepted")
	}
}

func TestApplicationDenyRoundTripAndProtectedTarget(t *testing.T) {
	st, caches, ui := payloadFixture(t)
	st.AppRules[0].Path = config.RouteBlock
	p, err := transfer.Build(st, caches, ui, 500)
	if err != nil {
		t.Fatal(err)
	}
	target := config.DefaultSettings(t.TempDir())
	prepared, err := transfer.Prepare(p, target)
	if err != nil || prepared.Settings.AppRules[0].Path != config.RouteBlock {
		t.Fatal("application deny lost in transfer", err)
	}
	p.AppRules[0].ProcessName = "sing-box"
	if _, err = transfer.Prepare(p, target); err == nil {
		t.Fatal("import accepted router self-block")
	}
}
