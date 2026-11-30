package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/Valden92/routebox/internal/config"
)

func TestEventJournalBoundsHistoryAndPersistsPrivately(t *testing.T) {
	dir := t.TempDir()
	j := newEventJournal(dir)
	for range eventLimit + 3 {
		j.append("rule_save", "completed")
	}
	snapshot := j.snapshot()
	if len(snapshot.Events) != eventLimit || snapshot.PersistenceWarning {
		t.Fatalf("snapshot: %d / %v", len(snapshot.Events), snapshot.PersistenceWarning)
	}
	info, err := os.Stat(filepath.Join(dir, "events.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions: %v / %v", info, err)
	}
	if reloaded := newEventJournal(dir).snapshot(); !reflect.DeepEqual(snapshot, reloaded) {
		t.Fatal("history changed after reopening")
	}
	snapshot.Events[0].Title = "changed outside lock"
	if j.snapshot().Events[0].Title == snapshot.Events[0].Title {
		t.Fatal("snapshot shares storage")
	}
}

func TestEventJournalDoesNotLeakUntrustedDiagnostics(t *testing.T) {
	dir := t.TempDir()
	j := newEventJournal(dir)
	j.append("rules_changed", "rules_failed")
	j.append("secret-user:password@private.invalid", "completed")
	j.append("rule_save", "Bearer-secret")
	saved := j.entries[0]
	body, err := json.Marshal(map[string]any{"version": 1, "events": []map[string]any{{"id": saved.ID, "at": saved.At, "reason": saved.Reason, "outcome": saved.Outcome, "title": "Bearer-secret", "detail": "https://user:password@private.invalid/?token=secret"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "events.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	j = newEventJournal(dir)
	encoded, err := json.Marshal(j.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"Bearer", "password", "private.invalid", "token="} {
		if strings.Contains(string(encoded), secret) {
			t.Fatal("untrusted diagnostic leaked", secret)
		}
	}
	if len(j.snapshot().Events) != 1 || j.snapshot().Events[0].Level != "error" {
		t.Fatal("lost safe event")
	}
}

func TestEventJournalLoadAndWriteFailuresStayObservable(t *testing.T) {
	for _, body := range []string{"{", `{"version":2,"events":[]}`, strings.Repeat("x", eventFileLimit+1)} {
		t.Run(body[:1], func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "events.json"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			snapshot := newEventJournal(dir).snapshot()
			if !snapshot.PersistenceWarning || len(snapshot.Events) != 0 {
				t.Fatal("bad file accepted")
			}
		})
	}
	j := newEventJournal(filepath.Join(t.TempDir(), "missing"))
	j.append("rules_changed", "rules_published")
	if !j.snapshot().PersistenceWarning || len(j.snapshot().Events) != 1 {
		t.Fatal("write failure lost in-memory events")
	}
}

func TestEventJournalConcurrentReadsAndWrites(t *testing.T) {
	j := newEventJournal("")
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 40 {
				j.append("startup", "applied")
				_ = j.snapshot()
			}
		}()
	}
	wg.Wait()
	if len(j.snapshot().Events) != 480 {
		t.Fatal("lost events")
	}
}

func TestConfigurationEventsCoverNoopRejectionAndRollback(t *testing.T) {
	for _, tc := range []struct{ rollback, outcome string }{{"", "rejected"}, {"restored", "rolled_back"}, {"preserved", "rejected"}, {"file_restored", "failed"}, {"failed", "rollback_failed"}} {
		t.Run(tc.outcome+tc.rollback, func(t *testing.T) {
			j := newEventJournal("")
			tracker := configApplyTracker{events: j}
			err := errors.New("secret-core-password")
			if tc.rollback != "" {
				err = &routerApplyError{cause: err, rollback: tc.rollback, restoredVersion: "old"}
			}
			tracker.finish(err, [32]byte{})
			tracker.recordApplyEvent("subscription_changed")
			events := j.snapshot().Events
			if len(events) != 1 || events[0].Outcome != tc.outcome || events[0].Level != "error" || strings.Contains(events[0].Detail, "secret") {
				t.Fatalf("events: %+v", events)
			}
		})
	}
	f, tracker, st := applyStateFixture(t)
	tracker.events = newEventJournal("")
	f.runtime.running = func() bool { return true }
	if _, err := tracker.apply(context.Background(), st, f.path, "rules_changed", prepareRollbackFixture, f.runtime); err != nil {
		t.Fatal(err)
	}
	if event := tracker.events.snapshot().Events[0]; event.Outcome != "unchanged" {
		t.Fatalf("noop: %+v", event)
	}
	for _, tc := range []struct {
		changed bool
		err     error
		outcome string
	}{{true, nil, "rules_published"}, {false, nil, "rules_unchanged"}, {false, errors.New("private-key"), "rules_failed"}} {
		tracker.recordRulePublication("background_learning", "version", tc.changed, tc.err)
		if event := tracker.events.snapshot().Events[0]; event.Outcome != tc.outcome {
			t.Fatalf("publication: %+v", event)
		}
	}
}

func TestEventsAPIRecordsActionsButNotReadsOrBodies(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := NewTestServer(store, nil)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	initial := len(srv.events.snapshot().Events)
	for range 2 {
		if code := call("GET", "/api/events", "").Code; code != 200 {
			t.Fatal(code)
		}
	}
	export := call("GET", "/api/events/export", "")
	if export.Code != 200 || !strings.Contains(export.Header().Get("Content-Disposition"), "router-box-events.json") || len(srv.events.snapshot().Events) != initial {
		t.Fatal("read changed history")
	}
	bad := call("POST", "/api/rules/", `{"pattern":"secret-password",`)
	if bad.Code < 400 {
		t.Fatal("expected bad rule", bad.Code)
	}
	events := srv.events.snapshot().Events
	if events[0].Reason != "rule_save" || events[0].Outcome != "request_failed" {
		t.Fatalf("request: %+v", events)
	}
	if strings.Contains(call("GET", "/api/events/export", "").Body.String(), "secret-password") {
		t.Fatal("request body leaked")
	}
	if err = store.Lock("test-password"); err != nil {
		t.Fatal(err)
	}
	lockedStore, loadErr := config.NewStore(store.Get().DataDir)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	srv = NewTestServer(lockedStore, nil)
	for _, path := range []string{"/api/events", "/api/events/export"} {
		if call("GET", path, "").Code != http.StatusLocked {
			t.Fatal("locked history accessible")
		}
	}
}

func TestEventRequestClassification(t *testing.T) {
	for _, tc := range []struct{ method, route, reason string }{
		{"POST", "/api/rules/", "rule_save"}, {"PUT", "/api/rules/{id}", "rule_update"}, {"DELETE", "/api/rules/{id}", "rule_delete"},
		{"POST", "/api/subscriptions/{id}/select", "server_select"}, {"POST", "/api/subscriptions/{id}/activate", "subscription_activate"},
		{"GET", "/api/events", ""}, {"GET", "/api/status", ""}, {"POST", "/api/probe/site", ""}, {"POST", "/api/subscriptions/{id}/ping", ""}, {"GET", "/api/subscriptions/{id}/auto-select/{jobId}", ""},
	} {
		if got := eventRequestReason(tc.method, tc.route); got != tc.reason {
			t.Errorf("%s %s: %q", tc.method, tc.route, got)
		}
	}
}

func TestLoadedJournalRejectsInvalidAndDuplicateIDs(t *testing.T) {
	dir := t.TempDir()
	j := newEventJournal(dir)
	j.append("startup", "applied")
	first := j.entries[0]
	duplicate := first
	invalid := first
	invalid.ID = "arbitrary-private-token"
	unknown := first
	unknown.ID = uuid.NewString()
	unknown.Reason = "secret"
	body, _ := json.Marshal(map[string]any{"version": 1, "events": []storedEvent{first, duplicate, invalid, unknown}})
	if err := os.WriteFile(j.path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot := newEventJournal(dir).snapshot()
	if !snapshot.PersistenceWarning || len(snapshot.Events) != 1 {
		t.Fatalf("invalid file accepted: %+v", snapshot)
	}
}

func TestEventJournalDoesNotReadSymlinksOrDirectories(t *testing.T) {
	for _, kind := range []string{"directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "events.json")
			if kind == "directory" {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Symlink(filepath.Join(dir, "private-file"), path); err != nil {
					t.Fatal(err)
				}
			}
			snapshot := newEventJournal(dir).snapshot()
			if !snapshot.PersistenceWarning || len(snapshot.Events) != 0 {
				t.Fatal("nonregular history accepted")
			}
		})
	}
}
