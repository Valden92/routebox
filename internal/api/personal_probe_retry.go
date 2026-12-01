package api

import (
	"context"
	"errors"
	"strings"
)

// No listener can be handed to the external core atomically. If another process
// binds in the handoff window, retry with a new lease after successful rollback.
// Never retry unrelated failures or a failed recovery; never signal an occupant.
func retryPersonalProbeStart(ctx context.Context, apply func() (bool, error)) (bool, error) {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		changed, err := apply()
		if err == nil || attempt == 2 {
			return changed, err
		}
		var failure *routerApplyError
		if !errors.As(err, &failure) || failure.rollback == "failed" || !strings.Contains(err.Error(), "personal-probe-in") || !strings.Contains(err.Error(), "address already in use") {
			return changed, err
		}
	}
}
