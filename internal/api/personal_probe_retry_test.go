package api

import (
	"context"
	"errors"
	"testing"
)

func TestProbePortHandoffRetriesOnlyRecoverableCollision(t *testing.T) {
	for _, tc := range []struct {
		name, rollback, cause string
		retries               int
	}{
		{"handoff collision", "file_restored", "personal-probe-in: bind: address already in use", 3},
		{"recovered router", "restored", "personal-probe-in: bind: address already in use", 3},
		{"failed recovery", "failed", "personal-probe-in: bind: address already in use", 1},
		{"other listener", "restored", "clash-api: bind: address already in use", 1},
		{"other startup failure", "restored", "personal-probe-in: permission denied", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			failure := &routerApplyError{cause: errors.New(tc.cause), rollback: tc.rollback}
			_, err := retryPersonalProbeStart(context.Background(), func() (bool, error) { calls++; return false, failure })
			if err != failure || calls != tc.retries {
				t.Fatal("wrong retry policy", calls, err)
			}
		})
	}
}
func TestProbePortRetryStopsAfterSuccessOrCancellation(t *testing.T) {
	calls := 0
	changed, err := retryPersonalProbeStart(context.Background(), func() (bool, error) {
		calls++
		if calls == 1 {
			return false, &routerApplyError{cause: errors.New("personal-probe-in: address already in use"), rollback: "restored"}
		}
		return true, nil
	})
	if err != nil || !changed || calls != 2 {
		t.Fatal("successful retry not returned", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls = 0
	_, err = retryPersonalProbeStart(ctx, func() (bool, error) {
		calls++
		cancel()
		return false, &routerApplyError{cause: errors.New("personal-probe-in: address already in use"), rollback: "restored"}
	})
	if err != context.Canceled || calls != 1 {
		t.Fatal("canceled apply retried", err)
	}
}
