package transfer

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/geoip"
	"github.com/Valden92/routebox/internal/routing"
	"github.com/Valden92/routebox/internal/subscription"
)

// The portable schema deliberately has no binary paths, API credentials,
// encryption-at-rest keys, OS interface configuration or running-process state.
type Preferences struct {
	GeoIP                geoip.Policy `json:"geoip"`
	AutoDetectRouting    bool         `json:"autoDetectRouting"`
	AutoConnect          bool         `json:"autoConnect"`
	TLSFragment          bool         `json:"tlsFragment"`
	ActiveSubscriptionID string       `json:"activeSubscriptionId"`
	EventHistoryLimit    int          `json:"eventHistoryLimit"`
}

type SavedSubscription struct {
	Subscription config.Subscription `json:"subscription"`
	Cache        subscription.Cache  `json:"cache"`
}

type Payload struct {
	Version       int                 `json:"version"`
	CreatedAt     time.Time           `json:"createdAt"`
	Preferences   Preferences         `json:"preferences"`
	Subscriptions []SavedSubscription `json:"subscriptions"`
	DomainRules   []config.DomainRule `json:"domainRules"`
	AppRules      []config.AppRule    `json:"appRules"`
	UI            map[string]string   `json:"ui"`
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var safeProtocol = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

func AllowedUIKey(key string) bool {
	switch key {
	case "vpn-router-autoselect-sites", "vpn-router-node-sort", "routebox.rules.disclosure.v1":
		return true
	default:
		return false
	}
}

func ValidateUI(values map[string]string) error {
	if len(values) > 3 {
		return ErrFormat
	}
	for key, value := range values {
		if !AllowedUIKey(key) || len(value) > 256<<10 {
			return ErrFormat
		}
	}
	return nil
}

// ValidID is also used before reading an EXISTING cache. Incoming archive IDs
// are never interpolated into output paths: Prepare assigns fresh UUIDs.
func ValidID(id string) bool { return safeID.MatchString(id) }

func Validate(p Payload) error {
	if _, err := p.Preferences.GeoIP.Normalized(); err != nil {
		return ErrFormat
	}
	if p.Version != 1 || p.CreatedAt.IsZero() || p.Preferences.EventHistoryLimit < 1 || p.Preferences.EventHistoryLimit > 10000 {
		return ErrFormat
	}
	if len(p.Subscriptions) > 1000 || len(p.DomainRules) > 100000 || len(p.AppRules) > 10000 {
		return ErrSize
	}
	if err := ValidateUI(p.UI); err != nil {
		return err
	}
	subs := map[string]bool{}
	totalNodes := 0
	for _, entry := range p.Subscriptions {
		sub := entry.Subscription
		if !ValidID(sub.ID) || subs[sub.ID] || entry.Cache.SubscriptionID != sub.ID || len(sub.Name) > 1024 || len(sub.URL) > 1<<20 || sub.RefreshIntervalMinutes < 0 || sub.RefreshIntervalMinutes > 525600 {
			return ErrFormat
		}
		subs[sub.ID] = true
		nodes := map[string]bool{}
		totalNodes += len(entry.Cache.Nodes)
		if totalNodes > 100000 {
			return ErrSize
		}
		for _, node := range entry.Cache.Nodes {
			if !ValidID(node.ID) || nodes[node.ID] || !safeProtocol.MatchString(node.Protocol) || node.Host == "" || len(node.Host) > 1024 || node.Port < 1 || node.Port > 65535 {
				return ErrFormat
			}
			nodes[node.ID] = true
		}
		if sub.SelectedNodeID != "" && !nodes[sub.SelectedNodeID] {
			return ErrFormat
		}
		// Local profiles must carry their actual nodes, not only an obsolete filename.
		if !subscription.IsRemoteURL(sub.URL) && len(entry.Cache.Nodes) == 0 {
			return ErrFormat
		}
	}
	if p.Preferences.ActiveSubscriptionID != "" && !subs[p.Preferences.ActiveSubscriptionID] {
		return ErrFormat
	}
	rules := map[string]bool{}
	for _, rule := range p.DomainRules {
		if !ValidID(rule.ID) || rules[rule.ID] || rule.Pattern == "" || len(rule.Pattern) > 2048 || !validPath(rule.Path, true) {
			return ErrFormat
		}
		rules[rule.ID] = true
	}
	apps := map[string]bool{}
	for _, rule := range p.AppRules {
		if !ValidID(rule.ID) || apps[rule.ID] || rule.ProcessName == "" || len(rule.ProcessName) > 1024 || len(rule.ExecPath) > 4096 || !validPath(rule.Path, true) {
			return ErrFormat
		}
		apps[rule.ID] = true
	}
	return nil
}

func validPath(path config.RoutePath, block bool) bool {
	return path == config.RouteDirect || path == config.RouteWork || path == config.RoutePersonal || (block && path == config.RouteBlock)
}

func Encode(p Payload) ([]byte, error) {
	if err := Validate(p); err != nil {
		return nil, err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return nil, ErrFormat
	}
	if len(data) > MaxPayloadBytes {
		return nil, ErrSize
	}
	return data, nil
}

func Decode(data []byte) (Payload, error) {
	if len(data) > MaxPayloadBytes {
		return Payload{}, ErrSize
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var p Payload
	if err := decoder.Decode(&p); err != nil {
		return Payload{}, ErrFormat
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return Payload{}, ErrFormat
	}
	if err := Validate(p); err != nil {
		return Payload{}, err
	}
	return p, nil
}

// Build captures supplied local cache data. Its caller loads caches without
// fetching providers or repairing selected nodes as a side effect.
func Build(st config.Settings, caches map[string]subscription.Cache, ui map[string]string, eventLimit int) (Payload, error) {
	p := Payload{Version: 1, CreatedAt: time.Now().UTC(), Preferences: Preferences{
		GeoIP:             st.GeoIP.Clone(),
		AutoDetectRouting: st.AutoDetectRouting, AutoConnect: st.PersonalVPN.AutoConnect,
		TLSFragment: st.PersonalVPN.FragmentTLS(), ActiveSubscriptionID: st.PersonalVPN.ActiveSubscriptionID, EventHistoryLimit: eventLimit,
	}, DomainRules: slices.Clone(st.DomainRules), AppRules: slices.Clone(st.AppRules), UI: maps.Clone(ui)}
	for i := range p.DomainRules {
		if p.DomainRules[i].GeoIP != nil {
			evidence := p.DomainRules[i].GeoIP.Clone()
			p.DomainRules[i].GeoIP = &evidence
		}
	}
	for _, sub := range st.Subscriptions {
		cache, ok := caches[sub.ID]
		if !ok {
			return Payload{}, ErrFormat
		}
		sub.NodeCount = 0
		p.Subscriptions = append(p.Subscriptions, SavedSubscription{Subscription: sub, Cache: cache})
	}
	// Round-trip to detach all nested maps/slices and enforce a single size bound.
	body, err := Encode(p)
	if err != nil {
		return Payload{}, err
	}
	return Decode(body)
}

type Prepared struct {
	Settings          config.Settings
	Caches            map[string]subscription.Cache
	UI                map[string]string
	EventHistoryLimit int
}

func disableImportedGeoRule(rule *config.DomainRule, policy geoip.Policy) bool {
	if rule.Source != "auto" || !rule.Enabled || !slices.Contains(geoip.Evaluate(policy, rule.Pattern, geoip.Result{}).Forbidden, string(rule.Path)) {
		return false
	}
	rule.Enabled = false
	rule.LastError = "Проверьте географию после импорта перед включением маршрута"
	return true
}

// Prepare copies routing preferences while retaining the target host's runtime,
// paths, API address and independent system VPN configuration.
func Prepare(p Payload, target config.Settings) (Prepared, error) {
	body, err := Encode(p)
	if err != nil {
		return Prepared{}, err
	}
	p, err = Decode(body)
	if err != nil {
		return Prepared{}, err
	}
	policy, _ := p.Preferences.GeoIP.Normalized()
	for _, rule := range p.AppRules {
		if rule.Enabled && rule.Path == config.RouteBlock && routing.ProtectedRouterProcess(rule.ProcessName, target) {
			return Prepared{}, ErrFormat
		}
	}
	result := Prepared{Settings: target, Caches: map[string]subscription.Cache{}, UI: maps.Clone(p.UI), EventHistoryLimit: p.Preferences.EventHistoryLimit}
	result.Settings.Subscriptions = nil
	remap := map[string]string{}
	for _, entry := range p.Subscriptions {
		id := uuid.NewString()
		remap[entry.Subscription.ID] = id
		sub := entry.Subscription
		sub.ID = id
		cache := entry.Cache
		cache.SubscriptionID = id
		result.Settings.Subscriptions = append(result.Settings.Subscriptions, sub)
		result.Caches[id] = cache
	}
	result.Settings.DomainRules = p.DomainRules
	for i := range result.Settings.DomainRules {
		result.Settings.DomainRules[i].ID = uuid.NewString()
		// A transferred lookup is historical, not evidence about the target's DNS.
		rule := &result.Settings.DomainRules[i]
		disableImportedGeoRule(rule, policy)
	}
	result.Settings.AppRules = p.AppRules
	for i := range result.Settings.AppRules {
		result.Settings.AppRules[i].ID = uuid.NewString()
	}
	result.Settings.AutoDetectRouting = p.Preferences.AutoDetectRouting
	result.Settings.GeoIP, _ = p.Preferences.GeoIP.Normalized()
	result.Settings.PersonalVPN.ActiveSubscriptionID = remap[p.Preferences.ActiveSubscriptionID]
	result.Settings.PersonalVPN.AutoConnect = p.Preferences.AutoConnect
	fragment := p.Preferences.TLSFragment
	result.Settings.PersonalVPN.TLSFragment = &fragment
	available := false
	for _, sub := range result.Settings.Subscriptions {
		if sub.ID == result.Settings.PersonalVPN.ActiveSubscriptionID && sub.SelectedNodeID != "" {
			available = true
		}
	}
	if !available {
		result.Settings.PersonalVPN.Enabled = false
	}
	if text, ok := result.UI["vpn-router-node-sort"]; ok {
		var old map[string]string
		if json.Unmarshal([]byte(text), &old) == nil {
			sorts := map[string]string{}
			for oldID, newID := range remap {
				if value, exists := old[oldID]; exists {
					sorts[newID] = value
				}
			}
			encoded, _ := json.Marshal(sorts)
			result.UI["vpn-router-node-sort"] = string(encoded)
		}
	}
	return result, nil
}
