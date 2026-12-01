package geoip_test

import (
	"bytes"
	"compress/gzip"
	"net/netip"
	"reflect"
	"testing"

	"github.com/Valden92/routebox/internal/geoip"
)

func compressed(t *testing.T, data string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if _, err := z.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestCountryRangesAndInvalidDatabases(t *testing.T) {
	data := compressed(t, "1.0.0.0,1.0.0.255,RU\n2.0.0.0,2.0.0.255,US\n2001:4860::,2001:4860:ffff:ffff:ffff:ffff:ffff:ffff,US\n")
	db, err := geoip.ParseDBIP(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ ip, country string }{{"1.0.0.0", "RU"}, {"1.0.0.255", "RU"}, {"1.0.1.0", ""}, {"::ffff:1.0.0.1", "RU"}, {"2.0.0.1", "US"}, {"2001:4860::8888", "US"}, {"10.0.0.1", ""}, {"127.0.0.1", ""}, {"::1", ""}} {
		if got := db.Country(netip.MustParseAddr(tc.ip)); got != tc.country {
			t.Fatalf("%s: %s", tc.ip, got)
		}
	}
	for _, raw := range []string{"", "1.0.0.0,1.0.0.255,RU\n1.0.0.128,1.0.1.1,US\n", "bad,2.0.0.0,RU\n", "2.0.0.0,1.0.0.0,RU\n", "1.0.0.0,::1,RU\n", "1.0.0.0,1.0.0.1,Russia\n"} {
		if _, parseErr := geoip.ParseDBIP(bytes.NewReader(compressed(t, raw))); parseErr == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	if _, err = geoip.ParseDBIP(bytes.NewReader(data[:len(data)-3])); err == nil {
		t.Fatal("accepted truncated gzip")
	}
}

func TestPolicyUnknownMixedCountriesZonesAndPreferenceConflicts(t *testing.T) {
	p := geoip.Policy{Enabled: true, Rules: []geoip.Rule{{Country: "RU", Forbidden: []string{"personal"}}, {Country: "US", Preferred: "personal"}, {Zone: "ru", Forbidden: []string{"work"}}}}
	for _, tc := range []struct {
		name, host string
		result     geoip.Result
		forbidden  []string
		preferred  string
	}{
		{"RU", "site.com", geoip.Result{Complete: true, Countries: []string{"RU"}}, []string{"personal"}, ""},
		{"US", "site.com", geoip.Result{Complete: true, Countries: []string{"US"}}, []string{}, "personal"},
		{"unknown", "site.com", geoip.Result{}, []string{}, ""},
		{"empty countries cannot claim completeness", "site.com", geoip.Result{Complete: true}, []string{}, ""},
		{"mixed", "site.com", geoip.Result{Complete: true, Countries: []string{"RU", "US"}}, []string{"personal"}, ""},
		{"zone differs from country", "site.ru", geoip.Result{Complete: true, Countries: []string{"US"}}, []string{"work"}, "personal"},
		{"zone boundary", "notru.com", geoip.Result{Complete: true, Countries: []string{"DE"}}, []string{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := geoip.Evaluate(p, tc.host, tc.result)
			if !reflect.DeepEqual(d.Forbidden, tc.forbidden) || d.Preferred != tc.preferred {
				t.Fatalf("%+v", d)
			}
		})
	}
	p.Enabled = false
	if d := geoip.Evaluate(p, "site.ru", geoip.Result{}); len(d.Forbidden) > 0 || d.Preferred != "" {
		t.Fatal(d)
	}
	p = geoip.Policy{Enabled: true, Rules: []geoip.Rule{{Country: "US", Preferred: "personal"}, {Country: "RU", Preferred: "direct"}}}
	if geoip.Evaluate(p, "site.com", geoip.Result{Complete: true, Countries: []string{"US", "RU"}}).Preferred != "" {
		t.Fatal("conflicting preferences guessed")
	}
}

func TestPolicyValidationNormalizationAndCloning(t *testing.T) {
	p, err := (geoip.Policy{Enabled: true, Rules: []geoip.Rule{{Zone: ".РФ", Forbidden: []string{"personal", "personal"}}}}).Normalized()
	if err != nil {
		t.Fatal(err)
	}
	if p.Rules[0].Zone != "xn--p1ai" || len(p.Rules[0].Forbidden) != 1 {
		t.Fatal(p)
	}
	if len(geoip.Evaluate(p, "сайт.рф", geoip.Result{}).Forbidden) != 1 {
		t.Fatal("IDN zone not matched")
	}
	clone := p.Clone()
	clone.Rules[0].Forbidden[0] = "work"
	if p.Rules[0].Forbidden[0] != "personal" {
		t.Fatal("policy clone aliases")
	}
	for _, rule := range []geoip.Rule{{Country: "RUS", Forbidden: []string{"personal"}}, {Country: "ZZ", Forbidden: []string{"work"}}, {Country: "RU", Zone: "ru", Preferred: "direct"}, {Zone: "a.ru", Preferred: "direct"}, {Zone: "*", Preferred: "direct"}, {Country: "RU", Preferred: "block"}, {Country: "RU", Preferred: "personal", Forbidden: []string{"personal"}}, {Country: "RU"}} {
		if _, validationErr := (geoip.Policy{Rules: []geoip.Rule{rule}}).Normalized(); validationErr == nil {
			t.Fatalf("accepted %+v", rule)
		}
	}
}

func TestUnknownGeographyMatchesNoCountry(t *testing.T) {
	for _, country := range []string{"RU", "US", "DE", "NL", "CN"} {
		p := geoip.Policy{Enabled: true, Rules: []geoip.Rule{{Country: country, Preferred: "work", Forbidden: []string{"personal"}}}}
		for _, result := range []geoip.Result{{}, {Complete: true}, {Countries: []string{}, Complete: false}} {
			d := geoip.Evaluate(p, "site.test", result)
			if len(d.Forbidden) > 0 || d.Preferred != "" {
				t.Fatalf("unknown matched %s: %+v", country, d)
			}
		}
		matched := geoip.Evaluate(p, "site.test", geoip.Result{Countries: []string{country}, Complete: true})
		if len(matched.Forbidden) != 1 || matched.Preferred != "work" {
			t.Fatalf("known country %s not matched", country)
		}
	}
	p := geoip.Policy{Enabled: true, Rules: []geoip.Rule{{Zone: "ru", Forbidden: []string{"personal"}}}}
	if len(geoip.Evaluate(p, "site.ru", geoip.Result{}).Forbidden) != 1 {
		t.Fatal("unknown IP disabled an explicit zone rule")
	}
}
