package geoip

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fixtureGZIP(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if _, err := z.Write([]byte("1.0.0.0,1.0.0.255,RU\n")); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDatabaseUpdateFallbackFailureReloadAndFreshness(t *testing.T) {
	m := NewManager(t.TempDir())
	calls := 0
	status := 200
	data := fixtureGZIP(t)
	m.client = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Scheme != "https" || req.URL.Host != "download.db-ip.com" {
			t.Fatal("unexpected destination")
		}
		code := status
		if calls == 1 {
			code = 404
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(data)), Header: make(http.Header)}, nil
	})}
	if m.Info().Ready {
		t.Fatal("empty database ready")
	}
	info, err := m.Update(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || !info.Ready {
		t.Fatal(info, calls)
	}
	if !NewManager(m.path[:len(m.path)-len("geoip-country.json")]).Info().Ready {
		t.Fatal("saved database not reloaded")
	}
	before, err := os.ReadFile(m.path)
	if err != nil {
		t.Fatal(err)
	}
	status = 500
	if _, err = m.Update(context.Background()); err == nil {
		t.Fatal("download failure hidden")
	}
	after, _ := os.ReadFile(m.path)
	if !bytes.Equal(before, after) || !m.Info().Ready {
		t.Fatal("failed download lost old database")
	}
	var saved envelope
	if err = json.Unmarshal(before, &saved); err != nil {
		t.Fatal(err)
	}
	saved.Info.Release = time.Now().AddDate(0, -5, 0).Format("2006-01")
	encoded, _ := json.Marshal(saved)
	if err = os.WriteFile(m.path, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	stale := NewManager(m.path[:len(m.path)-len("geoip-country.json")])
	if stale.Info().Ready || !stale.Info().Stale {
		t.Fatal("stale database accepted")
	}
	if stale.Resolve(context.Background(), "no-network.invalid").Complete {
		t.Fatal("stale database resolved geography")
	}
}
