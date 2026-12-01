package config_test

import (
	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/geoip"
	"testing"
)

func TestGeoPolicyAndEvidenceAreDetachedSnapshots(t *testing.T) {
	s, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Update(func(st *config.Settings) {
		st.GeoIP = geoip.Policy{Rules: []geoip.Rule{{Country: "RU", Forbidden: []string{"personal"}}}}
		st.DomainRules = []config.DomainRule{{ID: "a", GeoIP: &geoip.Result{Countries: []string{"RU"}, Addresses: []string{"1.0.0.1"}}}}
	}); err != nil {
		t.Fatal(err)
	}
	copy := s.Get()
	copy.GeoIP.Rules[0].Forbidden[0] = "direct"
	copy.DomainRules[0].GeoIP.Countries[0] = "US"
	copy.DomainRules[0].GeoIP.Addresses[0] = "2.0.0.1"
	after := s.Get()
	if after.GeoIP.Rules[0].Forbidden[0] != "personal" || after.DomainRules[0].GeoIP.Countries[0] != "RU" || after.DomainRules[0].GeoIP.Addresses[0] != "1.0.0.1" {
		t.Fatal("shared mutable GeoIP snapshot")
	}
}
