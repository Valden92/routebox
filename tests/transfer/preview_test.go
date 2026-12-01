package transfer_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/transfer"
)

func TestPreviewExplainsPolicyChangesWithoutCredentials(t *testing.T) {
	st, caches, ui := payloadFixture(t)
	before, err := transfer.Build(st, caches, ui, 500)
	if err != nil {
		t.Fatal(err)
	}
	body, err := transfer.Encode(before)
	if err != nil {
		t.Fatal(err)
	}
	after, err := transfer.Decode(body)
	if err != nil {
		t.Fatal(err)
	}
	after.DomainRules[0].Path = config.RouteDirect
	after.DomainRules = append(after.DomainRules, config.DomainRule{ID: "new-rule", Pattern: "new.example.invalid", Path: config.RouteWork, Source: "auto", Enabled: true})
	after.AppRules = nil
	after.Subscriptions[0].Cache.Nodes[0].Password = "different-provider-secret"
	after.Preferences.EventHistoryLimit = 1000
	after.UI["vpn-router-autoselect-sites"] = "https://secret.invalid/?token=private"
	preview := transfer.Compare(before, after)
	if preview.Domains.Changed != 1 || preview.Domains.Added != 1 || preview.Apps.Removed != 1 || preview.Subscriptions.Changed != 1 || preview.Nodes != 1 {
		t.Fatalf("wrong changes: %+v", preview)
	}
	encoded, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"fixture-secret", "different-provider-secret", "inline-private-key", "local://", "secret.invalid", "token=private"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatal("preview leaked credential/value", secret)
		}
	}
}

func TestPreviewFingerprintIgnoresLearningAndProviderTimestamps(t *testing.T) {
	st, caches, ui := payloadFixture(t)
	before, err := transfer.Build(st, caches, ui, 500)
	if err != nil {
		t.Fatal(err)
	}
	body, err := transfer.Encode(before)
	if err != nil {
		t.Fatal(err)
	}
	after, err := transfer.Decode(body)
	if err != nil {
		t.Fatal(err)
	}
	after.CreatedAt = time.Now().UTC()
	after.DomainRules[0].CheckCount = 20
	after.DomainRules[0].LastCheckedAt = time.Now().UTC()
	after.Subscriptions[0].Cache.FetchedAt = time.Now().UTC()
	after.Subscriptions[0].Subscription.TrafficDownload = 999
	if transfer.Fingerprint(before) != transfer.Fingerprint(after) {
		t.Fatal("background counters invalidate every preview")
	}
	if preview := transfer.Compare(before, after); preview.Domains.Unchanged != 1 || preview.Subscriptions.Unchanged != 1 {
		t.Fatal("operational counters reported as policy changes")
	}
	after.DomainRules[0].Enabled = false
	if transfer.Fingerprint(before) == transfer.Fingerprint(after) {
		t.Fatal("actual policy change not detected")
	}
}
