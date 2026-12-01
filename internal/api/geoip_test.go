package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/geoip"
	"github.com/Valden92/routebox/internal/probe"
)

func geoFixture(t *testing.T) *Server {
	t.Helper()
	s := routingSettingsFixture(t, true)
	if err := s.Store.Update(func(st *config.Settings) {
		st.DomainRules = nil
		st.GeoIP = geoip.Policy{Enabled: true, Rules: []geoip.Rule{{Country: "RU", Forbidden: []string{"personal"}}}}
	}); err != nil {
		t.Fatal(err)
	}
	s.geoLookup = func(context.Context, string) geoip.Result {
		return geoip.Result{Complete: true, Countries: []string{"RU"}}
	}
	s.siteReport = func(context.Context, string) probe.SiteReport {
		return probe.SiteReport{Results: []probe.PathResult{{Path: config.RoutePersonal, Available: true}}}
	}
	return s
}

func TestGeoAutoLearningNeverFallsBackToForbiddenPersonal(t *testing.T) {
	for _, countries := range [][]string{{"RU"}, {"RU", "US"}} {
		for _, background := range []bool{false, true} {
			s := geoFixture(t)
			s.geoLookup = func(context.Context, string) geoip.Result {
				return geoip.Result{Complete: len(countries) > 0, Countries: countries}
			}
			r, err := s.autoLearnHost(context.Background(), "site.test", false, background)
			if err != nil || r.Rule.ID != "" || r.SuggestedPath != "" || r.Message == "" || len(s.Store.Get().DomainRules) != 0 {
				t.Fatalf("forbidden route saved: %+v %v", r, err)
			}
		}
	}
}
func TestGeoPreferredRouteManualPreservationAndPolicyRace(t *testing.T) {
	s := geoFixture(t)
	if err := s.Store.Update(func(st *config.Settings) {
		st.GeoIP.Rules[0].Preferred = "work"
		st.DomainRules = []config.DomainRule{{ID: "manual", Pattern: "manual.test", Path: config.RoutePersonal, Source: "manual", Enabled: true}}
	}); err != nil {
		t.Fatal(err)
	}
	s.siteReport = func(context.Context, string) probe.SiteReport {
		return probe.SiteReport{Results: []probe.PathResult{{Path: config.RouteDirect, Available: true}, {Path: config.RouteWork, Available: true}, {Path: config.RoutePersonal, Available: true}}}
	}
	r, err := s.autoLearnHost(context.Background(), "site.test", false, false)
	if err != nil || r.Rule.Path != config.RouteWork {
		t.Fatalf("preference: %+v %v", r, err)
	}
	r, err = s.autoLearnHost(context.Background(), "manual.test", false, false)
	if err != nil || r.Rule.Path != config.RoutePersonal || !r.Rule.Enabled {
		t.Fatal("manual rule overwritten", r, err)
	}
	s = geoFixture(t)
	if err = s.Store.Update(func(st *config.Settings) { st.GeoIP.Enabled = false }); err != nil {
		t.Fatal(err)
	}
	s.siteReport = func(context.Context, string) probe.SiteReport {
		if updateErr := s.Store.Update(func(st *config.Settings) { st.GeoIP.Enabled = true }); updateErr != nil {
			t.Fatal(updateErr)
		}
		return probe.SiteReport{Results: []probe.PathResult{{Path: config.RoutePersonal, Available: true}}}
	}
	r, err = s.autoLearnHost(context.Background(), "race.test", false, false)
	if err != nil || r.Rule.ID != "" {
		t.Fatal("policy changed during probe bypassed", r, err)
	}
}
func TestGeoPassiveLearningRespectsForbiddenWorkAndDisabledLearning(t *testing.T) {
	s := geoFixture(t)
	if err := s.Store.Update(func(st *config.Settings) { st.GeoIP.Rules[0].Forbidden = []string{"work"} }); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.passiveLearnWorkHost("site.test"); err != nil || changed || len(s.Store.Get().DomainRules) != 0 {
		t.Fatal("passive work bypassed", changed, err)
	}
	setBackgroundLearning(t, s, false)
	s.geoLookup = func(context.Context, string) geoip.Result {
		t.Fatal("disabled learning queried geography")
		return geoip.Result{}
	}
	if changed, err := s.passiveLearnWorkHost("site.test"); err != nil || changed {
		t.Fatal(changed, err)
	}
}
func geoRequest(t *testing.T, s *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(data)))
	return w
}

func TestGeoPolicyConfirmationOnlySavesSettingsAndRejectsStalePreview(t *testing.T) {
	s := routingSettingsFixture(t, true)
	if err := s.Store.Update(func(st *config.Settings) {
		st.DomainRules = append(st.DomainRules, config.DomainRule{ID: "manual", Pattern: "manual.test", Path: config.RoutePersonal, Source: "manual", Enabled: true})
	}); err != nil {
		t.Fatal(err)
	}
	p := geoip.Policy{Enabled: true, Rules: []geoip.Rule{{Country: "RU", Forbidden: []string{"personal"}}}}
	w := geoRequest(t, s, "POST", "/api/geoip/preview", p)
	var preview geoPreviewResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || len(preview.DisabledIDs) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	before := s.Store.Get()
	request := map[string]any{"policy": p, "token": preview.Token, "confirm": false}
	if w = geoRequest(t, s, "PUT", "/api/geoip", request); w.Code != 400 || !reflect.DeepEqual(before, s.Store.Get()) {
		t.Fatal("missing confirmation mutated settings")
	}
	request["confirm"] = true
	w = geoRequest(t, s, "PUT", "/api/geoip", request)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	after := s.Store.Get()
	if !reflect.DeepEqual(before.DomainRules, after.DomainRules) || !after.GeoIP.Enabled {
		t.Fatal("saving policy changed existing rules")
	}
	before = after
	w = geoRequest(t, s, "PUT", "/api/geoip", request)
	if w.Code != 409 || !reflect.DeepEqual(before, s.Store.Get()) {
		t.Fatal("stale preview accepted")
	}
}
