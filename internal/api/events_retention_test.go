package api

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Valden92/routebox/internal/config"
)

func TestEventRetentionGrowsTrimsAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	j := newEventJournal(dir)
	for range 6 {
		j.append("rule_save", "completed")
	}
	before := j.snapshot()
	grown, err := j.setRetention(1000, eventLimit, 0)
	if err != nil || grown.Limit != 1000 || !reflect.DeepEqual(before.Events, grown.Events) {
		t.Fatal("increase changed history", err)
	}
	trimmed, err := j.setRetention(3, 1000, 3)
	if err != nil || trimmed.Limit != 3 || !reflect.DeepEqual(trimmed.Events, before.Events[:3]) {
		t.Fatal("did not keep newest entries", err)
	}
	j = newEventJournal(dir)
	if !reflect.DeepEqual(j.snapshot(), trimmed) {
		t.Fatal("limit or events changed after restart")
	}
	j.append("rule_delete", "completed")
	if next := j.snapshot(); len(next.Events) != 3 || next.Events[0].Reason != "rule_delete" || next.Events[1].ID != trimmed.Events[0].ID {
		t.Fatal("appending ignored custom retention")
	}
}

func TestEventRetentionDoesNotTrimWithoutFreshConfirmation(t *testing.T) {
	j := newEventJournal(t.TempDir())
	for range 4 {
		j.append("startup", "applied")
	}
	for _, tc := range []struct {
		name                       string
		limit, expected, confirmed int
		want                       error
	}{
		{"missing deletion approval", 2, 500, 0, errEventHistoryChanged},
		{"stale limit", 2, 1000, 2, errEventHistoryChanged},
		{"zero", 0, 500, 0, errEventLimitInvalid},
		{"negative", -1, 500, 0, errEventLimitInvalid},
		{"too large", maxEventLimit + 1, 500, 0, errEventLimitInvalid},
		{"negative approval", 2, 500, -1, errEventLimitInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := j.snapshot()
			_, err := j.setRetention(tc.limit, tc.expected, tc.confirmed)
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(before, j.snapshot()) {
				t.Fatal("rejected setting changed history", err)
			}
		})
	}
	j.append("rule_save", "completed")
	if _, err := j.setRetention(2, 500, 2); !errors.Is(err, errEventHistoryChanged) {
		t.Fatal("new events exceeded approved removal", err)
	}
}

func TestEventRetentionSaveFailureKeepsLimitAndAllEntries(t *testing.T) {
	j := newEventJournal(t.TempDir())
	for range 5 {
		j.append("startup", "applied")
	}
	before := j.snapshot()
	original, err := os.ReadFile(j.path)
	if err != nil {
		t.Fatal(err)
	}
	originalPath := j.path
	j.path = filepath.Join(t.TempDir(), "missing", "events.json")
	if _, err = j.setRetention(1, 500, 4); !errors.Is(err, errEventHistoryWrite) {
		t.Fatal("write failure not reported", err)
	}
	after := j.snapshot()
	if !after.PersistenceWarning || before.Limit != after.Limit || !reflect.DeepEqual(before.Events, after.Events) {
		t.Fatal("failed save removed events")
	}
	actual, err := os.ReadFile(originalPath)
	if err != nil || string(actual) != string(original) {
		t.Fatal("old file changed", err)
	}
	j.path = originalPath
	recovered, err := j.setRetention(1, 500, 4)
	if err != nil || recovered.PersistenceWarning || recovered.Limit != 1 || len(recovered.Events) != 1 {
		t.Fatal("could not recover after write failure", err)
	}
}

func TestEventRetentionLoadsLegacyFileAndDefaultsInvalidLimit(t *testing.T) {
	for _, limit := range []string{"", `,"limit":0`, `,"limit":10001`} {
		t.Run("limit"+limit, func(t *testing.T) {
			dir := t.TempDir()
			j := newEventJournal(dir)
			j.append("startup", "applied")
			records, _ := json.Marshal(j.entries)
			body := `{"version":1` + limit + `,"events":` + string(records) + `}`
			if err := os.WriteFile(j.path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			result := newEventJournal(dir).snapshot()
			if result.Limit != eventLimit || len(result.Events) != 1 || result.PersistenceWarning != (limit != "") {
				t.Fatalf("legacy/bad limit lost history: %+v", result)
			}
		})
	}
}

func TestEventRetentionMaximumFitsStorageAndDiagnosticExport(t *testing.T) {
	dir := t.TempDir()
	j := newEventJournal(dir)
	if _, err := j.setRetention(maxEventLimit, 500, 0); err != nil {
		t.Fatal(err)
	}
	for range maxEventLimit {
		// Build a worst-case fixture once, rather than writing 10,000 files.
		j.entries = append(j.entries, storedEvent{ID: uuid.NewString(), At: time.Now().UTC(), Reason: "personal_disconnect_request", Outcome: "request_failed"})
	}
	if err := j.persist(j.entries, j.limit); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(j.path)
	if err != nil || info.Size() > eventFileLimit {
		t.Fatal("storage limit too small", err)
	}
	snapshot := newEventJournal(dir).snapshot()
	if snapshot.PersistenceWarning || snapshot.Limit != maxEventLimit || len(snapshot.Events) != maxEventLimit {
		t.Fatal("maximum history did not reload")
	}
	body, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil || len(body) > 16<<20 {
		t.Fatal("maximum history exceeds native export size", err)
	}
}

func TestEventRetentionAPIDoesNotTouchRoutingAndRejectsBadRequests(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A nil manager makes any accidental network/runtime access fail the test.
	srv := NewTestServer(store, nil)
	before := store.Get()
	request := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest("PUT", "/api/events/retention", strings.NewReader(body)))
		return w
	}
	for _, body := range []string{`{`, `{"limit":0}`, `{"limit":10001}`, `{"limit":1.5}`, `{"limit":"500"}`, `{"limit":10,"extra":true}`, `{"limit":10} {}`, strings.Repeat(" ", 1025)} {
		w := request(body)
		if w.Code != 400 {
			t.Fatalf("bad request: %d", w.Code)
		}
	}
	w := request(`{"limit":600,"expectedLimit":500,"confirmedRemove":0}`)
	if w.Code != 200 || srv.events.snapshot().Limit != 600 || !reflect.DeepEqual(before, store.Get()) || srv.configApply.state.Attempt != 0 {
		t.Fatal("retention touched routing or failed", w.Code)
	}
	w = request(`{"limit":300,"expectedLimit":500,"confirmedRemove":0}`)
	if w.Code != 409 || srv.events.snapshot().Limit != 600 {
		t.Fatal("stale limit overwritten", w.Code)
	}
	if err = store.Lock("test-password"); err != nil {
		t.Fatal(err)
	}
	locked, err := config.NewStore(store.Get().DataDir)
	if err != nil {
		t.Fatal(err)
	}
	srv = NewTestServer(locked, nil)
	if request(`{"limit":500,"expectedLimit":600,"confirmedRemove":0}`).Code != 423 {
		t.Fatal("locked journal setting accessible")
	}
}

func TestEventRetentionMinimumKeepsOnlyNewestEntry(t *testing.T) {
	j := newEventJournal(t.TempDir())
	if _, err := j.setRetention(1, eventLimit, 0); err != nil {
		t.Fatal(err)
	}
	j.append("rule_save", "completed")
	j.append("rule_delete", "completed")
	snapshot := j.snapshot()
	if snapshot.Limit != 1 || len(snapshot.Events) != 1 || snapshot.Events[0].Reason != "rule_delete" {
		t.Fatal("minimum retention ignored")
	}
}
