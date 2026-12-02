package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Valden92/routebox/internal/singbox"
)

func newTestClashController(t *testing.T, clients ...*http.Client) *singbox.ClashController {
	t.Helper()
	var client *http.Client
	if len(clients) > 0 {
		client = clients[0]
	}
	c, err := singbox.NewClashController(singbox.ClashAPIAddr, client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestTrafficLearningUsesAuthenticatedController(t *testing.T) {
	client := &http.Client{Transport: connectionRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Path != "/connections" || len(r.Header.Get("Authorization")) != 71 {
			t.Fatal("traffic learning bypassed the authenticated reader")
		}
		body := `{"connections":[{"metadata":{"host":"Example.COM"}},{"metadata":{"host":"example.com"}},{"metadata":{"host":""}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	hosts, err := observedSingBoxHosts(context.Background(), newTestClashController(t, client))
	if err != nil || len(hosts) != 1 || hosts[0] != "example.com" {
		t.Fatalf("observed hosts changed: %v %v", hosts, err)
	}
}

func TestControllerAuthorizationFailureRestoresPreviousRouter(t *testing.T) {
	f := newRollbackFixture(t, true, true)
	calls := 0
	client := &http.Client{Transport: connectionRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if len(r.Header.Get("Authorization")) != 71 {
			t.Fatal("readiness retried without its credential")
		}
		body, err := os.ReadFile(f.path)
		if err != nil {
			t.Fatal(err)
		}
		status := http.StatusUnauthorized
		if string(body) == "old" {
			status = http.StatusOK
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	controller := newTestClashController(t, client)
	f.runtime.ready = func(ctx context.Context) error { return singbox.WaitClashAPI(ctx, controller) }
	err := applyRouterConfig(context.Background(), f.path, prepareRollbackFixture, f.runtime)
	var failure *routerApplyError
	if !errors.Is(err, singbox.ErrClashAuthorization) || !errors.As(err, &failure) || failure.rollback != "restored" || !f.alive {
		t.Fatalf("authorization failure did not restore the old router: %v", err)
	}
	assertRollbackFile(t, f.path, "old")
	if calls != 2 || f.starts != 2 || f.stops != 2 {
		t.Fatalf("unexpected retry/recovery: requests=%d starts=%d stops=%d", calls, f.starts, f.stops)
	}
}

func TestMainClashControllerIsStableAcrossConcurrentReaders(t *testing.T) {
	var s Server
	const readers = 32
	results := make(chan *singbox.ClashController, readers)
	var group sync.WaitGroup
	for range readers {
		group.Add(1)
		go func() {
			defer group.Done()
			c, err := s.clashController()
			if err != nil {
				t.Error(err)
			}
			results <- c
		}()
	}
	group.Wait()
	close(results)
	first := <-results
	if first == nil {
		t.Fatal("missing controller")
	}
	defer first.Close()
	for c := range results {
		if c != first {
			t.Fatal("a reader rotated the session controller")
		}
	}
}
