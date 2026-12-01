package transfer

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strconv"
	"time"
)

type Change struct {
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

type ChangeSet struct {
	Added     int      `json:"added"`
	Changed   int      `json:"changed"`
	Removed   int      `json:"removed"`
	Unchanged int      `json:"unchanged"`
	Items     []Change `json:"items"`
}

type Preview struct {
	Domains           ChangeSet `json:"domains"`
	Apps              ChangeSet `json:"apps"`
	Subscriptions     ChangeSet `json:"subscriptions"`
	Preferences       []string  `json:"preferences"`
	Nodes             int       `json:"nodes"`
	EventHistoryLimit int       `json:"eventHistoryLimit"`
	GeoIPDisabled     int       `json:"geoipDisabled"`
}

// Remove operational counters and timestamps, which may change during a preview
// without changing the rules/provider data the user is about to replace.
func semantic(p Payload) Payload {
	p.CreatedAt = time.Time{}
	p.DomainRules = slices.Clone(p.DomainRules)
	for i := range p.DomainRules {
		r := &p.DomainRules[i]
		r.ID = ""
		r.CreatedAt = time.Time{}
		r.LastCheckedAt = time.Time{}
		r.LastSuccessAt = time.Time{}
		r.LastError = ""
		r.CheckCount = 0
		r.GeoIP = nil
	}
	p.AppRules = slices.Clone(p.AppRules)
	for i := range p.AppRules {
		p.AppRules[i].ID = ""
	}
	p.Subscriptions = slices.Clone(p.Subscriptions)
	for i := range p.Subscriptions {
		s := &p.Subscriptions[i].Subscription
		s.CreatedAt = time.Time{}
		s.LastRefresh = time.Time{}
		s.TrafficUpload = 0
		s.TrafficDownload = 0
		s.TrafficTotal = 0
		s.ExpireAt = time.Time{}
		s.ProfileTitle = ""
		s.Announce = ""
		s.SupportURL = ""
		s.ProfileUpdateIntervalHours = 0
		s.ImportSummary = ""
		s.NodeCount = 0
		s.NodeSelectCounts = nil
		s.NodeAutoSelectWeights = nil
		p.Subscriptions[i].Cache.FetchedAt = time.Time{}
	}
	return p
}

// Fingerprint stays inside the server. It is never used as a public token or
// displayed in a preview, so credentials are not exposed as stable hashes.
func Fingerprint(p Payload) [32]byte {
	body, _ := json.Marshal(semantic(p))
	return sha256.Sum256(body)
}

type previewRecord struct{ label, value string }

func record(records map[string]previewRecord, occurrences map[string]int, key, label string, value any) {
	index := occurrences[key]
	occurrences[key]++
	body, _ := json.Marshal(value)
	records[key+"\x00"+strconv.Itoa(index)] = previewRecord{label: label, value: string(body)}
}

func domainRecords(p Payload) map[string]previewRecord {
	records := map[string]previewRecord{}
	seen := map[string]int{}
	for _, r := range p.DomainRules {
		source := "manual"
		if r.Source == "auto" {
			source = "auto"
		}
		record(records, seen, source+"\x00"+r.Pattern, r.Pattern, struct {
			Path    string
			Enabled bool
		}{string(r.Path), r.Enabled})
	}
	return records
}

func appRecords(p Payload) map[string]previewRecord {
	records := map[string]previewRecord{}
	seen := map[string]int{}
	for _, r := range p.AppRules {
		record(records, seen, r.ProcessName+"\x00"+r.ExecPath, r.ProcessName, struct {
			Path    string
			Enabled bool
		}{string(r.Path), r.Enabled})
	}
	return records
}

func subscriptionRecords(p Payload) map[string]previewRecord {
	records := map[string]previewRecord{}
	seen := map[string]int{}
	for _, entry := range p.Subscriptions {
		label := entry.Subscription.Name
		if label == "" {
			label = "Подписка без названия"
		}
		record(records, seen, entry.Subscription.Name+"\x00"+entry.Subscription.URL+"\x00"+entry.Subscription.Source, label, entry)
	}
	return records
}

func compareRecords(before, after map[string]previewRecord) ChangeSet {
	result := ChangeSet{Items: []Change{}}
	for key, value := range after {
		old, exists := before[key]
		if !exists {
			result.Added++
			result.Items = append(result.Items, Change{Label: value.label, Kind: "added"})
		} else if old.value != value.value {
			result.Changed++
			result.Items = append(result.Items, Change{Label: value.label, Kind: "changed"})
		} else {
			result.Unchanged++
		}
	}
	for key, value := range before {
		if _, exists := after[key]; !exists {
			result.Removed++
			result.Items = append(result.Items, Change{Label: value.label, Kind: "removed"})
		}
	}
	slices.SortFunc(result.Items, func(a, b Change) int {
		if a.Label < b.Label {
			return -1
		}
		if a.Label > b.Label {
			return 1
		}
		if a.Kind < b.Kind {
			return -1
		}
		if a.Kind > b.Kind {
			return 1
		}
		return 0
	})
	return result
}

func selected(p Payload) string {
	for _, entry := range p.Subscriptions {
		if entry.Subscription.ID == p.Preferences.ActiveSubscriptionID {
			for _, node := range entry.Cache.Nodes {
				if node.ID == entry.Subscription.SelectedNodeID {
					body, _ := json.Marshal(node)
					return entry.Subscription.URL + "\x00" + string(body)
				}
			}
			return entry.Subscription.URL
		}
	}
	return ""
}

// Compare returns only change labels/counters; node credentials, provider URLs
// and stored UI values do not appear in this response.
func Compare(before, after Payload) Preview {
	before = semantic(before)
	after = semantic(after)
	policy, _ := after.Preferences.GeoIP.Normalized()
	geoDisabled := 0
	for i := range after.DomainRules {
		if disableImportedGeoRule(&after.DomainRules[i], policy) {
			geoDisabled++
		}
	}
	result := Preview{Domains: compareRecords(domainRecords(before), domainRecords(after)), Apps: compareRecords(appRecords(before), appRecords(after)), Subscriptions: compareRecords(subscriptionRecords(before), subscriptionRecords(after)), Preferences: []string{}, EventHistoryLimit: after.Preferences.EventHistoryLimit}
	result.GeoIPDisabled = geoDisabled
	for _, entry := range after.Subscriptions {
		result.Nodes += len(entry.Cache.Nodes)
	}
	if before.Preferences.AutoDetectRouting != after.Preferences.AutoDetectRouting {
		result.Preferences = append(result.Preferences, "Автоматическое запоминание правил")
	}
	beforeGeo, _ := json.Marshal(before.Preferences.GeoIP)
	afterGeo, _ := json.Marshal(after.Preferences.GeoIP)
	if string(beforeGeo) != string(afterGeo) {
		result.Preferences = append(result.Preferences, "География автоматических правил")
	}
	if before.Preferences.AutoConnect != after.Preferences.AutoConnect {
		result.Preferences = append(result.Preferences, "Автоподключение личного VPN")
	}
	if before.Preferences.TLSFragment != after.Preferences.TLSFragment {
		result.Preferences = append(result.Preferences, "Фрагментация TLS")
	}
	if selected(before) != selected(after) {
		result.Preferences = append(result.Preferences, "Выбранная подписка или сервер")
	}
	if before.Preferences.EventHistoryLimit != after.Preferences.EventHistoryLimit {
		result.Preferences = append(result.Preferences, "Лимит истории событий")
	}
	for _, item := range []struct{ key, label string }{{"vpn-router-autoselect-sites", "Сайты для автовыбора"}, {"vpn-router-node-sort", "Сортировка серверов"}, {"routebox.rules.disclosure.v1", "Раскрытие групп правил"}} {
		if before.UI[item.key] != after.UI[item.key] {
			result.Preferences = append(result.Preferences, item.label)
		}
	}
	return result
}
