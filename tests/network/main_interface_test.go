package network_test

import (
	"testing"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/network"
)

func TestMainInterfaceSelectionDoesNotAssumeMachineNamesOrSelectVPN(t *testing.T) {
	links := []byte(`[
	 {"ifname":"enp9s0","link_type":"ether","flags":["UP"]},
	 {"ifname":"wifi-other","link_type":"ether","flags":["UP"]},
	 {"ifname":"tun0","link_type":"none","flags":["UP","POINTOPOINT"]},
	 {"ifname":"tapvpn","link_type":"ether","flags":["UP"],"linkinfo":{"info_kind":"tun"}},
	 {"ifname":"wg0","link_type":"none","flags":["UP"],"linkinfo":{"info_kind":"wireguard"}},
	 {"ifname":"lo","link_type":"loopback","flags":["UP","LOOPBACK"]},
	 {"ifname":"down","link_type":"ether","flags":[]}
	]`)
	for _, tc := range []struct{ name, routes, want string }{
		{"ethernet", `[{"dst":"default","dev":"enp9s0"}]`, "enp9s0"},
		{"metric", `[{"dst":"default","dev":"enp9s0","metric":600},{"dst":"default","dev":"wifi-other","metric":100}]`, "wifi-other"},
		{"VPN defaults excluded", `[{"dst":"default","dev":"tun0"},{"dst":"default","dev":"tapvpn"},{"dst":"default","dev":"wg0"},{"dst":"default","dev":"enp9s0","metric":600}]`, "enp9s0"},
		{"IPv6", `[{"dst":"::/0","dev":"wifi-other"}]`, "wifi-other"},
		{"no direct uplink", `[{"dst":"default","dev":"tun0"},{"dst":"default","dev":"down"},{"dst":"default","dev":"lo"}]`, ""},
		{"no routes", `[]`, ""},
		{"route link down", `[{"dst":"default","dev":"enp9s0","flags":["linkdown"]},{"dst":"default","dev":"wifi-other","metric":900}]`, "wifi-other"},
		{"invalid", `not JSON`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := network.MainInterfaceFromRoutes([]byte(tc.routes), links); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	if config.DefaultSettings(t.TempDir()).MainInterface != "" {
		t.Fatal("new settings assume a machine-specific interface")
	}
}

func TestMainInterfaceExplicitOverride(t *testing.T) {
	t.Setenv("VPN_ROUTER_MAIN_IFACE", "configured-uplink")
	if network.DefaultMainIface() != "configured-uplink" {
		t.Fatal("explicit interface ignored")
	}
}
