package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/geoip"
)

const legacyGeoDisabled = "Отключено по подтверждённой географической политике"

func geoDisabledRule(rule config.DomainRule) bool {
	return rule.GeoIPDisabled || rule.LastError == legacyGeoDisabled || rule.LastError == "Маршрут запрещён географической политикой"
}

type geoReviewResponse struct {
	Token      string   `json:"token"`
	Operation  string   `json:"operation"`
	Count      int      `json:"count"`
	Unresolved int      `json:"unresolved"`
	Examples   []string `json:"examples"`
}
type geoReviewEntry struct {
	response    geoReviewResponse
	fingerprint [32]byte
	expires     time.Time
	ids         map[string]geoip.Result
}

func geoReviewFingerprint(st config.Settings, info geoip.Info) [32]byte {
	st.DomainRules = slices.Clone(st.DomainRules)
	for i := range st.DomainRules {
		r := &st.DomainRules[i]
		r.GeoIP = nil
		r.LastCheckedAt = time.Time{}
		r.LastSuccessAt = time.Time{}
		r.CheckCount = 0
	}
	encoded, _ := json.Marshal(struct {
		Policy   geoip.Policy
		Rules    []config.DomainRule
		Database geoip.Info
	}{st.GeoIP, st.DomainRules, info})
	return sha256.Sum256(encoded)
}

// Review is a separate explicit action. Resolving hostnames does not change any
// settings; the frozen result can only be committed against the same snapshot.
func (s *Server) geoReview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Operation string `json:"operation"`
	}
	if !decodeDataRequest(w, r, &req, 1024) {
		return
	}
	if req.Operation != "apply" && req.Operation != "restore" {
		writeJSONError(w, 400, "invalid_geoip_review", "Выберите проверку или восстановление правил")
		return
	}
	st := s.Store.Get()
	info := s.geoManager().Info()
	entry := geoReviewEntry{response: geoReviewResponse{Operation: req.Operation, Examples: []string{}}, fingerprint: geoReviewFingerprint(st, info), expires: time.Now().Add(5 * time.Minute), ids: map[string]geoip.Result{}}
	var candidates []config.DomainRule
	for _, rule := range st.DomainRules {
		if rule.Source != "auto" || rule.Path == config.RouteBlock {
			continue
		}
		if req.Operation == "apply" && !rule.Enabled || req.Operation == "restore" && (rule.Enabled || !geoDisabledRule(rule)) {
			continue
		}
		if len(candidates) >= 500 {
			entry.response.Unresolved++
			continue
		}
		candidates = append(candidates, rule)
	}
	needsCountry := false
	for _, rule := range st.GeoIP.Rules {
		if st.GeoIP.Enabled && rule.Country != "" {
			needsCountry = true
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	results := make([]geoip.Result, len(candidates))
	jobs := make(chan int, len(candidates))
	for i := range candidates {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for worker := 0; worker < min(6, len(candidates)); worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if needsCountry && ctx.Err() == nil {
					results[i] = s.geoResult(ctx, candidates[i].Pattern)
				}
			}
		}()
	}
	wg.Wait()
	for i, rule := range candidates {
		result := results[i]
		known := geoip.Evaluate(st.GeoIP, rule.Pattern, result)
		blocked := slices.Contains(known.Forbidden, string(rule.Path))
		selected := req.Operation == "apply" && blocked || req.Operation == "restore" && !blocked
		if selected {
			entry.ids[rule.ID] = result.Clone()
			if len(entry.response.Examples) < 12 {
				entry.response.Examples = append(entry.response.Examples, rule.Pattern)
			}
		}
		if needsCountry && !result.Complete {
			entry.response.Unresolved++
		}
	}
	entry.response.Count = len(entry.ids)
	if entry.response.Count == 0 {
		writeJSON(w, entry.response)
		return
	}
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		writeJSONError(w, 500, "geoip_review_failed", "Не удалось создать предпросмотр")
		return
	}
	entry.response.Token = hex.EncodeToString(secret)
	s.geoReviewMu.Lock()
	if s.geoReviews == nil {
		s.geoReviews = map[string]geoReviewEntry{}
	}
	for token, old := range s.geoReviews {
		if time.Now().After(old.expires) {
			delete(s.geoReviews, token)
		}
	}
	if len(s.geoReviews) >= 16 {
		s.geoReviewMu.Unlock()
		writeJSONError(w, 429, "geoip_review_limit", "Подождите несколько минут перед новой проверкой")
		return
	}
	s.geoReviews[entry.response.Token] = entry
	s.geoReviewMu.Unlock()
	writeJSON(w, entry.response)
}

func (s *Server) geoApplyReview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token   string `json:"token"`
		Confirm bool   `json:"confirm"`
	}
	if !decodeDataRequest(w, r, &req, 2048) {
		return
	}
	if !req.Confirm {
		writeJSONError(w, 400, "confirmation_required", "Подтвердите изменение существующих правил")
		return
	}
	s.geoReviewMu.Lock()
	entry, ok := s.geoReviews[req.Token]
	delete(s.geoReviews, req.Token)
	s.geoReviewMu.Unlock()
	if !ok || time.Now().After(entry.expires) {
		writeJSONError(w, 409, "geoip_changed", "Предпросмотр устарел — выполните проверку заново")
		return
	}
	info := s.geoManager().Info()
	err := s.Store.Transaction(func(st config.Settings, save func(config.Settings) error) error {
		if geoReviewFingerprint(st, info) != entry.fingerprint {
			return errGeoPolicyChanged
		}
		if len(entry.ids) == 0 {
			return nil
		}
		for i := range st.DomainRules {
			rule := &st.DomainRules[i]
			result, selected := entry.ids[rule.ID]
			if !selected {
				continue
			}
			rule.Enabled = entry.response.Operation == "restore"
			rule.GeoIPDisabled = !rule.Enabled
			copyGeo := result.Clone()
			rule.GeoIP = &copyGeo
			if rule.Enabled {
				rule.LastError = ""
			} else {
				rule.LastError = legacyGeoDisabled
			}
		}
		return save(st)
	})
	if errors.Is(err, errGeoPolicyChanged) {
		writeJSONError(w, 409, "geoip_changed", "Правила или политика изменились — выполните проверку заново")
		return
	}
	if err != nil {
		writeJSONError(w, 500, "geoip_save_failed", "Не удалось сохранить изменение правил")
		return
	}
	if len(entry.ids) > 0 {
		if _, err = s.reapplyPersonalIfRunning(withApplyReason(r.Context(), "rules_changed")); err != nil {
			writeJSONError(w, 500, "reapply_failed", "Правила сохранены, но публикация не подтверждена; проверьте диагностику")
			return
		}
	}
	writeJSON(w, map[string]any{"status": "saved", "changed": len(entry.ids)})
}
