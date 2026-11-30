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
				if r.Method != "GET" || r.URL.String() != "http://127.0.0.1:47893/connections" {
					t.Fatalf("unsafe request %s %s", r.Method, r.URL)
				}
				if _, ok := r.Context().Deadline(); !ok {
					t.Fatal("missing deadline")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			})}
			data, err := observedConnectionDomains(context.Background(), client)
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
	if _, err := observedConnectionDomains(ctx, client); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
}
