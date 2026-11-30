package api

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
)

func TestRouterDataCommitRunsOnlyAfterReadinessAndFailureRestoresRuntime(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "commit failure"}[failed], func(t *testing.T) {
			f := newRollbackFixture(t, true, true)
			failure := errors.New("fake data commit failure")
			f.runtime.commit = func() error {
				if !f.alive || f.checks != 1 || f.starts != 1 {
					t.Fatal("data committed before new router was ready")
				}
				f.events = append(f.events, "commit")
				if failed {
					return failure
				}
				return nil
			}
			err := applyRouterConfig(context.Background(), f.path, prepareRollbackFixture, f.runtime)
			if failed {
				var outcome *routerApplyError
				if !errors.Is(err, failure) || !errors.As(err, &outcome) || outcome.rollback != "restored" || !f.alive {
					t.Fatal("commit failure did not recover old runtime", err)
				}
				assertRollbackFile(t, f.path, "old")
				if !reflect.DeepEqual(f.events, []string{"stop", "start:new", "ready", "commit", "stop", "start:old", "ready"}) {
					t.Fatalf("unexpected sequence: %v", f.events)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				assertRollbackFile(t, f.path, "new")
			}
		})
	}
}

func TestRouterDataCommitDoesNotRunOnFailedPreparationOrStartup(t *testing.T) {
	for _, phase := range []string{"prepare", "start", "readiness"} {
		t.Run(phase, func(t *testing.T) {
			f := newRollbackFixture(t, true, true)
			called := false
			f.runtime.commit = func() error { called = true; return nil }
			failure := errors.New("fake precommit failure")
			prepare := prepareRollbackFixture
			switch phase {
			case "prepare":
				prepare = func(string) error { return failure }
			case "start":
				f.startErrors[1] = failure
			case "readiness":
				f.readyErrors[1] = failure
			}
			if err := applyRouterConfig(context.Background(), f.path, prepare, f.runtime); err == nil || called {
				t.Fatal("commit ran on failed candidate", err)
			}
			assertRollbackFile(t, f.path, "old")
		})
	}
}

func TestUnchangedRouterStillCommitsDataWithoutRestart(t *testing.T) {
	f, tracker, st := applyStateFixture(t)
	f.runtime.running = func() bool { return true }
	called := false
	f.runtime.commit = func() error { called = true; return nil }
	before, err := os.Stat(f.path)
	if err != nil {
		t.Fatal(err)
	}
	reapplied, err := tracker.apply(context.Background(), st, f.path, "rules_changed", prepareRollbackFixture, f.runtime)
	if err != nil || reapplied || !called || f.stops != 0 || f.starts != 1 {
		t.Fatal("unchanged config skipped data commit or restarted", err)
	}
	after, err := os.Stat(f.path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("unchanged config file replaced", err)
	}
}
