package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
)

var (
	errEventLimitInvalid   = errors.New("недопустимый лимит истории")
	errEventHistoryChanged = errors.New("история изменилась после подтверждения")
	errEventHistoryWrite   = errors.New("не удалось сохранить лимит истории")
)

// Caller holds j.mu. The settings file is independent of routing settings.
func (j *eventJournal) persist(entries []storedEvent, limit int) error {
	body, err := json.Marshal(struct {
		Version int           `json:"version"`
		Limit   int           `json:"limit"`
		Events  []storedEvent `json:"events"`
	}{1, limit, entries})
	if err != nil {
		return err
	}
	return writeEventFile(j.path, body)
}

func (j *eventJournal) setRetention(limit, expectedLimit, confirmedRemove int) (journalSnapshot, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if limit < 1 || limit > maxEventLimit || confirmedRemove < 0 {
		return j.snapshotLocked(), errEventLimitInvalid
	}
	remove := max(0, len(j.entries)-limit)
	if expectedLimit != j.limit || remove > confirmedRemove {
		return j.snapshotLocked(), errEventHistoryChanged
	}
	if limit == j.limit {
		return j.snapshotLocked(), nil
	}
	entries := slices.Clone(j.entries[remove:])
	// Commit to disk before removing any in-memory events. Failure is atomic for
	// this explicit action; routine logging still remains best effort.
	if j.path == "" || j.persist(entries, limit) != nil {
		j.warning = true
		return j.snapshotLocked(), errEventHistoryWrite
	}
	j.entries, j.limit = entries, limit
	j.warning = false
	return j.snapshotLocked(), nil
}

func (s *Server) updateEventRetention(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Limit           int `json:"limit"`
		ExpectedLimit   int `json:"expectedLimit"`
		ConfirmedRemove int `json:"confirmedRemove"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_event_limit", "Укажите целое число записей от 1 до 10 000")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "invalid_event_limit", "Некорректная настройка хранения истории")
		return
	}
	result, err := s.events.setRetention(request.Limit, request.ExpectedLimit, request.ConfirmedRemove)
	switch {
	case errors.Is(err, errEventLimitInvalid):
		writeJSONError(w, http.StatusBadRequest, "invalid_event_limit", "Укажите целое число записей от 1 до 10 000")
	case errors.Is(err, errEventHistoryChanged):
		writeJSONError(w, http.StatusConflict, "event_history_changed", "История или её лимит изменились. Проверьте количество записей и подтвердите заново")
	case err != nil:
		writeJSONError(w, http.StatusInternalServerError, "event_history_write_failed", "Не удалось сохранить настройку. Прежний лимит и история сохранены")
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, result)
	}
}
