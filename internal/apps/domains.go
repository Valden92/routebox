package apps

import (
	"net"
	"net/netip"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

type ObservedConnection struct {
	Network         string           `json:"network"`
	SourceIP        string           `json:"sourceIP"`
	SourcePort      string           `json:"sourcePort"`
	DestinationIP   string           `json:"destinationIP"`
	DestinationPort string           `json:"destinationPort"`
	Host            string           `json:"host"`
	Traffic         *TrafficCounters `json:"-"`
}

func socketTuple(protocol, local, remote string) string {
	if protocol != "tcp" && protocol != "udp" {
		return ""
	}
	canonical := func(raw string) string {
		i := strings.LastIndex(raw, ":")
		if i < 0 {
			return ""
		}
		ip, err := netip.ParseAddr(strings.Trim(raw[:i], "[]"))
		port, portErr := strconv.ParseUint(raw[i+1:], 10, 16)
		if err != nil || portErr != nil || port == 0 || ip.IsUnspecified() {
			return ""
		}
		return net.JoinHostPort(ip.Unmap().String(), strconv.FormatUint(port, 10))
	}
	a, b := canonical(local), canonical(remote)
	if a == "" || b == "" {
		return ""
	}
	return protocol + "|" + a + "|" + b
}

// AttachObservedDomains never infers a website from an IP or another process.
// The protocol and both address/port pairs must match; conflicting names are omitted.
func AttachObservedDomains(list []NetworkApp, observed []ObservedConnection) {
	names, ambiguous := map[string]string{}, map[string]bool{}
	for _, connection := range observed {
		key := socketTuple(connection.Network, net.JoinHostPort(connection.SourceIP, connection.SourcePort), net.JoinHostPort(connection.DestinationIP, connection.DestinationPort))
		host, err := idna.Lookup.ToASCII(strings.TrimSuffix(strings.ToLower(connection.Host), "."))
		if key == "" || err != nil || host == "" || len(host) > 253 || net.ParseIP(host) != nil || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.ContainsAny(host, " */:\t\r\n") || strings.Contains(host, "..") {
			continue
		}
		if previous, exists := names[key]; exists && previous != host {
			ambiguous[key] = true
		}
		names[key] = host
	}
	for i := range list {
		for j := range list[i].Sockets {
			socket := &list[i].Sockets[j]
			socket.Domain = ""
			if socket.State != "ESTAB" && socket.State != "SYN-SENT" && socket.State != "SYN-RECV" {
				continue
			}
			key := socketTuple(socket.Protocol, socket.LocalAddress, socket.RemoteAddress)
			if !ambiguous[key] {
				socket.Domain = names[key]
			}
		}
	}
}
