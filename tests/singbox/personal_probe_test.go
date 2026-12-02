package singbox_test

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/singbox"
	"github.com/Valden92/routebox/internal/subscription"
)

func TestProbePortLeaseExcludesOccupantsAndReleasesItsPort(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	lease, err := singbox.LeasePersonalProbePort()
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if lease.Port == occupied.Addr().(*net.TCPAddr).Port || lease.Port < 1 {
		t.Fatal("lease reused occupied port")
	}
	address := fmt.Sprintf("127.0.0.1:%d", lease.Port)
	if listener, bindErr := net.Listen("tcp4", address); bindErr == nil {
		_ = listener.Close()
		t.Fatal("lease not held during preparation")
	}
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
	if err = lease.Close(); err != nil {
		t.Fatal("repeated release failed", err)
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		t.Fatal("released port cannot be reused", err)
	}
	_ = listener.Close()
}

func TestRouterProbeUsesChosenPortAndReadsPublishedAddress(t *testing.T) {
	dir := t.TempDir()
	st := config.DefaultSettings(dir)
	st.PersonalVPN.Enabled = true
	node := subscription.Node{Protocol: "vless", Host: "example.invalid", Port: 443, RawURI: "vless://11111111-1111-4111-8111-111111111111@example.invalid:443?security=tls"}
	path := filepath.Join(dir, "router.json")
	snapshot := singbox.RouterNetworkSnapshot{MainInterface: "fixture0", PersonalProbePort: 12345}
	if err := singbox.WriteRouterConfigWithSnapshot(path, &node, st, "tun100", snapshot, newTestClashController(t)); err != nil {
		t.Fatal(err)
	}
	address, err := singbox.ReadPersonalProbeURL(path)
	if err != nil || address.Port != 12345 || address.URL != "http://127.0.0.1:12345" {
		t.Fatal("client URL differs from core listener", address, err)
	}
}

func TestReadProbeAddressRejectsMissingRemoteAndMalformedEntries(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"legacy", `{"inbounds":[{"type":"mixed","tag":"personal-probe-in","listen":"127.0.0.1","listen_port":47894}]}`, true},
		{"empty", `{}`, false},
		{"invalid JSON", `{`, false},
		{"wildcard", `{"inbounds":[{"type":"mixed","tag":"personal-probe-in","listen":"0.0.0.0","listen_port":12345}]}`, false},
		{"invalid port", `{"inbounds":[{"type":"mixed","tag":"personal-probe-in","listen":"127.0.0.1","listen_port":0}]}`, false},
		{"wrong protocol", `{"inbounds":[{"type":"tun","tag":"personal-probe-in","listen":"127.0.0.1","listen_port":12345}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "router.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := singbox.ReadPersonalProbeURL(path)
			if (err == nil) != tc.valid {
				t.Fatal("invalid address acceptance", err)
			}
		})
	}
}

func TestProbeAddressRejectsDuplicateTags(t *testing.T) {
	inbound := map[string]any{"tag": "personal-probe-in", "type": "mixed", "listen": "127.0.0.1", "listen_port": 12345}
	body, err := json.Marshal(map[string]any{"inbounds": []any{inbound, inbound}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "router.json")
	if err = os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = singbox.ReadPersonalProbeURL(path); err == nil {
		t.Fatal("ambiguous probe address accepted")
	}
}
