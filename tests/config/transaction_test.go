package config_test

import (
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/Valden92/routebox/internal/config"
)

func TestTransactionCommitsAndRollsBackPlainOrEncryptedSettings(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "encrypted"}[encrypted], func(t *testing.T) {
			store, err := config.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err = store.SavePlain(); err != nil {
				t.Fatal(err)
			}
			if encrypted {
				if err = store.Lock("test-passphrase"); err != nil {
					t.Fatal(err)
				}
			}
			before := store.Get()
			path := store.Path()
			fileBefore, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			applyFailure := errors.New("fake runtime failure")
			err = store.Transaction(func(current config.Settings, commit func(config.Settings) error) error {
				current.MainInterface = "candidate-interface"
				if commitErr := commit(current); commitErr != nil {
					return commitErr
				}
				return applyFailure
			})
			if !errors.Is(err, applyFailure) || !reflect.DeepEqual(before, store.Get()) {
				t.Fatal("rollback did not restore settings", err)
			}
			body, err := os.ReadFile(path)
			if err != nil || string(body) != string(fileBefore) {
				t.Fatal("rollback did not restore exact original file", err)
			}
			err = store.Transaction(func(current config.Settings, commit func(config.Settings) error) error {
				current.AutoDetectRouting = !before.AutoDetectRouting
				current.DataDir = "/untrusted-source-directory"
				current.Encrypted = !encrypted
				return commit(current)
			})
			if err != nil || store.Get().AutoDetectRouting == before.AutoDetectRouting || store.Get().DataDir != before.DataDir || store.Get().Encrypted != encrypted {
				t.Fatal("commit lost invariants", err)
			}
			reloaded, err := config.NewStore(before.DataDir)
			if err != nil {
				t.Fatal(err)
			}
			if encrypted {
				if err = reloaded.Unlock("test-passphrase"); err != nil {
					t.Fatal(err)
				}
			}
			if !reflect.DeepEqual(reloaded.Get(), store.Get()) {
				t.Fatal("committed settings did not reload")
			}
		})
	}
}

func TestTransactionFailureBeforeCommitPreservesMissingFile(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("preflight failed")
	if err = store.Transaction(func(_ config.Settings, _ func(config.Settings) error) error { return failure }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err = os.Stat(store.Path()); !os.IsNotExist(err) {
		t.Fatal("preflight wrote a file", err)
	}
	err = store.Transaction(func(current config.Settings, commit func(config.Settings) error) error {
		if commitErr := commit(current); commitErr != nil {
			return commitErr
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err = os.Stat(store.Path()); !os.IsNotExist(err) {
		t.Fatal("rollback did not restore missing file", err)
	}
}

func TestTransactionCannotReadLockedSettings(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Lock("test-passphrase"); err != nil {
		t.Fatal(err)
	}
	locked, err := config.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	err = locked.Transaction(func(_ config.Settings, _ func(config.Settings) error) error { called = true; return nil })
	if !errors.Is(err, config.ErrLocked) || called {
		t.Fatal("locked transaction invoked callback", err)
	}
}

func TestImportedUIPreferencesAreIndependentSnapshots(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	preferences := map[string]string{"vpn-router-autoselect-sites": "https://example.invalid/"}
	if err = store.Update(func(st *config.Settings) {
		st.LastDataImport = &config.DataImportState{ID: "fixture-import", UIPreferences: preferences}
	}); err != nil {
		t.Fatal(err)
	}
	preferences["vpn-router-autoselect-sites"] = "outside"
	snapshot := store.Get()
	snapshot.LastDataImport.UIPreferences["vpn-router-autoselect-sites"] = "outside"
	snapshot.LastDataImport.ID = "changed"
	if actual := store.Get().LastDataImport; actual.ID != "fixture-import" || actual.UIPreferences["vpn-router-autoselect-sites"] != "https://example.invalid/" {
		t.Fatal("import marker shares mutable state")
	}
}

func TestTransactionReportsFileRestoreFailure(t *testing.T) {
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SavePlain(); err != nil {
		t.Fatal(err)
	}
	before, path := store.Get(), store.Path()
	err = store.Transaction(func(current config.Settings, commit func(config.Settings) error) error {
		current.AutoDetectRouting = !current.AutoDetectRouting
		if saveErr := commit(current); saveErr != nil {
			return saveErr
		}
		if removeErr := os.Remove(path); removeErr != nil {
			return removeErr
		}
		if mkdirErr := os.Mkdir(path, 0o700); mkdirErr != nil {
			return mkdirErr
		}
		return errors.New("fixture commit failed after saving")
	})
	if !errors.Is(err, config.ErrTransactionRollback) || !reflect.DeepEqual(before, store.Get()) {
		t.Fatal("restore failure not distinguished", err)
	}
}
