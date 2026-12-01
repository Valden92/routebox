package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/subscription"
	"github.com/Valden92/routebox/internal/transfer"
)

const dataPassword = "test-backup-passphrase"

type dataFixture struct {
	server   *Server
	store    *config.Store
	runtime  *rollbackFixture
	incoming transfer.Payload
	file     string
}

func newDataFixture(t *testing.T) *dataFixture {
	t.Helper()
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtime := newRollbackFixture(t, true, true)
	if err = store.Update(func(st *config.Settings) {
		st.SingBoxConfigPath = runtime.path
		st.AutoDetectRouting = false
		st.Subscriptions = []config.Subscription{{ID: "old-sub", Name: "Old profile", URL: "https://old.provider.invalid/?token=old-secret", Source: "url", Enabled: true, SelectedNodeID: "old-node"}}
		st.PersonalVPN.ActiveSubscriptionID = "old-sub"
		st.PersonalVPN.Enabled = true
		st.DomainRules = []config.DomainRule{{ID: "old-rule", Pattern: "old.example.invalid", Path: config.RouteDirect, Source: "manual", Enabled: true}}
	}); err != nil {
		t.Fatal(err)
	}
	oldNode := subscription.Node{ID: "old-node", Name: "Old server", Protocol: "vless", Host: "old.example.invalid", Port: 443, RawURI: "vless://11111111-1111-4111-8111-111111111111@old.example.invalid:443?security=tls"}
	if err = subscription.SaveCache(store.Get().DataDir, "old-sub", []subscription.Node{oldNode}); err != nil {
		t.Fatal(err)
	}
	server := NewTestServer(store, nil, func(context.Context, string) (subscription.FetchResult, error) {
		t.Error("data transfer fetched a provider")
		return subscription.FetchResult{}, errors.New("forbidden network")
	})
	server.transfers.runtime = &dataTransferRuntime{running: func() bool { return runtime.alive }, apply: func(ctx context.Context, st config.Settings, commit func() error) (bool, error) {
		callbacks := runtime.runtime
		callbacks.commit = commit
		return server.configApply.apply(ctx, st, runtime.path, "data_import", prepareRollbackFixture, callbacks)
	}}
	source := config.DefaultSettings(t.TempDir())
	source.PersonalVPN.ActiveSubscriptionID = "incoming-sub"
	source.PersonalVPN.AutoConnect = true
	source.Subscriptions = []config.Subscription{{ID: "incoming-sub", Name: "Imported profile", URL: "https://new.provider.invalid/?token=new-secret", Source: "url", Enabled: true, SelectedNodeID: "incoming-node"}}
	source.DomainRules = []config.DomainRule{{ID: "incoming-rule", Pattern: "new.example.invalid", Path: config.RoutePersonal, Source: "manual", Enabled: true}}
	source.AppRules = []config.AppRule{{ID: "incoming-app", ProcessName: "Fixture App", Path: config.RouteWork, Enabled: true}}
	node := subscription.Node{ID: "incoming-node", Name: "Imported server", Protocol: "vless", Host: "new.example.invalid", Port: 443, RawURI: "vless://22222222-2222-4222-8222-222222222222@new.example.invalid:443?security=tls"}
	incoming, err := transfer.Build(source, map[string]subscription.Cache{"incoming-sub": {SubscriptionID: "incoming-sub", Nodes: []subscription.Node{node}}}, map[string]string{"vpn-router-autoselect-sites": "https://check.example.invalid/"}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	body, err := transfer.Encode(incoming)
	if err != nil {
		t.Fatal(err)
	}
	file, err := transfer.Seal(body, dataPassword)
	if err != nil {
		t.Fatal(err)
	}
	return &dataFixture{server: server, store: store, runtime: runtime, incoming: incoming, file: string(file)}
}

func dataRequest(t *testing.T, server *Server, method, path string, value any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	result := httptest.NewRecorder()
	server.Handler().ServeHTTP(result, httptest.NewRequest(method, path, bytes.NewReader(body)))
	return result
}

func dataPreviewToken(t *testing.T, f *dataFixture) string {
	t.Helper()
	result := dataRequest(t, f.server, "POST", "/api/data/preview", map[string]any{"file": f.file, "password": dataPassword})
	if result.Code != 200 {
		t.Fatalf("preview failed: %d %s", result.Code, result.Body.String())
	}
	for _, secret := range []string{"new-secret", "22222222-2222", "new.provider.invalid", "check.example.invalid"} {
		if strings.Contains(result.Body.String(), secret) {
			t.Fatal("preview leaked data", secret)
		}
	}
	var response struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &response); err != nil || response.Token == "" {
		t.Fatal("invalid preview", err)
	}
	return response.Token
}

func applyFixtureData(t *testing.T, f *dataFixture, token string) *httptest.ResponseRecorder {
	t.Helper()
	return dataRequest(t, f.server, "POST", "/api/data/import", map[string]any{"token": token, "password": dataPassword, "confirmReplace": true})
}

func TestDataExportAndPreviewDoNotChangeConfigOrRuntime(t *testing.T) {
	f := newDataFixture(t)
	before := f.store.Get()
	original, err := os.ReadFile(f.store.Path())
	if err != nil {
		t.Fatal(err)
	}
	result := dataRequest(t, f.server, "POST", "/api/data/export", map[string]any{"password": dataPassword})
	if result.Code != 200 {
		t.Fatal(result.Code, result.Body.String())
	}
	var response struct {
		File string `json:"file"`
	}
	if err = json.Unmarshal(result.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	plain, err := transfer.Open([]byte(response.File), dataPassword)
	if err != nil {
		t.Fatal(err)
	}
	exported, err := transfer.Decode(plain)
	if err != nil || exported.Subscriptions[0].Cache.Nodes[0].ID != "old-node" {
		t.Fatal("export incomplete", err)
	}
	_ = dataPreviewToken(t, f)
	after, err := os.ReadFile(f.store.Path())
	if err != nil || string(after) != string(original) || !reflect.DeepEqual(before, f.store.Get()) || len(f.runtime.events) != 0 {
		t.Fatal("read-only transfer changed data/runtime", err)
	}
	if _, err = os.Stat(filepath.Join(before.DataDir, "backups")); !os.IsNotExist(err) {
		t.Fatal("preview created backup or cache data", err)
	}
}

func TestDataImportCommitsImmediatelyAndKeepsTargetEncryption(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "encrypted"}[encrypted], func(t *testing.T) {
			f := newDataFixture(t)
			if encrypted {
				if lockErr := f.store.Lock("target-store-passphrase"); lockErr != nil {
					t.Fatal(lockErr)
				}
			}
			before := f.store.Get()
			token := dataPreviewToken(t, f)
			result := applyFixtureData(t, f, token)
			if result.Code != 200 {
				t.Fatal(result.Code, result.Body.String())
			}
			actual := f.store.Get()
			if actual.LastDataImport == nil || actual.LastDataImport.ID != token || actual.DomainRules[0].Pattern != "new.example.invalid" || len(actual.AppRules) != 1 || actual.Encrypted != encrypted || actual.SingBoxConfigPath != before.SingBoxConfigPath || actual.MainInterface != before.MainInterface || actual.SystemVPN != before.SystemVPN {
				t.Fatal("import lost data or target settings")
			}
			sub := actual.Subscriptions[0]
			if sub.ID == "incoming-sub" || actual.PersonalVPN.ActiveSubscriptionID != sub.ID {
				t.Fatal("source cache IDs reused")
			}
			cache, loadErr := subscription.LoadCache(before.DataDir, sub.ID)
			if loadErr != nil || cache.Nodes[0].ID != "incoming-node" {
				t.Fatal("node cache not installed", loadErr)
			}
			if !f.runtime.alive || f.runtime.starts != 1 || f.runtime.stops != 1 || f.server.events.snapshot().Limit != 1000 {
				t.Fatal("runtime/retention not committed")
			}
			assertRollbackFile(t, f.runtime.path, "new")
			backup := dataRequest(t, f.server, "GET", "/api/data/backups/"+actual.LastDataImport.BackupID, nil)
			if backup.Code != 200 {
				t.Fatal("backup unavailable", backup.Code)
			}
			var exported struct {
				File string `json:"file"`
			}
			if parseErr := json.Unmarshal(backup.Body.Bytes(), &exported); parseErr != nil {
				t.Fatal(parseErr)
			}
			plain, openErr := transfer.Open([]byte(exported.File), dataPassword)
			if openErr != nil {
				t.Fatal("rollback backup password wrong", openErr)
			}
			saved, decodeErr := transfer.Decode(plain)
			if decodeErr != nil || saved.DomainRules[0].Pattern != "old.example.invalid" || saved.Preferences.EventHistoryLimit != 500 {
				t.Fatal("old data not backed up", decodeErr)
			}
			again := applyFixtureData(t, f, token)
			if again.Code != 200 || f.runtime.starts != 1 {
				t.Fatal("retry duplicated the import")
			}
			reloaded, reloadErr := config.NewStore(before.DataDir)
			if reloadErr != nil {
				t.Fatal(reloadErr)
			}
			if encrypted {
				if unlockErr := reloaded.Unlock("target-store-passphrase"); unlockErr != nil {
					t.Fatal(unlockErr)
				}
			}
			if !reflect.DeepEqual(actual, reloaded.Get()) {
				t.Fatal("imported settings did not survive restart")
			}
		})
	}
}

func TestDataImportRestoresRuntimeAndDataAfterCommitFailure(t *testing.T) {
	f := newDataFixture(t)
	before := f.store.Get()
	original, err := os.ReadFile(f.store.Path())
	if err != nil {
		t.Fatal(err)
	}
	token := dataPreviewToken(t, f)
	f.server.events.path = filepath.Join(t.TempDir(), "missing", "events.json")
	result := applyFixtureData(t, f, token)
	if result.Code != 500 {
		t.Fatal("expected commit failure", result.Code)
	}
	after, err := os.ReadFile(f.store.Path())
	if err != nil || string(after) != string(original) || !reflect.DeepEqual(before, f.store.Get()) || !f.runtime.alive || f.runtime.starts != 2 || f.runtime.stops != 2 {
		t.Fatal("data/runtime rollback incomplete", err)
	}
	assertRollbackFile(t, f.runtime.path, "old")
	entries, err := os.ReadDir(filepath.Join(before.DataDir, "subscriptions"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "old-sub.json" {
		t.Fatal("failed import left staged caches", err)
	}
}

func TestDataImportRejectsStaleAndExpiredConfirmation(t *testing.T) {
	f := newDataFixture(t)
	token := dataPreviewToken(t, f)
	if err := f.store.Update(func(st *config.Settings) { st.DomainRules[0].Enabled = false }); err != nil {
		t.Fatal(err)
	}
	result := applyFixtureData(t, f, token)
	if result.Code != 409 || f.store.Get().DomainRules[0].Enabled || len(f.runtime.events) != 0 {
		t.Fatal("stale preview overwrote new changes")
	}
	token = dataPreviewToken(t, f)
	f.server.transfers.mu.Lock()
	entry := f.server.transfers.previews[token]
	entry.expires = time.Now().Add(-time.Second)
	f.server.transfers.previews[token] = entry
	f.server.transfers.mu.Unlock()
	if result = applyFixtureData(t, f, token); result.Code != 410 {
		t.Fatal("expired token accepted", result.Code)
	}
}

func TestDataImportIntoStoppedRouterDoesNotStartVPN(t *testing.T) {
	f := newDataFixture(t)
	f.runtime.alive = false
	token := dataPreviewToken(t, f)
	result := applyFixtureData(t, f, token)
	if result.Code != 200 || f.runtime.starts != 0 || f.runtime.stops != 0 || f.store.Get().LastDataImport == nil {
		t.Fatal("import started an inactive router", result.Code)
	}
}

func TestDataImportBusyWrongPasswordAndMissingConfirmationPreserveData(t *testing.T) {
	f := newDataFixture(t)
	before := f.store.Get()
	token := dataPreviewToken(t, f)
	bad := dataRequest(t, f.server, "POST", "/api/data/import", map[string]any{"token": token, "password": "wrong-passphrase", "confirmReplace": true})
	if bad.Code != 400 {
		t.Fatal("wrong password accepted", bad.Code)
	}
	missing := dataRequest(t, f.server, "POST", "/api/data/import", map[string]any{"token": token, "password": dataPassword})
	if missing.Code != 400 {
		t.Fatal("missing confirmation accepted", missing.Code)
	}
	f.server.dataMu.RLock()
	busy := applyFixtureData(t, f, token)
	f.server.dataMu.RUnlock()
	if busy.Code != 409 || !reflect.DeepEqual(before, f.store.Get()) || len(f.runtime.events) != 0 {
		t.Fatal("busy import changed data")
	}
	canceled := dataRequest(t, f.server, "DELETE", "/api/data/preview/"+token, nil)
	if canceled.Code != 200 || applyFixtureData(t, f, token).Code != 410 {
		t.Fatal("canceled preview still usable")
	}
}

func TestLockedDataEndpointsAndBackupPathTraversalAreRejected(t *testing.T) {
	f := newDataFixture(t)
	for _, id := range []string{"invalid", "..%2fsettings.json", "{00000000-0000-4000-8000-000000000000}"} {
		result := dataRequest(t, f.server, "GET", "/api/data/backups/"+id, nil)
		if result.Code == 200 {
			t.Fatal("unsafe backup ID accepted", id)
		}
	}
	if err := f.store.Lock("target-store-passphrase"); err != nil {
		t.Fatal(err)
	}
	locked, err := config.NewStore(f.store.Get().DataDir)
	if err != nil {
		t.Fatal(err)
	}
	server := NewTestServer(locked, nil)
	for _, path := range []string{"/api/data/state", "/api/data/backups", "/api/data/backups/00000000-0000-4000-8000-000000000000"} {
		if dataRequest(t, server, "GET", path, nil).Code != 423 {
			t.Fatal("locked backup/state accessible")
		}
	}
	if dataRequest(t, server, "POST", "/api/data/export", map[string]any{"password": dataPassword}).Code != 423 {
		t.Fatal("locked export accessible")
	}
}

func TestDataImportCoreFailureAndFailedRecoveryKeepOriginalSettings(t *testing.T) {
	for _, rollbackFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "recovered", true: "recovery failed"}[rollbackFails], func(t *testing.T) {
			f := newDataFixture(t)
			before := f.store.Get()
			token := dataPreviewToken(t, f)
			f.runtime.startErrors[1] = errors.New("fixture core refused incoming data")
			if rollbackFails {
				f.runtime.startErrors[2] = errors.New("fixture recovery failed")
			}
			result := applyFixtureData(t, f, token)
			if result.Code != 500 || !reflect.DeepEqual(before, f.store.Get()) {
				t.Fatal("core failure committed incoming settings")
			}
			if rollbackFails && !strings.Contains(result.Body.String(), "data_network_restore_failed") {
				t.Fatal("failed recovery reported as success")
			}
			if !rollbackFails && !f.runtime.alive {
				t.Fatal("old runtime not recovered")
			}
			assertRollbackFile(t, f.runtime.path, "old")
		})
	}
}

func TestDataBackupDownloadIsEncryptedAndRejectsSymlinks(t *testing.T) {
	f := newDataFixture(t)
	token := dataPreviewToken(t, f)
	if result := applyFixtureData(t, f, token); result.Code != 200 {
		t.Fatal(result.Code)
	}
	id := f.store.Get().LastDataImport.BackupID
	download := dataRequest(t, f.server, "GET", "/api/data/backups/"+id, nil)
	var response struct {
		File string `json:"file"`
	}
	if download.Code != 200 || json.Unmarshal(download.Body.Bytes(), &response) != nil {
		t.Fatal("backup download failed")
	}
	if _, err := transfer.Open([]byte(response.File), dataPassword); err != nil {
		t.Fatal("backup cannot be decrypted", err)
	}
	if strings.Contains(download.Body.String(), "old-secret") {
		t.Fatal("backup exposed plaintext")
	}
	list := dataRequest(t, f.server, "GET", "/api/data/backups", nil)
	if list.Code != 200 || !strings.Contains(list.Body.String(), id) {
		t.Fatal("backup not listed")
	}
	path, err := backupPath(f.store.Get().DataDir, id)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(f.store.Path(), path); err != nil {
		t.Fatal(err)
	}
	if dataRequest(t, f.server, "GET", "/api/data/backups/"+id, nil).Code != 404 {
		t.Fatal("symlink downloaded")
	}
	if strings.Contains(dataRequest(t, f.server, "GET", "/api/data/backups", nil).Body.String(), id) {
		t.Fatal("symlink listed")
	}
}

func TestDataStateWaitsForImportAndReadinessRemainsResponsive(t *testing.T) {
	f := newDataFixture(t)
	f.server.dataMu.Lock()
	started, done := make(chan struct{}), make(chan struct{})
	go func() {
		close(started)
		f.server.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/data/state", nil))
		close(done)
	}()
	<-started
	select {
	case <-done:
		f.server.dataMu.Unlock()
		t.Fatal("state raced with active replacement")
	case <-time.After(25 * time.Millisecond):
	}
	health := dataRequest(t, f.server, "GET", "/api/health", nil)
	f.server.dataMu.Unlock()
	if health.Code != 200 {
		t.Fatal("health blocked")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("state remained blocked")
	}
}
