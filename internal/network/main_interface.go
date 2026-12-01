package network

import (
	"encoding/json"
	"slices"
)

// MainInterfaceFromRoutes chooses an ordinary uplink, never a TUN, WireGuard,
// point-to-point or loopback link. Missing evidence yields no guessed adapter.
func MainInterfaceFromRoutes(routeJSON, linkJSON []byte) string {
	var routes []struct {
		Destination string   `json:"dst"`
		Device      string   `json:"dev"`
		Metric      int      `json:"metric"`
		Flags       []string `json:"flags"`
	}
	var links []struct {
		Name     string   `json:"ifname"`
		Type     string   `json:"link_type"`
		Flags    []string `json:"flags"`
		LinkInfo struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
	}
	if json.Unmarshal(routeJSON, &routes) != nil || json.Unmarshal(linkJSON, &links) != nil {
		return ""
	}
	allowed := map[string]bool{}
	for _, link := range links {
		if !slices.Contains(link.Flags, "UP") || slices.Contains(link.Flags, "LOOPBACK") || slices.Contains(link.Flags, "POINTOPOINT") || link.Type != "ether" {
			continue
		}
		switch link.LinkInfo.Kind {
		case "tun", "wireguard", "ipip", "sit", "gre", "gretap", "vti", "vti6", "xfrm":
			continue
		}
		allowed[link.Name] = true
	}
	best, metric := "", 0
	for _, route := range routes {
		if route.Destination != "default" && route.Destination != "0.0.0.0/0" && route.Destination != "::/0" || !allowed[route.Device] || slices.Contains(route.Flags, "linkdown") {
			continue
		}
		if best == "" || route.Metric < metric {
			best, metric = route.Device, route.Metric
		}
	}
	return best
}
