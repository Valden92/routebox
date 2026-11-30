package apps

import "net"

// TrafficCounters contains byte counters for one observed core session,
// not interface bytes or an application's lifetime total.
type TrafficCounters struct {
	ID        string `json:"id"`
	Upload    uint64 `json:"upload"`
	Download  uint64 `json:"download"`
	SampledAt int64  `json:"sampledAt"`
}

// AttachObservedTraffic requires a unique session for the complete socket tuple.
// A recycled tuple must never join counters from different core sessions.
func AttachObservedTraffic(list []NetworkApp, observed []ObservedConnection) {
	byTuple := map[string]*TrafficCounters{}
	ambiguous := map[string]bool{}
	for _, connection := range observed {
		key := socketTuple(connection.Network, net.JoinHostPort(connection.SourceIP, connection.SourcePort), net.JoinHostPort(connection.DestinationIP, connection.DestinationPort))
		traffic := connection.Traffic
		if key == "" {
			continue
		}
		if traffic == nil || traffic.ID == "" || len(traffic.ID) > 128 || traffic.SampledAt <= 0 || traffic.Upload > 1<<53-1 || traffic.Download > 1<<53-1 {
			ambiguous[key] = true
			continue
		}
		if previous := byTuple[key]; previous != nil && *previous != *traffic {
			ambiguous[key] = true
		}
		byTuple[key] = traffic
	}
	for i := range list {
		for j := range list[i].Sockets {
			socket := &list[i].Sockets[j]
			socket.Traffic = nil
			if socket.State != "ESTAB" && socket.State != "SYN-SENT" && socket.State != "SYN-RECV" {
				continue
			}
			key := socketTuple(socket.Protocol, socket.LocalAddress, socket.RemoteAddress)
			if traffic := byTuple[key]; traffic != nil && !ambiguous[key] {
				copy := *traffic
				socket.Traffic = &copy
			}
		}
	}
}
