package transfer_test

import (
	"testing"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/geoip"
	"github.com/Valden92/routebox/internal/transfer"
)

func TestGeoPolicyTransferAndUntrustedHistoricalCountry(t *testing.T) {
	st, caches, ui := payloadFixture(t)
	st.GeoIP = geoip.Policy{Enabled: true, Rules: []geoip.Rule{{Country: "RU", Forbidden: []string{"personal"}}, {Zone: "ru", Forbidden: []string{"personal"}}}}
	st.DomainRules = append(st.DomainRules, config.DomainRule{ID: "auto", Pattern: "site.test", Path: config.RoutePersonal, Source: "auto", Enabled: true, GeoIP: &geoip.Result{Complete: true, Countries: []string{"US"}}})
	st.DomainRules = append(st.DomainRules, config.DomainRule{ID: "zone", Pattern: "site.ru", Path: config.RoutePersonal, Source: "auto", Enabled: true})
	p, err := transfer.Build(st, caches, ui, 500)
	if err != nil {
		t.Fatal(err)
	}
	preview := transfer.Compare(p, p)
	if preview.GeoIPDisabled != 1 || preview.Domains.Changed != 1 {
		t.Fatalf("preview hid imported disable: %+v", preview)
	}
	fingerprint := transfer.Fingerprint(p)
	p.DomainRules[1].GeoIP.CheckedAt = p.CreatedAt
	if fingerprint != transfer.Fingerprint(p) {
		t.Fatal("diagnostic GeoIP time changed import fingerprint")
	}
	prepared, err := transfer.Prepare(p, config.DefaultSettings(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if !prepared.Settings.GeoIP.Enabled || !prepared.Settings.DomainRules[1].Enabled || prepared.Settings.DomainRules[2].Enabled || !prepared.Settings.DomainRules[0].Enabled {
		t.Fatal("transfer bypassed policy or changed manual rule")
	}
	p.Preferences.GeoIP.Rules[0].Preferred = "block"
	if transfer.Validate(p) == nil {
		t.Fatal("invalid policy accepted")
	}
}
