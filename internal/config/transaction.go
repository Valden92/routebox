package config

import (
	"errors"
	"os"
)

// ErrTransactionRollback means the callback failed after a commit and the old
// settings file could not be restored. Callers must report recovery failure.
var ErrTransactionRollback = errors.New("восстановление файла настроек не удалось")

// Transaction serializes an import with other reads/writes. The callback MUST
// use its supplied snapshot, not call Store methods (which take the same mutex).
// commit preserves this store's data directory and encryption mode. A callback
// failure after commit restores both the original memory and original file.
func (s *Store) Transaction(fn func(Settings, func(Settings) error) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.encrypted && len(s.key) == 0 {
		return ErrLocked
	}
	before := cloneSettings(s.settings)
	path := s.storagePathLocked()
	body, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	committed := false
	commit := func(candidate Settings) error {
		candidate.DataDir = before.DataDir
		candidate.Encrypted = s.encrypted
		next := cloneSettings(candidate)
		if saveErr := s.saveLocked(next); saveErr != nil {
			return saveErr
		}
		s.settings = next
		committed = true
		return nil
	}
	err = fn(cloneSettings(before), commit)
	if err == nil || !committed {
		return err
	}
	s.settings = before
	var restoreErr error
	if existed {
		restoreErr = writeAtomic(path, body)
	} else {
		restoreErr = os.Remove(path)
		if os.IsNotExist(restoreErr) {
			restoreErr = nil
		}
	}
	if restoreErr != nil {
		return errors.Join(ErrTransactionRollback, err, restoreErr)
	}
	return err
}
