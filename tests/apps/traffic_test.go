package apps_test

import (
	"testing"

	"github.com/Valden92/routebox/internal/apps"
)

func TestObservedTrafficRequiresUniqueFullTupleAndValidCounters(t *testing.T) {
	base := apps.ObservedConnection{Network: "tcp", SourceIP: "192.0.2.1", SourcePort: "50000", DestinationIP: "203.0.113.1", DestinationPort: "443", Traffic: &apps.TrafficCounters{ID: "session-1", Upload: 0, Download: 1024, SampledAt: 1000}}
	for _, tc := range []struct {
		name   string
		change func(*apps.ObservedConnection)
		want   bool
	}{
		{"exact including zero upload", func(*apps.ObservedConnection) {}, true},
		{"local port", func(o *apps.ObservedConnection) { o.SourcePort = "50001" }, false},
		{"remote port", func(o *apps.ObservedConnection) { o.DestinationPort = "80" }, false},
		{"local IP", func(o *apps.ObservedConnection) { o.SourceIP = "192.0.2.2" }, false},
		{"remote IP", func(o *apps.ObservedConnection) { o.DestinationIP = "203.0.113.2" }, false},
		{"protocol", func(o *apps.ObservedConnection) { o.Network = "udp" }, false},
		{"missing counters", func(o *apps.ObservedConnection) { o.Traffic = nil }, false},
		{"missing ID", func(o *apps.ObservedConnection) { o.Traffic.ID = "" }, false},
		{"missing time", func(o *apps.ObservedConnection) { o.Traffic.SampledAt = 0 }, false},
		{"unsafe JS integer", func(o *apps.ObservedConnection) { o.Traffic.Upload = 1 << 53 }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := base
			c := *base.Traffic
			o.Traffic = &c
			tc.change(&o)
			list := []apps.NetworkApp{{PID: 1, Sockets: []apps.Socket{{Protocol: "tcp", State: "ESTAB", LocalAddress: "192.0.2.1:50000", RemoteAddress: "203.0.113.1:443", Traffic: base.Traffic}}}}
			apps.AttachObservedTraffic(list, []apps.ObservedConnection{o})
			if (list[0].Sockets[0].Traffic != nil) != tc.want {
				t.Fatal("incorrect association or stale counters retained")
			}
			if tc.want && (list[0].Sockets[0].Traffic == o.Traffic || *list[0].Sockets[0].Traffic != *o.Traffic) {
				t.Fatal("counters lost or not copied")
			}
		})
	}
}

func TestObservedTrafficRejectsRecycledTupleAndClosedSockets(t *testing.T) {
	a := apps.ObservedConnection{Network: "udp", SourceIP: "2001:db8::1", SourcePort: "50000", DestinationIP: "2001:db8::2", DestinationPort: "443", Traffic: &apps.TrafficCounters{ID: "a", Upload: 10, Download: 20, SampledAt: 1000}}
	list := []apps.NetworkApp{{PID: 1, Sockets: []apps.Socket{{Protocol: "udp", State: "ESTAB", LocalAddress: "[2001:db8::1]:50000", RemoteAddress: "[2001:db8::2]:443"}}}}
	apps.AttachObservedTraffic(list, []apps.ObservedConnection{a, a})
	if list[0].Sockets[0].Traffic == nil {
		t.Fatal("identical duplicate should be harmless")
	}
	b := a
	b.Traffic = &apps.TrafficCounters{ID: "b", Upload: 10, Download: 20, SampledAt: 1000}
	apps.AttachObservedTraffic(list, []apps.ObservedConnection{a, b})
	if list[0].Sockets[0].Traffic != nil {
		t.Fatal("different sessions sharing tuple were merged")
	}
	b.Traffic = nil
	apps.AttachObservedTraffic(list, []apps.ObservedConnection{a, b})
	if list[0].Sockets[0].Traffic != nil {
		t.Fatal("record without counters cannot establish a unique session")
	}
	for _, state := range []string{"TIME-WAIT", "LISTEN", "UNCONN", "CLOSE-WAIT"} {
		list[0].Sockets[0].State = state
		apps.AttachObservedTraffic(list, []apps.ObservedConnection{a})
		if list[0].Sockets[0].Traffic != nil {
			t.Fatalf("counters assigned to %s", state)
		}
	}
}
