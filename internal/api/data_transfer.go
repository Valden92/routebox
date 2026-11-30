package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/subscription"
	"github.com/Valden92/routebox/internal/transfer"
)

var (
	errDataChanged        = errors.New("данные изменились после предпросмотра")
	errDataSnapshot       = errors.New("не удалось получить полный снимок данных")
	errDataBusy           = errors.New("маршрутизатор занят")
	errDataPreviewExpired = errors.New("предпросмотр устарел")
)

type dataPreviewEntry struct {
	file    []byte
	target  [32]byte
	expires time.Time
}

type dataTransfers struct {
	mu       sync.Mutex
	previews map[string]dataPreviewEntry
	// Unit-test fixture; nil uses the actual manager/apply path, never a second daemon.
	runtime *dataTransferRuntime
}

type dataTransferRuntime struct {
	running func() bool
	apply   func(context.Context, config.Settings, func() error) (bool, error)
}

func (s *Server) dataRuntime() dataTransferRuntime {
	if s.transfers.runtime != nil {
		return *s.transfers.runtime
	}
	return dataTransferRuntime{
		running: func() bool { return s.SingBox != nil && s.SingBox.Running() },
		apply:   s.ensureRouterSettingsLocked,
	}
}

func (s *Server) captureTransfer(st config.Settings, ui map[string]string) (transfer.Payload, error) {
	if transfer.ValidateUI(ui) != nil {
		return transfer.Payload{}, transfer.ErrFormat
	}
	caches := map[string]subscription.Cache{}
	for _, sub := range st.Subscriptions {
		if !transfer.ValidID(sub.ID) {
			return transfer.Payload{}, errDataSnapshot
		}
		cache, err := readTransferCache(st.DataDir, sub.ID)
		if os.IsNotExist(err) && subscription.IsRemoteURL(sub.URL) {
			cache = subscription.Cache{SubscriptionID: sub.ID}
			err = nil
		}
		if err != nil {
			return transfer.Payload{}, errDataSnapshot
		}
		caches[sub.ID] = cache
	}
	s.events.mu.Lock()
	limit := s.events.limit
	s.events.mu.Unlock()
	payload, err := transfer.Build(st, caches, ui, limit)
	if err != nil {
		return transfer.Payload{}, errors.Join(errDataSnapshot, err)
	}
	return payload, nil
}

func decodeDataRequest(w http.ResponseWriter, r *http.Request, value any, maxBytes int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		writeJSONError(w, 400, "invalid_data_request", "Некорректный запрос переноса данных")
		return false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeJSONError(w, 400, "invalid_data_request", "Некорректный запрос переноса данных")
		return false
	}
	return true
}

func writeDataError(w http.ResponseWriter, err error, backupID string) {
	status, code, message := 500, "data_import_failed", "Перенос не завершился. Проверьте диагностику конфигурации перед повторной попыткой."
	switch {
	case errors.Is(err, transfer.ErrPassphrase):
		status, code, message = 400, "invalid_backup_password", transfer.ErrPassphrase.Error()
	case errors.Is(err, transfer.ErrPassword):
		status, code, message = 400, "invalid_backup_password", transfer.ErrPassword.Error()
	case errors.Is(err, transfer.ErrSize):
		status, code, message = 400, "backup_too_large", "Резервная копия слишком велика: данные до 8 МиБ, файл до 12 МиБ"
	case errors.Is(err, errDataChanged):
		status, code, message = 409, "data_changed", "Правила, подписки или настройки изменились. Постройте предпросмотр заново."
	case errors.Is(err, errDataSnapshot):
		status, code, message = 409, "data_snapshot_unavailable", "Не удалось прочитать полный снимок подписок и настроек. Проверьте их состояние и повторите попытку."
	case errors.Is(err, transfer.ErrFormat):
		status, code, message = 400, "invalid_backup", transfer.ErrFormat.Error()
	case errors.Is(err, errDataBusy):
		status, code, message = 409, "data_busy", "Дождитесь завершения подбора сервера или другого изменения VPN и повторите попытку."
	case errors.Is(err, errDataPreviewExpired):
		status, code, message = 410, "data_preview_expired", "Срок предпросмотра истёк. Выберите файл и проверьте изменения заново."
	case errors.Is(err, config.ErrTransactionRollback):
		status, code, message = 500, "data_restore_failed", "Не удалось восстановить файл настроек после ошибки. Сохранена резервная копия перед импортом. Проверьте состояние приложения."
	default:
		var failure *routerApplyError
		if errors.As(err, &failure) && failure.rollback == "failed" {
			code, message = "data_network_restore_failed", "Применение и восстановление маршрутизатора не завершились успешно. Доступна резервная копия перед импортом."
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": message, "backupId": backupID})
}

func (s *Server) exportData(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Password string            `json:"password"`
		UI       map[string]string `json:"uiPreferences"`
	}
	if !decodeDataRequest(w, r, &request, 1<<20) {
		return
	}
	if !transfer.ValidPassphrase(request.Password) {
		writeDataError(w, transfer.ErrPassphrase, "")
		return
	}
	var payload transfer.Payload
	err := s.Store.Transaction(func(current config.Settings, _ func(config.Settings) error) error {
		var captureErr error
		payload, captureErr = s.captureTransfer(current, request.UI)
		return captureErr
	})
	if err != nil {
		writeDataError(w, err, "")
		return
	}
	plain, err := transfer.Encode(payload)
	if err != nil {
		writeDataError(w, err, "")
		return
	}
	file, err := transfer.Seal(plain, request.Password)
	if err != nil {
		writeDataError(w, err, "")
		return
	}
	s.events.append("data_export", "export_prepared")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"file": string(file), "fileName": "router-box-backup.routebox"})
}

func (s *Server) previewData(w http.ResponseWriter, r *http.Request) {
	var request struct {
		File     string            `json:"file"`
		Password string            `json:"password"`
		UI       map[string]string `json:"uiPreferences"`
	}
	if !decodeDataRequest(w, r, &request, 16<<20) {
		return
	}
	if !transfer.ValidPassphrase(request.Password) {
		writeDataError(w, transfer.ErrPassphrase, "")
		return
	}
	plain, err := transfer.Open([]byte(request.File), request.Password)
	if err != nil {
		writeDataError(w, err, "")
		return
	}
	incoming, err := transfer.Decode(plain)
	if err != nil {
		writeDataError(w, err, "")
		return
	}
	var current transfer.Payload
	err = s.Store.Transaction(func(settings config.Settings, _ func(config.Settings) error) error {
		var captureErr error
		current, captureErr = s.captureTransfer(settings, request.UI)
		return captureErr
	})
	if err != nil {
		writeDataError(w, err, "")
		return
	}
	now := time.Now()
	token := uuid.NewString()
	s.transfers.mu.Lock()
	for key, value := range s.transfers.previews {
		if now.After(value.expires) {
			delete(s.transfers.previews, key)
		}
	}
	if len(s.transfers.previews) >= 8 {
		s.transfers.mu.Unlock()
		writeJSONError(w, 429, "too_many_data_previews", "Закройте старые предпросмотры или подождите несколько минут")
		return
	}
	s.transfers.previews[token] = dataPreviewEntry{file: []byte(request.File), target: transfer.Fingerprint(current), expires: now.Add(5 * time.Minute)}
	s.transfers.mu.Unlock()
	writeJSON(w, map[string]any{"token": token, "createdAt": incoming.CreatedAt, "changes": transfer.Compare(current, incoming), "requiresReconnect": s.dataRuntime().running(), "currentEventHistoryLimit": current.Preferences.EventHistoryLimit})
}

func (s *Server) cancelDataPreview(w http.ResponseWriter, r *http.Request) {
	s.transfers.mu.Lock()
	delete(s.transfers.previews, chi.URLParam(r, "id"))
	s.transfers.mu.Unlock()
	writeJSON(w, map[string]string{"status": "canceled"})
}

func (s *Server) dataState(w http.ResponseWriter, _ *http.Request) {
	st := s.Store.Get()
	state := map[string]any{"importId": "", "uiPreferences": map[string]string{}, "backupId": ""}
	if st.LastDataImport != nil {
		state["importId"] = st.LastDataImport.ID
		state["backupId"] = st.LastDataImport.BackupID
		if transfer.ValidateUI(st.LastDataImport.UIPreferences) == nil && len(st.LastDataImport.UIPreferences) > 0 {
			state["uiPreferences"] = maps.Clone(st.LastDataImport.UIPreferences)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, state)
}

func backupPath(dataDir, id string) (string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return "", transfer.ErrFormat
	}
	return filepath.Join(dataDir, "backups", "before-import-"+id+".routebox"), nil
}

func (s *Server) downloadDataBackup(w http.ResponseWriter, r *http.Request) {
	path, err := backupPath(s.Store.Get().DataDir, chi.URLParam(r, "id"))
	if err != nil {
		writeJSONError(w, 404, "backup_not_found", "Резервная копия не найдена")
		return
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > transfer.MaxFileBytes {
		writeJSONError(w, 404, "backup_not_found", "Резервная копия недоступна")
		return
	}
	file, err := readTransferFile(path, transfer.MaxFileBytes)
	if err != nil {
		writeJSONError(w, 404, "backup_not_found", "Резервная копия недоступна")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]string{"file": string(file), "fileName": "router-box-before-import.routebox"})
}

// Kept separate from HTTP serialization to exercise runtime/data failures with
// a fake router in package tests. Caller holds runtimeMu and autoMu.
func (s *Server) applyData(ctx context.Context, token, password string, ui map[string]string) (string, error) {
	s.transfers.mu.Lock()
	entry, exists := s.transfers.previews[token]
	s.transfers.mu.Unlock()
	if !exists || time.Now().After(entry.expires) {
		return "", errDataPreviewExpired
	}
	if !transfer.ValidPassphrase(password) {
		return "", transfer.ErrPassphrase
	}
	plain, err := transfer.Open(entry.file, password)
	if err != nil {
		return "", err
	}
	incoming, err := transfer.Decode(plain)
	if err != nil {
		return "", err
	}
	backupID := ""
	var staged []string
	committed := false
	defer func() {
		if !committed {
			for _, path := range staged {
				_ = os.Remove(path)
			}
		}
	}()
	err = s.Store.Transaction(func(current config.Settings, save func(config.Settings) error) error {
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		before, captureErr := s.captureTransfer(current, ui)
		if captureErr != nil {
			return captureErr
		}
		if transfer.Fingerprint(before) != entry.target {
			return errDataChanged
		}
		oldBytes, encodeErr := transfer.Encode(before)
		if encodeErr != nil {
			return encodeErr
		}
		backup, sealErr := transfer.Seal(oldBytes, password)
		if sealErr != nil {
			return sealErr
		}
		backupID = uuid.NewString()
		path, pathErr := backupPath(current.DataDir, backupID)
		if pathErr != nil {
			return pathErr
		}
		if mkdirErr := os.MkdirAll(filepath.Dir(path), 0o700); mkdirErr != nil {
			return mkdirErr
		}
		if writeErr := writePrivateConfig(path, backup); writeErr != nil {
			return writeErr
		}
		prepared, prepareErr := transfer.Prepare(incoming, current)
		if prepareErr != nil {
			return prepareErr
		}
		prepared.Settings.LastDataImport = &config.DataImportState{ID: token, BackupID: backupID, UIPreferences: maps.Clone(prepared.UI)}
		dir := filepath.Join(current.DataDir, "subscriptions")
		if mkdirErr := os.MkdirAll(dir, 0o700); mkdirErr != nil {
			return mkdirErr
		}
		for id, cache := range prepared.Caches {
			path := filepath.Join(dir, id+".json")
			staged = append(staged, path)
			body, marshalErr := json.Marshal(cache)
			if marshalErr != nil {
				return marshalErr
			}
			if writeErr := writePrivateConfig(path, body); writeErr != nil {
				return writeErr
			}
		}
		commit := func() error {
			if saveErr := save(prepared.Settings); saveErr != nil {
				return saveErr
			}
			// The whole-import confirmation explicitly includes the incoming history
			// policy. Its current limit is guarded against a concurrent preference edit.
			_, retentionErr := s.events.setRetention(prepared.EventHistoryLimit, before.Preferences.EventHistoryLimit, maxEventLimit)
			return retentionErr
		}
		runtime := s.dataRuntime()
		if runtime.running() {
			_, applyErr := runtime.apply(withApplyReason(ctx, "data_import"), prepared.Settings, commit)
			return applyErr
		}
		return commit()
	})
	if err != nil {
		return backupID, err
	}
	committed = true
	s.transfers.mu.Lock()
	delete(s.transfers.previews, token)
	s.transfers.mu.Unlock()
	return backupID, nil
}

func (s *Server) importData(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Token    string            `json:"token"`
		Password string            `json:"password"`
		UI       map[string]string `json:"uiPreferences"`
		Confirm  bool              `json:"confirmReplace"`
	}
	if !decodeDataRequest(w, r, &request, 1<<20) {
		return
	}
	if !request.Confirm {
		writeJSONError(w, 400, "data_confirmation_required", "Подтвердите замену данных после предпросмотра")
		return
	}
	s.runtimeMu.RLock()
	defer s.runtimeMu.RUnlock()
	if s.shuttingDown || s.stopRequested.Load() {
		writeJSONError(w, 503, "shutting_down", "Демон завершает работу")
		return
	}
	if !s.autoMu.TryLock() {
		writeDataError(w, errDataBusy, "")
		return
	}
	defer s.autoMu.Unlock()
	busy := false
	s.autoSelectJobs.Range(func(_, value any) bool {
		job := value.(*autoSelectJob)
		select {
		case <-job.done:
		default:
			busy = true
		}
		return !busy
	})
	if busy {
		writeDataError(w, errDataBusy, "")
		return
	}
	current := s.Store.Get()
	if current.LastDataImport != nil && current.LastDataImport.ID == request.Token {
		s.dataState(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	backupID, err := s.applyData(ctx, request.Token, request.Password, request.UI)
	if err != nil {
		s.events.append("data_import", "import_rejected")
		writeDataError(w, err, backupID)
		return
	}
	s.events.append("data_import", "import_completed")
	s.dataState(w, r)
}

// Ignore a stale temporary backup name from any future directory listing; all
// downloadable identifiers must still pass backupPath's canonical UUID check.
func dataBackupID(name string) string {
	if !strings.HasPrefix(name, "before-import-") || !strings.HasSuffix(name, ".routebox") {
		return ""
	}
	id := strings.TrimSuffix(strings.TrimPrefix(name, "before-import-"), ".routebox")
	if _, err := backupPath("", id); err != nil {
		return ""
	}
	return id
}

// Keep read/modify request sequences from straddling a replacement of all data.
// Background core operations are separately serialized by autoMu; refresh writes
// to old cache IDs cannot affect the newly generated cache IDs.
func (s *Server) serializeDataRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Subscription GET handlers can repair a saved selection; other GETs are
		// observational and must remain responsive while imports are being prepared.
		if r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/subscriptions") && r.URL.Path != "/api/data/state" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/data/import" {
			if !s.dataMu.TryLock() {
				writeDataError(w, errDataBusy, "")
				return
			}
			defer s.dataMu.Unlock()
		} else {
			s.dataMu.RLock()
			defer s.dataMu.RUnlock()
		}
		next.ServeHTTP(w, r)
	})
}

func readTransferFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, transfer.ErrSize
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, transfer.ErrSize
	}
	return body, nil
}

func readTransferCache(dataDir, id string) (subscription.Cache, error) {
	body, err := readTransferFile(filepath.Join(dataDir, "subscriptions", id+".json"), transfer.MaxPayloadBytes)
	if err != nil {
		return subscription.Cache{}, err
	}
	var cache subscription.Cache
	err = json.Unmarshal(body, &cache)
	return cache, err
}

func (s *Server) listDataBackups(w http.ResponseWriter, _ *http.Request) {
	type backup struct {
		ID        string    `json:"id"`
		CreatedAt time.Time `json:"createdAt"`
	}
	result := []backup{}
	entries, err := os.ReadDir(filepath.Join(s.Store.Get().DataDir, "backups"))
	if err != nil && !os.IsNotExist(err) {
		writeJSONError(w, 500, "backups_unavailable", "Не удалось прочитать список резервных копий")
		return
	}
	for _, entry := range entries {
		id := dataBackupID(entry.Name())
		if id == "" {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil || !info.Mode().IsRegular() || info.Size() > transfer.MaxFileBytes {
			continue
		}
		result = append(result, backup{ID: id, CreatedAt: info.ModTime().UTC()})
	}
	slices.SortFunc(result, func(a, b backup) int {
		if a.CreatedAt.After(b.CreatedAt) {
			return -1
		}
		if a.CreatedAt.Before(b.CreatedAt) {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(result) > 10 {
		result = result[:10]
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, result)
}
