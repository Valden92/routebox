package singbox_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/singbox"
	"github.com/Valden92/routebox/internal/subscription"
)

func newTestClashController(t *testing.T) *singbox.ClashController {
	t.Helper()
	c, err := singbox.NewClashController(singbox.ClashAPIAddr, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

type controllerRoundTrip func(*http.Request) (*http.Response, error)

func (f controllerRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func generatedController(t *testing.T, c *singbox.ClashController, probe bool) (map[string]any, []byte) {
	t.Helper()
	st := config.DefaultSettings(t.TempDir())
	path := filepath.Join(st.DataDir, "config.json")
	var err error
	if probe {
		err = singbox.WriteProbeConfig(path, []subscription.Node{{RawURI: "hy2://fixture@gateway.example:443"}}, st, c)
	} else {
		err = singbox.WriteRouterConfigWithSnapshot(path, nil, st, "tun100", singbox.RouterNetworkSnapshot{MainInterface: "fixture-main"}, c)
	}
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if decodeErr := json.Unmarshal(body, &cfg); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("controller config is not private")
	}
	return cfg["experimental"].(map[string]any)["clash_api"].(map[string]any), body
}

func TestControllerCredentialsAreStablePrivateAndIndependent(t *testing.T) {
	main := newTestClashController(t)
	probe, err := singbox.NewClashController(singbox.ProbeClashAPIAddr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	first, original := generatedController(t, main, false)
	second, _ := generatedController(t, main, false)
	other, _ := generatedController(t, probe, true)
	secret := first["secret"].(string)
	decoded, err := hex.DecodeString(secret)
	if err != nil || len(decoded) != 32 || secret != second["secret"] || secret == other["secret"] {
		t.Fatal("session credential changed, is weak, or was shared with probe")
	}
	if first["external_controller"] != singbox.ClashAPIAddr || other["external_controller"] != singbox.ProbeClashAPIAddr {
		t.Fatal("main/probe controller addresses were mixed")
	}
	for _, cfg := range []map[string]any{first, other} {
		origins := cfg["access_control_allow_origin"].([]any)
		if len(origins) != 1 || origins[0] != "http://routebox-controller.invalid" || cfg["access_control_allow_private_network"] != false {
			t.Fatal("browser access fell back to the wildcard default")
		}
	}
	st := config.DefaultSettings(t.TempDir())
	st.DomainRules = []config.DomainRule{{Pattern: "example.test", Path: config.RouteDirect, Enabled: true}}
	path := filepath.Join(st.DataDir, "live.json")
	if writeErr := singbox.WriteLiveRouterConfig(path, nil, st, "tun100", singbox.RouterNetworkSnapshot{}, st.DataDir, main); writeErr != nil {
		t.Fatal(writeErr)
	}
	body, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(body), secret) || !strings.Contains(string(original), secret) {
		t.Fatal("live-rule config lost the controller credential")
	}
	public, err := json.Marshal(struct{ Controller any }{main})
	if err != nil || strings.Contains(string(public), secret) {
		t.Fatal("diagnostic JSON exposed the secret")
	}
}

func TestControllerAuthenticatesEveryInternalOperation(t *testing.T) {
	for _, probe := range []bool{false, true} {
		t.Run(map[bool]string{false: "main", true: "probe"}[probe], func(t *testing.T) {
			var expected string
			var paths []string
			address := singbox.ClashAPIAddr
			if probe {
				address = singbox.ProbeClashAPIAddr
			}
			client := &http.Client{Transport: controllerRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != address || r.Header.Get("Authorization") != expected || r.URL.RawQuery != "" {
					t.Fatal("missing authentication or secret in query")
				}
				if _, ok := r.Context().Deadline(); !ok {
					t.Fatal("controller request has no deadline")
				}
				paths = append(paths, r.Method+" "+r.URL.Path)
				body := `{"connections":[]}`
				if r.Method == http.MethodPut {
					var selected map[string]string
					if err := json.NewDecoder(r.Body).Decode(&selected); err != nil || selected["name"] != "probe-3" {
						t.Fatal("selector request changed")
					}
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})}
			c, err := singbox.NewClashController(address, client)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			cfg, _ := generatedController(t, c, probe)
			expected = "Bearer " + cfg["secret"].(string)
			if err := singbox.WaitClashAPI(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Connections(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := singbox.ClashSelectProxy(context.Background(), c, "proxy", "probe-3"); err != nil {
				t.Fatal(err)
			}
			if strings.Join(paths, ",") != "GET /version,GET /connections,PUT /proxies/proxy" {
				t.Fatal("an operation skipped the authenticated client")
			}
		})
	}
}

func TestControllerFailsClosedOnAuthorizationAndRedirects(t *testing.T) {
	for _, status := range []int{401, 403, 302, 307} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: controllerRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != singbox.ClashAPIAddr || r.Header.Get("Authorization") == "" {
					t.Fatal("request was redirected or retried anonymously")
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Location": {"http://127.0.0.1:9/stolen"}}, Body: io.NopCloser(strings.NewReader(r.Header.Get("Authorization")))}, nil
			})}
			c, err := singbox.NewClashController(singbox.ClashAPIAddr, client)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			cfg, _ := generatedController(t, c, false)
			operations := []func(context.Context) error{
				func(ctx context.Context) error { return singbox.WaitClashAPI(ctx, c) },
				func(ctx context.Context) error { _, err := c.Connections(ctx); return err },
				func(ctx context.Context) error { return singbox.ClashSelectProxy(ctx, c, "proxy", "probe-1") },
			}
			for _, operation := range operations {
				calls = 0
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
				err := operation(ctx)
				cancel()
				if err == nil || calls != 1 || strings.Contains(err.Error(), cfg["secret"].(string)) {
					t.Fatalf("unsafe failure: calls=%d err=%v", calls, err)
				}
				if (status == 401 || status == 403) && !errors.Is(err, singbox.ErrClashAuthorization) {
					t.Fatal("authorization failure was not terminal")
				}
			}
			if client.CheckRedirect != nil {
				t.Fatal("caller client was mutated")
			}
		})
	}
}

func TestControllerRejectsMissingCredentialsAndNonLoopback(t *testing.T) {
	for _, address := range []string{"", "localhost:47893", "0.0.0.0:47893", "192.0.2.1:47893", "127.0.0.1:0", "127.0.0.1:47893/path"} {
		if c, err := singbox.NewClashController(address, nil); err == nil || c != nil {
			t.Fatalf("accepted controller endpoint %q", address)
		}
	}
	for _, c := range []*singbox.ClashController{nil, {}} {
		st := config.DefaultSettings(t.TempDir())
		path := filepath.Join(st.DataDir, "untouched.json")
		for _, probe := range []bool{false, true} {
			var err error
			if probe {
				err = singbox.WriteProbeConfig(path, nil, st, c)
			} else {
				err = singbox.WriteRouterConfigWithSnapshot(path, nil, st, "tun100", singbox.RouterNetworkSnapshot{}, c)
			}
			if err == nil {
				t.Fatal("missing credential generated an anonymous controller")
			}
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("failed preparation wrote a config")
		}
		if err := singbox.WaitClashAPI(context.Background(), c); err == nil {
			t.Fatal("missing controller accepted as ready")
		}
	}
}
