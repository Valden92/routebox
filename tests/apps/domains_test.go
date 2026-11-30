package apps_test

import (
	"testing"

	"github.com/Valden92/routebox/internal/apps"
)

func TestObservedDomainsRequireTheEntireSocketTuple(t *testing.T) {
	socket := apps.Socket{Protocol: "tcp", State: "ESTAB", LocalAddress: "192.0.2.1:50000", RemoteAddress: "203.0.113.4:443"}
	observed := apps.ObservedConnection{Network: "tcp", SourceIP: "192.0.2.1", SourcePort: "50000", DestinationIP: "203.0.113.4", DestinationPort: "443", Host: "Example.COM."}
	for _, tc := range []struct {
		name   string
		change func(*apps.ObservedConnection)
		want   string
	}{
		{"exact", func(*apps.ObservedConnection) {}, "example.com"},
		{"same IP other local port", func(o *apps.ObservedConnection) { o.SourcePort = "50001" }, ""},
		{"same IP other remote port", func(o *apps.ObservedConnection) { o.DestinationPort = "8443" }, ""},
		{"other protocol", func(o *apps.ObservedConnection) { o.Network = "udp" }, ""},
		{"other local address", func(o *apps.ObservedConnection) { o.SourceIP = "192.0.2.2" }, ""},
		{"other remote address", func(o *apps.ObservedConnection) { o.DestinationIP = "203.0.113.5" }, ""},
		{"not a domain", func(o *apps.ObservedConnection) { o.Host = "203.0.113.4" }, ""},
		{"invalid name", func(o *apps.ObservedConnection) { o.Host = "bad..example.com" }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list := []apps.NetworkApp{{PID: 1, Sockets: []apps.Socket{socket}}}
			o := observed
			tc.change(&o)
			apps.AttachObservedDomains(list, []apps.ObservedConnection{o})
			if got := list[0].Sockets[0].Domain; got != tc.want {
				t.Fatalf("domain=%q want=%q", got, tc.want)
			}
		})
	}
}
func TestObservedDomainsRejectAmbiguityAndClosedOrUnboundSockets(t *testing.T) {
	base := apps.ObservedConnection{Network: "tcp", SourceIP: "127.0.0.1", SourcePort: "50000", DestinationIP: "127.0.0.2", DestinationPort: "443", Host: "one.test"}
	list := []apps.NetworkApp{{PID: 1, Sockets: []apps.Socket{{Protocol: "tcp", State: "ESTAB", LocalAddress: "[::ffff:127.0.0.1]:50000", RemoteAddress: "127.0.0.2:443"}}}}
	apps.AttachObservedDomains(list, []apps.ObservedConnection{base})
	if list[0].Sockets[0].Domain != "one.test" {
		t.Fatal("IPv4-mapped socket failed")
	}
	other := base
	other.Host = "two.test"
	apps.AttachObservedDomains(list, []apps.ObservedConnection{base, other})
	if list[0].Sockets[0].Domain != "" {
		t.Fatal("ambiguous name or stale association retained")
	}
	for _, state := range []string{"TIME-WAIT", "LISTEN", "CLOSE-WAIT", "UNCONN"} {
		list[0].Sockets[0].State = state
		list[0].Sockets[0].Domain = "stale.test"
		apps.AttachObservedDomains(list, []apps.ObservedConnection{base})
		if list[0].Sockets[0].Domain != "" {
			t.Fatalf("name assigned to %s", state)
		}
	}
	list[0].Sockets[0] = apps.Socket{Protocol: "udp", State: "ESTAB", LocalAddress: "[2001:db8::1]:50000", RemoteAddress: "[2001:db8::2]:443"}
	base.Network = "udp"
	base.SourceIP = "2001:db8::1"
	base.DestinationIP = "2001:db8::2"
	base.Host = "пример.рф"
	apps.AttachObservedDomains(list, []apps.ObservedConnection{base})
	if list[0].Sockets[0].Domain != "xn--e1afmkfd.xn--p1ai" {
		t.Fatal("IPv6/IDNA association failed")
	}
	list[0].Sockets[0].RemoteAddress = "[::]:*"
	apps.AttachObservedDomains(list, []apps.ObservedConnection{base})
	if list[0].Sockets[0].Domain != "" {
		t.Fatal("wildcard was associated")
	}
}
