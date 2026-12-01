package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/routing"
)

type connectionRuleSnapshot struct {
	ID       string           `json:"id"`
	Target   string           `json:"target"`
	Path     config.RoutePath `json:"path"`
	Enabled  bool             `json:"enabled"`
	ExecPath string           `json:"execPath,omitempty"`
}

var errConnectionRuleChanged = errors.New("правило изменилось после подтверждения")
var errRouterProcessProtected = errors.New("router_process_protected")

// Only a single selected deny can be disabled. Adding a deny preserves existing
// routing rules so disabling it reveals the previous route again.
func (s *Server) connectionRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind      string                  `json:"kind"`
		Target    string                  `json:"target"`
		Operation string                  `json:"operation"`
		Confirm   bool                    `json:"confirm"`
		Expected  *connectionRuleSnapshot `json:"expected,omitempty"`
	}
	if !decodeDataRequest(w, r, &req, 32<<10) {
		return
	}
	if !req.Confirm {
		writeJSONError(w, 400, "confirmation_required", "Подтвердите действие с правилом")
		return
	}
	if req.Kind != "domain" && req.Kind != "app" || req.Operation != "block" && req.Operation != "disable" {
		writeJSONError(w, 400, "invalid_connection_rule", "Некорректное действие с правилом")
		return
	}
	if req.Kind == "domain" {
		target, err := routing.NormalizeBlockPattern(req.Target)
		if err != nil || strings.HasPrefix(target, "*.") {
			writeJSONError(w, 400, "invalid_connection_rule", "Для запрета из соединения нужен точный домен")
			return
		}
		req.Target = target
	} else if strings.TrimSpace(req.Target) != req.Target || req.Target == "" || len(req.Target) > 1024 || strings.ContainsAny(req.Target, "\x00\r\n/\\") {
		writeJSONError(w, 400, "invalid_connection_rule", "Некорректное имя приложения")
		return
	}
	changed, id := false, ""
	err := s.Store.Transaction(func(current config.Settings, save func(config.Settings) error) error {
		if req.Operation == "disable" {
			if req.Expected == nil || req.Expected.ID == "" || req.Expected.Path != config.RouteBlock || !req.Expected.Enabled {
				return errConnectionRuleChanged
			}
			if req.Kind == "domain" {
				for i, rule := range current.DomainRules {
					if rule.ID != req.Expected.ID {
						continue
					}
					if rule.Pattern != req.Expected.Target || rule.Path != req.Expected.Path || rule.Enabled != req.Expected.Enabled {
						return errConnectionRuleChanged
					}
					// A parent suffix can be selected explicitly, with its scope in the dialog.
					if _, matches := routing.BlockingDomainRule([]config.DomainRule{rule}, req.Target); !matches {
						return errConnectionRuleChanged
					}
					current.DomainRules[i].Enabled = false
					changed, id = true, rule.ID
					return save(current)
				}
			} else {
				for i, rule := range current.AppRules {
					if rule.ID != req.Expected.ID {
						continue
					}
					if rule.ProcessName != req.Target || rule.ProcessName != req.Expected.Target || rule.ExecPath != req.Expected.ExecPath || rule.Path != req.Expected.Path || rule.Enabled != req.Expected.Enabled {
						return errConnectionRuleChanged
					}
					current.AppRules[i].Enabled = false
					changed, id = true, rule.ID
					return save(current)
				}
			}
			return errConnectionRuleChanged
		}
		if req.Kind == "app" {
			if routing.ProtectedRouterProcess(req.Target, current) {
				return errRouterProcessProtected
			}
			for _, rule := range current.AppRules {
				if rule.Enabled && rule.ProcessName == req.Target && rule.Path == config.RouteBlock {
					id = rule.ID
					return nil
				}
			}
			id = uuid.NewString()
			current.AppRules = append(current.AppRules, config.AppRule{ID: id, ProcessName: req.Target, Path: config.RouteBlock, Enabled: true})
		} else {
			if existing, blocked := routing.BlockingDomainRule(current.DomainRules, req.Target); blocked {
				id = existing.ID
				return nil
			}
			id = uuid.NewString()
			current.DomainRules = append(current.DomainRules, config.DomainRule{ID: id, Pattern: req.Target, Path: config.RouteBlock, Source: "manual", Enabled: true, CreatedAt: time.Now()})
		}
		changed = true
		return save(current)
	})
	if err != nil {
		if errors.Is(err, errConnectionRuleChanged) {
			writeJSONError(w, 409, "connection_rule_changed", "Правило изменилось. Обновите список и подтвердите заново")
			return
		}
		if errors.Is(err, errRouterProcessProtected) {
			writeJSONError(w, 400, "router_process_protected", "Нельзя запретить соединения сетевого ядра Router BOX")
			return
		}
		writeJSONError(w, 500, "connection_rule_save_failed", "Не удалось сохранить правило")
		return
	}
	if !changed {
		writeJSON(w, map[string]any{"id": id, "status": "unchanged"})
		return
	}
	if _, err = s.reapplyPersonalIfRunning(withApplyReason(r.Context(), "rules_changed")); err != nil {
		s.events.append("rule_save", "request_failed")
		writeJSONError(w, 500, "reapply_failed", "Правило сохранено, но публикация не подтверждена. Проверьте диагностику конфигурации")
		return
	}
	s.events.append("rule_save", "completed")
	writeJSON(w, map[string]any{"id": id, "status": "saved"})
}
