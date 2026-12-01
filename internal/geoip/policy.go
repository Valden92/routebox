package geoip

import (
	"errors"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

type Rule struct {
	Country   string   `json:"country,omitempty"`
	Zone      string   `json:"zone,omitempty"`
	Preferred string   `json:"preferred,omitempty"`
	Forbidden []string `json:"forbidden"`
}
type Policy struct {
	Enabled bool   `json:"enabled"`
	Rules   []Rule `json:"rules"`
}
type Result struct {
	Countries []string  `json:"countries"`
	Addresses []string  `json:"addresses"`
	Complete  bool      `json:"complete"`
	Reason    string    `json:"reason,omitempty"`
	Release   string    `json:"release,omitempty"`
	CheckedAt time.Time `json:"checkedAt"`
}
type Decision struct {
	Preferred string   `json:"preferred,omitempty"`
	Forbidden []string `json:"forbidden"`
}

func validPath(path string) bool { return path == "direct" || path == "work" || path == "personal" }
func validCountry(country string) bool {
	return len(country) == 2 && country[0] >= 'A' && country[0] <= 'Z' && country[1] >= 'A' && country[1] <= 'Z' && country != "ZZ"
}

func (p Policy) Normalized() (Policy, error) {
	if len(p.Rules) > 100 {
		return Policy{}, errors.New("слишком много условий GeoIP")
	}
	p = p.Clone()
	for i := range p.Rules {
		r := &p.Rules[i]
		r.Country = strings.ToUpper(strings.TrimSpace(r.Country))
		r.Zone = strings.TrimPrefix(strings.TrimSpace(r.Zone), ".")
		zone, err := idna.Lookup.ToASCII(strings.ToLower(r.Zone))
		if err != nil {
			return Policy{}, errors.New("некорректная доменная зона")
		}
		r.Zone = zone
		if (r.Country == "") == (r.Zone == "") || r.Country != "" && !validCountry(r.Country) || len(r.Zone) > 63 || strings.ContainsAny(r.Zone, ".*/\\ :\t\n") {
			return Policy{}, errors.New("укажите либо код страны, либо одну доменную зону")
		}
		if r.Zone != "" {
			for _, c := range r.Zone {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
					return Policy{}, errors.New("некорректная доменная зона")
				}
			}
		}
		if r.Preferred != "" && !validPath(r.Preferred) {
			return Policy{}, errors.New("некорректный предпочтительный маршрут")
		}
		for _, path := range r.Forbidden {
			if !validPath(path) {
				return Policy{}, errors.New("некорректный запрещённый маршрут")
			}
		}
		slices.Sort(r.Forbidden)
		r.Forbidden = slices.Compact(r.Forbidden)
		if slices.Contains(r.Forbidden, r.Preferred) || r.Preferred == "" && len(r.Forbidden) == 0 {
			return Policy{}, errors.New("выберите предпочтение или запрет маршрута без противоречия")
		}
	}
	return p, nil
}

func (p Policy) Clone() Policy {
	p.Rules = slices.Clone(p.Rules)
	for i := range p.Rules {
		p.Rules[i].Forbidden = slices.Clone(p.Rules[i].Forbidden)
	}
	return p
}

func (r Result) Clone() Result {
	r.Countries = slices.Clone(r.Countries)
	r.Addresses = slices.Clone(r.Addresses)
	return r
}

// Every possible country contributes its restrictions. Missing geography never
// lifts a country restriction; conflicting preferences fall back to normal order.
func Evaluate(p Policy, host string, result Result) Decision {
	d := Decision{Forbidden: []string{}}
	if !p.Enabled {
		return d
	}
	host, _ = idna.Lookup.ToASCII(strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(host, "*."), ".")))
	prefs := map[string]bool{}
	complete := result.Complete && len(result.Countries) > 0
	for _, country := range result.Countries {
		if !validCountry(country) {
			complete = false
		}
	}
	for _, r := range p.Rules {
		matches := r.Zone != "" && strings.HasSuffix(host, "."+r.Zone) || r.Country != "" && slices.Contains(result.Countries, r.Country)
		if matches || r.Country != "" && !complete {
			d.Forbidden = append(d.Forbidden, r.Forbidden...)
		}
		if matches && r.Preferred != "" && (r.Zone != "" || complete) {
			prefs[r.Preferred] = true
		}
	}
	slices.Sort(d.Forbidden)
	d.Forbidden = slices.Compact(d.Forbidden)
	if len(prefs) == 1 {
		for path := range prefs {
			if !slices.Contains(d.Forbidden, path) {
				d.Preferred = path
			}
		}
	}
	return d
}
