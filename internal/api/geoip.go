package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/geoip"
	"github.com/Valden92/routebox/internal/probe"
)

func (s *Server) geoManager() *geoip.Manager {
	s.geoOnce.Do(func() { s.geoDB = geoip.NewManager(s.Store.Get().DataDir) })
	return s.geoDB
}
func (s *Server) geoResult(ctx context.Context, host string) geoip.Result {
	if s.geoLookup != nil {
		return s.geoLookup(ctx, host)
	}
	return s.geoManager().Resolve(ctx, host)
}
func geoBestPath(report probe.SiteReport, d geoip.Decision) (config.RoutePath, bool) {
	order := []string{"direct", "work", "personal"}
	if d.Preferred != "" {
		order = append([]string{d.Preferred}, order...)
	}
	for _, path := range order {
		if slices.Contains(d.Forbidden, path) {
			continue
		}
		for _, r := range report.Results {
			if string(r.Path) == path && r.Available && !r.Skipped {
				return r.Path, true
			}
		}
	}
	return "", false
}
func (s *Server) geoSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"policy": s.Store.Get().GeoIP, "database": s.geoManager().Info()})
}
func (s *Server) geoUpdateDatabase(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if !decodeDataRequest(w, r, &req, 1024) {
		return
	}
	if !req.Confirm {
		writeJSONError(w, 400, "confirmation_required", "Подтвердите загрузку базы DB-IP")
		return
	}
	info, err := s.geoManager().Update(r.Context())
	if err != nil {
		writeJSONError(w, 502, "geoip_download_failed", "Не удалось обновить базу стран; прежняя база сохранена")
		return
	}
	writeJSON(w, info)
}

type geoPreviewResponse struct {
	Token       string   `json:"token"`
	DisabledIDs []string `json:"disabledIds"`
	Examples    []string `json:"examples"`
}

func geoPolicyPreview(st config.Settings, p geoip.Policy, info geoip.Info) geoPreviewResponse {
	encoded, _ := json.Marshal(struct {
		Current  geoip.Policy
		Proposed geoip.Policy
		Rules    []config.DomainRule
		Database geoip.Info
	}{st.GeoIP, p, st.DomainRules, info})
	sum := sha256.Sum256(encoded)
	resp := geoPreviewResponse{Token: hex.EncodeToString(sum[:]), DisabledIDs: []string{}, Examples: []string{}}
	for _, rule := range st.DomainRules {
		if !rule.Enabled || rule.Source != "auto" {
			continue
		}
		result := geoip.Result{}
		if rule.GeoIP != nil && info.Ready && rule.GeoIP.Release == info.Release && time.Since(rule.GeoIP.CheckedAt) < 24*time.Hour {
			result = *rule.GeoIP
		}
		if slices.Contains(geoip.Evaluate(p, rule.Pattern, result).Forbidden, string(rule.Path)) {
			resp.DisabledIDs = append(resp.DisabledIDs, rule.ID)
			if len(resp.Examples) < 10 {
				resp.Examples = append(resp.Examples, rule.Pattern)
			}
		}
	}
	return resp
}
func (s *Server) geoPreview(w http.ResponseWriter, r *http.Request) {
	var p geoip.Policy
	if !decodeDataRequest(w, r, &p, 64<<10) {
		return
	}
	normalized, err := p.Normalized()
	if err != nil {
		writeJSONError(w, 400, "invalid_geoip_policy", err.Error())
		return
	}
	writeJSON(w, geoPolicyPreview(s.Store.Get(), normalized, s.geoManager().Info()))
}

var errGeoPolicyChanged = errors.New("географическая политика или правила изменились")

func (s *Server) geoSaveSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Policy  geoip.Policy `json:"policy"`
		Token   string       `json:"token"`
		Confirm bool         `json:"confirm"`
	}
	if !decodeDataRequest(w, r, &req, 64<<10) {
		return
	}
	p, err := req.Policy.Normalized()
	if err != nil {
		writeJSONError(w, 400, "invalid_geoip_policy", err.Error())
		return
	}
	if !req.Confirm {
		writeJSONError(w, 400, "confirmation_required", "Подтвердите изменение географической политики")
		return
	}
	info := s.geoManager().Info()
	disabled := 0
	err = s.Store.Transaction(func(st config.Settings, save func(config.Settings) error) error {
		preview := geoPolicyPreview(st, p, info)
		if req.Token != preview.Token {
			return errGeoPolicyChanged
		}
		st.GeoIP = p
		for i := range st.DomainRules {
			if slices.Contains(preview.DisabledIDs, st.DomainRules[i].ID) {
				st.DomainRules[i].Enabled = false
				st.DomainRules[i].LastError = "Отключено по подтверждённой географической политике"
				disabled++
			}
		}
		return save(st)
	})
	if errors.Is(err, errGeoPolicyChanged) {
		writeJSONError(w, 409, "geoip_changed", "Правила изменились; повторите предпросмотр перед сохранением")
		return
	}
	if err != nil {
		writeJSONError(w, 500, "geoip_save_failed", "Не удалось сохранить географическую политику")
		return
	}
	if disabled > 0 {
		if _, err = s.reapplyPersonalIfRunning(withApplyReason(r.Context(), "rules_changed")); err != nil {
			writeJSONError(w, 500, "reapply_failed", "Политика сохранена, но публикация правил не подтверждена; проверьте диагностику")
			return
		}
	}
	writeJSON(w, map[string]any{"status": "saved", "disabled": disabled})
}
