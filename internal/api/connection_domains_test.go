package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type connectionRoundTrip func(*http.Request) (*http.Response, error)

func (f connectionRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestObservedConnectionDomainsIsReadOnlyAndBounded(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		wantErr    bool
	}{
		{"valid", `{"connections":[{"metadata":{"network":"tcp","sourceIP":"192.0.2.1","sourcePort":"50000","destinationIP":"203.0.113.1","destinationPort":"443","host":"example.com"}}]}`, 200, false},
		{"empty", `{"connections":[]}`, 200, false},
		{"bad JSON", `{`, 200, true},
		{"error", ``, 503, true},
		{"too large", strings.Repeat(" ", (4<<20)+1), 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: connectionRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || len(r.Header.Get("Authorization")) != 71 {
					t.Fatal("connection metadata request is anonymous")
				}
				if r.Method != "GET" || r.URL.String() != "http://127.0.0.1:47893/connections" {
					t.Fatalf("unsafe request %s %s", r.Method, r.URL)
				}
				if _, ok := r.Context().Deadline(); !ok {
					t.Fatal("missing deadline")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			})}
			data, err := observedConnectionDomains(context.Background(), newTestClashController(t, client))
			if (err != nil) != tc.wantErr || calls != 1 {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
			if tc.name == "valid" && (len(data) != 1 || data[0].Host != "example.com") {
				t.Fatal("metadata lost")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &http.Client{Transport: connectionRoundTrip(func(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() })}
	if _, err := observedConnectionDomains(ctx, newTestClashController(t, client)); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
}

func TestObservedConnectionCounterFields(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		want         bool
	}{
		{"zero is available", `,"id":"a","upload":0,"download":0`, true},
		{"positive", `,"id":"a","upload":1024,"download":4096`, true},
		{"old core omits counters", `,"id":"a"`, false},
		{"partial counters", `,"id":"a","upload":0`, false},
		{"null counters", `,"id":"a","upload":null,"download":0`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: connectionRoundTrip(func(*http.Request) (*http.Response, error) {
				body := `{"connections":[{"metadata":{"host":"example.com"}` + tc.fields + `}]}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			result, err := observedConnectionDomains(context.Background(), newTestClashController(t, client))
			if err != nil || len(result) != 1 {
				t.Fatalf("read: %v", err)
			}
			if (result[0].Traffic != nil) != tc.want {
				t.Fatal("missing counters treated as zero")
			}
			if tc.want && (result[0].Traffic.ID != "a" || result[0].Traffic.SampledAt <= 0) {
				t.Fatal("missing session or timestamp")
			}
		})
	}
}
