package api

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
)

const eventLimit = 500
const maxEventLimit = 10000
const eventFileLimit = 4 << 20

type storedEvent struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Reason  string    `json:"reason"`
	Outcome string    `json:"outcome"`
}

type journalEvent struct {
	storedEvent
	Kind   string `json:"kind"`
	Level  string `json:"level"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type journalSnapshot struct {
	Version            int            `json:"version"`
	Limit              int            `json:"limit"`
	Events             []journalEvent `json:"events"`
	PersistenceWarning bool           `json:"persistenceWarning"`
}

// Only allowlisted codes enter storage. Never copy request bodies, URLs, node
// names, core errors or raw logs into diagnostics, even when loading an old file.
type eventJournal struct {
	mu          sync.Mutex
	path        string
	entries     []storedEvent
	warning     bool
	loadWarning bool
	limit       int
}

func describeEvent(e storedEvent) (journalEvent, bool) {
	var kind, title string
	switch e.Reason {
	case "application_started":
		kind, title = "application", "Запуск Router BOX"
	case "application_stopped":
		kind, title = "application", "Завершение Router BOX"
	case "data_export":
		kind, title = "configuration", "Экспорт данных"
	case "data_import":
		kind, title = "configuration", "Импорт данных"
	case "startup":
		kind, title = "configuration", "Начальная конфигурация"
	case "configuration_change", "manual_reapply":
		kind, title = "configuration", "Применение конфигурации"
	case "personal_enabled":
		kind, title = "personal", "Включение личного VPN"
	case "personal_disabled":
		kind, title = "personal", "Выключение личного VPN"
	case "subscription_changed":
		kind, title = "server", "Применение подписки или сервера"
	case "system_vpn_changed":
		kind, title = "system", "Изменение режима системного VPN"
	case "auto_select":
		kind, title = "server", "Применение сервера после автовыбора"
	case "rules_changed":
		kind, title = "rules", "Обновление правил"
	case "background_learning":
		kind, title = "rules", "Правила фонового обучения"
	case "rule_save":
		kind, title = "rules", "Сохранение правила"
	case "rule_update":
		kind, title = "rules", "Изменение правила"
	case "rule_delete":
		kind, title = "rules", "Удаление правила"
	case "rules_clear":
		kind, title = "rules", "Очистка группы правил"
	case "server_select":
		kind, title = "server", "Выбор сервера"
	case "subscription_activate":
		kind, title = "server", "Выбор подписки"
	case "subscription_save":
		kind, title = "server", "Сохранение подписки"
	case "subscription_delete":
		kind, title = "server", "Удаление подписки"
	case "subscription_refresh":
		kind, title = "server", "Обновление подписки"
	case "settings_save":
		kind, title = "configuration", "Сохранение настроек"
	case "personal_connect_request":
		kind, title = "personal", "Запрос включения личного VPN"
	case "personal_disconnect_request":
		kind, title = "personal", "Запрос выключения личного VPN"
	case "reapply_request":
		kind, title = "configuration", "Запрос повторного применения"
	default:
		return journalEvent{}, false
	}
	level, detail := "info", ""
	switch e.Outcome {
	case "export_prepared":
		detail = "Зашифрованная резервная копия подготовлена для сохранения в файл."
	case "import_completed":
		detail = "Данные импортированы. Резервная копия прежних данных сохранена с паролем импортированного файла."
	case "import_rejected":
		level, detail = "error", "Импорт не завершился. Проверьте диагностику конфигурации и результат восстановления перед повторной попыткой."
	case "started":
		detail = "Демон запущен. Предыдущие события сохранены в истории."
	case "stopped":
		detail = "Сетевое ядро Router BOX остановлено при завершении приложения."
	case "completed":
		detail = "Запрос выполнен. Результат применения, если оно требовалось, записан отдельно."
	case "request_failed":
		level, detail = "error", "Запрос завершился ошибкой. Изменения могли сохраниться; проверьте соседнее событие применения и диагностику конфигурации."
	case "applied":
		detail = "Конфигурация применена, готовность маршрутизатора проверена."
	case "unchanged":
		detail = "Конфигурация не изменилась — перезапуск не потребовался."
	case "rules_published":
		detail = "Правила опубликованы без перезапуска VPN. Подтверждение загрузки от ядра недоступно; уже открытые соединения сохраняют маршрут."
	case "rules_unchanged":
		detail = "Состав правил не изменился; повторная публикация не потребовалась."
	case "rules_failed":
		level, detail = "error", "Обновление правил не завершилось. Работающий VPN не перезапускался."
	case "rejected":
		level, detail = "error", "Кандидат отклонён до замены рабочего процесса."
	case "rolled_back":
		level, detail = "error", "Применение не удалось. Предыдущая рабочая конфигурация и процесс восстановлены."
	case "failed":
		level, detail = "error", "Запуск не удался. Файл восстановлен; ранее работающего маршрутизатора не было."
	case "rollback_failed":
		level, detail = "error", "Применение и восстановление не завершились успешно. Проверьте состояние сети."
	default:
		return journalEvent{}, false
	}
	return journalEvent{storedEvent: e, Kind: kind, Level: level, Title: title, Detail: detail}, true
}

func newEventJournal(dataDir string) *eventJournal {
	j := &eventJournal{limit: eventLimit}
	if dataDir == "" {
		j.warning = true
		return j
	}
	j.path = filepath.Join(dataDir, "events.json")
	info, statErr := os.Lstat(j.path)
	if os.IsNotExist(statErr) {
		return j
	}
	if statErr != nil || !info.Mode().IsRegular() {
		j.loadWarning = true
		return j
	}
	file, err := os.Open(j.path)
	if os.IsNotExist(err) {
		return j
	}
	if err != nil {
		j.loadWarning = true
		return j
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, eventFileLimit+1))
	var saved struct {
		Version int           `json:"version"`
		Limit   *int          `json:"limit"`
		Events  []storedEvent `json:"events"`
	}
	if err != nil || len(body) > eventFileLimit || json.Unmarshal(body, &saved) != nil || saved.Version != 1 || len(saved.Events) > maxEventLimit {
		j.loadWarning = true
		return j
	}
	if saved.Limit != nil {
		if *saved.Limit >= 1 && *saved.Limit <= maxEventLimit {
			j.limit = *saved.Limit
		} else {
			j.loadWarning = true
		}
	}
	seen := map[string]bool{}
	for _, e := range saved.Events {
		if _, valid := describeEvent(e); !valid || e.At.IsZero() || e.At.Year() < 2020 || e.At.Year() > 9999 {
			j.loadWarning = true
			continue
		}
		if _, parseErr := uuid.Parse(e.ID); parseErr != nil || seen[e.ID] {
			j.loadWarning = true
			continue
		}
		seen[e.ID] = true
		j.entries = append(j.entries, e)
	}
	if len(j.entries) > j.limit {
		j.entries = slices.Clone(j.entries[len(j.entries)-j.limit:])
		j.loadWarning = true
	}
	return j
}

func (j *eventJournal) append(reason, outcome string) {
	if j == nil {
		return
	}
	e := storedEvent{ID: uuid.NewString(), At: time.Now().UTC(), Reason: reason, Outcome: outcome}
	if _, valid := describeEvent(e); !valid {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, e)
	if len(j.entries) > j.limit {
		j.entries = slices.Clone(j.entries[len(j.entries)-j.limit:])
	}
	if j.path == "" {
		return
	}
	j.warning = j.persist(j.entries, j.limit) != nil
}

func writeEventFile(path string, body []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".events-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if _, err = file.Write(body); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (j *eventJournal) snapshot() journalSnapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.snapshotLocked()
}

func (j *eventJournal) snapshotLocked() journalSnapshot {
	result := journalSnapshot{Version: 1, Limit: j.limit, Events: []journalEvent{}, PersistenceWarning: j.warning || j.loadWarning}
	for i := len(j.entries) - 1; i >= 0; i-- {
		if event, valid := describeEvent(j.entries[i]); valid {
			result.Events = append(result.Events, event)
		}
	}
	return result
}

func (s *Server) listEvents(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.events.snapshot())
}

func (s *Server) exportEvents(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Disposition", `attachment; filename="router-box-events.json"`)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.events.snapshot())
}

// Classify only fixed route templates, not user-controlled paths or bodies.
func eventRequestReason(method, route string) string {
	route = strings.TrimSuffix(route, "/")
	switch {
	case method == "POST" && route == "/api/rules":
		return "rule_save"
	case method == "PUT" && route == "/api/rules/{id}":
		return "rule_update"
	case method == "DELETE" && route == "/api/rules/{id}":
		return "rule_delete"
	case method == "POST" && route == "/api/rules/clear":
		return "rules_clear"
	case method == "POST" && route == "/api/subscriptions/{id}/select":
		return "server_select"
	case method == "POST" && route == "/api/subscriptions/{id}/activate":
		return "subscription_activate"
	case method == "POST" && route == "/api/subscriptions/{id}/refresh":
		return "subscription_refresh"
	case method == "POST" && route == "/api/subscriptions":
		return "subscription_save"
	case method == "PUT" && route == "/api/subscriptions/{id}":
		return "subscription_save"
	case method == "DELETE" && route == "/api/subscriptions/{id}", method == "POST" && route == "/api/subscriptions/delete":
		return "subscription_delete"
	case method == "PUT" && route == "/api/settings":
		return "settings_save"
	case method == "POST" && route == "/api/personal-vpn/connect":
		return "personal_connect_request"
	case method == "POST" && route == "/api/personal-vpn/disconnect":
		return "personal_disconnect_request"
	case method == "POST" && route == "/api/personal-vpn/reapply":
		return "reapply_request"
	default:
		return ""
	}
}

func (s *Server) recordEventRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrapped := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(wrapped, r)
		reason := eventRequestReason(r.Method, chi.RouteContext(r.Context()).RoutePattern())
		if reason == "" {
			return
		}
		outcome := "completed"
		if wrapped.Status() >= 400 {
			outcome = "request_failed"
		}
		s.events.append(reason, outcome)
	})
}

func (t *configApplyTracker) recordApplyEvent(reason string) {
	t.mu.RLock()
	state := t.state
	t.mu.RUnlock()
	outcome := state.Phase
	if state.Unchanged {
		outcome = "unchanged"
	}
	t.events.append(reason, outcome)
}
