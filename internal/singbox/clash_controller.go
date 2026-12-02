package singbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// ErrClashAuthorization is terminal: never retry a controller without its secret.
var ErrClashAuthorization = errors.New("управляющий API ядра отказал в авторизации")

// ClashController binds one controller's private config to its authenticated client.
// Reuse it for every candidate in a daemon session; probe jobs own separate instances.
// Fields stay private so settings/diagnostic JSON cannot accidentally expose the secret.
type ClashController struct {
	address string
	secret  string
	client  *http.Client
}

// NewClashController accepts only literal loopback addresses. A supplied client is
// copied for test transports; redirects and request duration remain constrained.
func NewClashController(address string, client *http.Client) (*ClashController, error) {
	return newClashController(address, client, rand.Reader)
}

func newClashController(address string, client *http.Client, entropy io.Reader) (*ClashController, error) {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || !endpoint.Addr().IsLoopback() || endpoint.Port() == 0 {
		return nil, errors.New("управляющий API требует loopback-адрес и ненулевой порт")
	}
	var key [32]byte
	if _, err := io.ReadFull(entropy, key[:]); err != nil {
		return nil, fmt.Errorf("создание секрета управляющего API: %w", err)
	}
	var local http.Client
	if client != nil {
		local = *client
	} else {
		local.Transport = &http.Transport{Proxy: nil, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 5 * time.Second}
	}
	if local.Timeout <= 0 || local.Timeout > 5*time.Second {
		local.Timeout = 5 * time.Second
	}
	local.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return &ClashController{address: endpoint.String(), secret: hex.EncodeToString(key[:]), client: &local}, nil
}

func (c *ClashController) config() (map[string]any, error) {
	if c == nil || c.secret == "" || c.client == nil {
		return nil, errors.New("учётные данные управляющего API недоступны")
	}
	return map[string]any{
		"external_controller": c.address,
		"secret":              c.secret,
		// No browser talks to this API. An empty list means wildcard in sing-box;
		// explicitly allow only a reserved, non-resolving origin instead.
		"access_control_allow_origin":          []string{"http://routebox-controller.invalid"},
		"access_control_allow_private_network": false,
	}, nil
}

func (c *ClashController) request(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	if _, err := c.config(); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "http", Host: c.address, Path: path}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		_ = resp.Body.Close()
		return nil, ErrClashAuthorization
	}
	return resp, nil
}

// Connections is read-only and bounded even when the controller is not ours.
func (c *ClashController) Connections(ctx context.Context) ([]byte, error) {
	resp, err := c.request(ctx, http.MethodGet, "/connections", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("метаданные соединений: HTTP %d", resp.StatusCode)
	}
	const limit = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > limit {
		return nil, errors.New("снимок соединений ядра превышает лимит")
	}
	return body, nil
}

// WaitClashAPI authenticates readiness as well as checking the response status.
func WaitClashAPI(ctx context.Context, controller *ClashController) error {
	var last error
	for {
		resp, err := controller.request(ctx, http.MethodGet, "/version", nil)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			last = fmt.Errorf("clash API HTTP %d", resp.StatusCode)
		} else {
			if errors.Is(err, ErrClashAuthorization) || controller == nil || controller.secret == "" {
				return err
			}
			last = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("clash API не ответил: %w (%v)", ctx.Err(), last)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// ClashSelectProxy changes only the selector on the supplied probe controller.
func ClashSelectProxy(ctx context.Context, controller *ClashController, selector, name string) error {
	// Selectors are internal tags, never arbitrary paths/query strings.
	if selector == "" || strings.ContainsAny(selector, "/?#") {
		return errors.New("некорректный selector управляющего API")
	}
	body, err := json.Marshal(map[string]string{"name": name})
	if err != nil {
		return err
	}
	resp, err := controller.request(ctx, http.MethodPut, "/proxies/"+selector, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Never echo an untrusted response: it could reflect an Authorization header.
		return fmt.Errorf("clash API HTTP %d", resp.StatusCode)
	}
	return nil
}

// Close releases idle connections; it never stops the core or changes networking.
func (c *ClashController) Close() {
	if c != nil && c.client != nil {
		c.client.CloseIdleConnections()
	}
}
