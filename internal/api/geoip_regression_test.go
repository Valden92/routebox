package api

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/geoip"
	"github.com/Valden92/routebox/internal/probe"
)

func TestGeoUnknownCanLearnPersonalAndExistingWorkingPathStaysStable(t *testing.T) {
	s := geoFixture(t)
	s.geoLookup = func(context.Context, string) geoip.Result { return geoip.Result{} }
	r, err := s.autoLearnHost(context.Background(), "unknown.test", false, false)
	if err != nil || r.Rule.Path != config.RoutePersonal || !r.Rule.Enabled {
		t.Fatalf("unknown incorrectly forbidden: %+v %v", r, err)
	}
	s.geoLookup = func(context.Context, string) geoip.Result {
		return geoip.Result{Complete: true, Countries: []string{"NL", "GB"}}
	}
	s.siteReport = func(context.Context, string) probe.SiteReport {
		return probe.SiteReport{Results: []probe.PathResult{{Path: config.RouteDirect, Available: true}, {Path: config.RoutePersonal, Available: true}}}
	}
	r, err = s.autoLearnHost(context.Background(), "unknown.test", false, true)
	if err != nil || r.Rule.Path != config.RoutePersonal || !r.Rule.Enabled {
		t.Fatalf("working existing route changed: %+v %v", r, err)
	}
	s.geoLookup = func(context.Context, string) geoip.Result {
		return geoip.Result{Complete: true, Countries: []string{"RU"}}
	}
	r, err = s.autoLearnHost(context.Background(), "unknown.test", false, true)
	if err != nil || r.Rule.Path != config.RoutePersonal || !r.Rule.Enabled || r.Message == "" {
		t.Fatalf("policy silently altered existing route: %+v %v", r, err)
	}
}

func reviewFixture(t *testing.T) *Server {
	t.Helper()
	s := geoFixture(t)
	if err := s.Store.Update(func(st *config.Settings) {
		st.DomainRules = []config.DomainRule{
			{ID: "active-ru", Pattern: "ru.test", Source: "auto", Path: config.RoutePersonal, Enabled: true},
			{ID: "active-unknown", Pattern: "unknown.test", Source: "auto", Path: config.RoutePersonal, Enabled: true},
			{ID: "manual", Pattern: "manual.test", Source: "manual", Path: config.RoutePersonal, Enabled: true},
			{ID: "old-nl", Pattern: "nl.test", Source: "auto", Path: config.RoutePersonal, LastError: legacyGeoDisabled},
			{ID: "old-unknown", Pattern: "old-unknown.test", Source: "auto", Path: config.RoutePersonal, GeoIPDisabled: true},
			{ID: "old-ru", Pattern: "old-ru.test", Source: "auto", Path: config.RoutePersonal, LastError: legacyGeoDisabled},
			{ID: "user-off", Pattern: "user.test", Source: "auto", Path: config.RoutePersonal},
		}
	}); err != nil {
		t.Fatal(err)
	}
	s.geoLookup = func(_ context.Context, host string) geoip.Result {
		if host == "ru.test" || host == "old-ru.test" {
			return geoip.Result{Complete: true, Countries: []string{"RU"}}
		}
		if host == "nl.test" {
			return geoip.Result{Complete: true, Countries: []string{"NL"}}
		}
		return geoip.Result{}
	}
	return s
}

func reviewPreview(t *testing.T, s *Server, operation string) geoReviewResponse {
	t.Helper()
	w := geoRequest(t, s, "POST", "/api/geoip/review", map[string]string{"operation": operation})
	var preview geoReviewResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	return preview
}

func TestExplicitGeoReviewOnlyChangesConfirmedMatchingAutoRules(t *testing.T) {
	s := reviewFixture(t)
	before := s.Store.Get()
	preview := reviewPreview(t, s, "apply")
	if preview.Count != 1 || preview.Examples[0] != "ru.test" || preview.Unresolved != 1 || !reflect.DeepEqual(before, s.Store.Get()) {
		t.Fatal("preview mutated rules or matched unknown country", preview)
	}
	request := map[string]any{"token": preview.Token, "confirm": false}
	if w := geoRequest(t, s, "POST", "/api/geoip/review/apply", request); w.Code != 400 || !reflect.DeepEqual(before, s.Store.Get()) {
		t.Fatal("missing confirmation mutated data")
	}
	request["confirm"] = true
	w := geoRequest(t, s, "POST", "/api/geoip/review/apply", request)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	after := s.Store.Get()
	if after.DomainRules[0].Enabled || !after.DomainRules[0].GeoIPDisabled || !reflect.DeepEqual(before.DomainRules[1:], after.DomainRules[1:]) {
		t.Fatal("wrong explicit apply scope")
	}
	if !reflect.DeepEqual(before.GeoIP, after.GeoIP) {
		t.Fatal("rule review changed policy settings")
	}
}

func TestGeoRestoreLeavesUserDisabledAndStillForbiddenRulesAlone(t *testing.T) {
	s := reviewFixture(t)
	preview := reviewPreview(t, s, "restore")
	if preview.Count != 2 {
		t.Fatal(preview)
	}
	w := geoRequest(t, s, "POST", "/api/geoip/review/apply", map[string]any{"token": preview.Token, "confirm": true})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	after := s.Store.Get()
	if !after.DomainRules[3].Enabled || !after.DomainRules[4].Enabled || after.DomainRules[5].Enabled || after.DomainRules[6].Enabled || after.DomainRules[4].GeoIPDisabled {
		t.Fatal("incorrect restoration scope")
	}
	if w = geoRequest(t, s, "POST", "/api/geoip/review/apply", map[string]any{"token": preview.Token, "confirm": true}); w.Code != 409 {
		t.Fatal("reused preview accepted")
	}
}

func TestGeoReviewRejectsStaleAndExpiredConfirmations(t *testing.T) {
	s := reviewFixture(t)
	preview := reviewPreview(t, s, "restore")
	if w := geoRequest(t, s, "PUT", "/api/rules/old-nl", map[string]bool{"enabled": false}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	before := s.Store.Get()
	w := geoRequest(t, s, "POST", "/api/geoip/review/apply", map[string]any{"token": preview.Token, "confirm": true})
	if w.Code != 409 || !reflect.DeepEqual(before, s.Store.Get()) {
		t.Fatal("stale restoration overrode manual disable")
	}
	preview = reviewPreview(t, s, "restore")
	s.geoReviewMu.Lock()
	entry := s.geoReviews[preview.Token]
	entry.expires = time.Now().Add(-time.Second)
	s.geoReviews[preview.Token] = entry
	s.geoReviewMu.Unlock()
	if w = geoRequest(t, s, "POST", "/api/geoip/review/apply", map[string]any{"token": preview.Token, "confirm": true}); w.Code != 409 {
		t.Fatal("expired confirmation accepted")
	}
}

func TestGeoDisabledProvenanceSurvivesLearningUntilManualAction(t *testing.T) {
	s := reviewFixture(t)
	_, err := s.autoLearnHost(context.Background(), "nl.test", false, true)
	if err != nil {
		t.Fatal(err)
	}
	rule := s.Store.Get().DomainRules[3]
	if rule.Enabled || rule.LastError != legacyGeoDisabled {
		t.Fatal("learning erased GeoIP disable provenance")
	}
	if w := geoRequest(t, s, "PUT", "/api/rules/old-nl", map[string]bool{"enabled": false}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	rule = s.Store.Get().DomainRules[3]
	if geoDisabledRule(rule) {
		t.Fatal("manual disable remained eligible for GeoIP restore")
	}
}
