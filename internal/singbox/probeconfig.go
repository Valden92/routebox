package singbox

import (
	"fmt"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/subscription"
)

// Порты пробного инстанса (автовыбор узла): не должны совпадать с основным
// (clash API 47893, динамический personal probe proxy), чтобы перебор не рвал работающий туннель.
const (
	ProbeClashAPIAddr = "127.0.0.1:47895"
	ProbeProxyPort    = 47896
	ProbeProxyURL     = "http://127.0.0.1:47896"
)

// ProbeNodeTag — тег узла в конфиге пробного инстанса (selector их переключает).
func ProbeNodeTag(i int) string { return fmt.Sprintf("probe-%d", i) }

// WriteProbeConfig пишет лёгкий конфиг sing-box для автовыбора узла:
// mixed-inbound на 127.0.0.1 → selector со всеми узлами подписки.
// Без TUN и маршрутов — не влияет на сетевые настройки хоста.
// Фрагментация TLS — как в настройках личного VPN (проверяем узел в реальных условиях).
func WriteProbeConfig(path string, nodes []subscription.Node, st config.Settings, controller *ClashController) error {
	clashConfig, err := controller.config()
	if err != nil {
		return err
	}
	var outbounds []any
	var endpoints []any
	var tags []string
	for i, n := range nodes {
		tag := ProbeNodeTag(i)
		o, isEndpoint, err := BuildOutbound(n, tag, st.PersonalVPN.FragmentTLS())
		if err != nil {
			// Неподдерживаемый протокол/transport — пропускаем, автовыбор идёт по остальным.
			continue
		}
		if isEndpoint {
			endpoints = append(endpoints, o)
		} else {
			outbounds = append(outbounds, o)
		}
		tags = append(tags, tag)
	}
	outbounds = append(outbounds, map[string]any{
		"type":      "selector",
		"tag":       "proxy",
		"outbounds": append([]any{"direct"}, toAny(tags)...),
	})
	if len(tags) == 0 {
		return fmt.Errorf("в подписке нет узлов, поддерживаемых sing-box")
	}
	cfg := map[string]any{
		"log": map[string]any{"level": "warn"},
		"experimental": map[string]any{
			"clash_api": clashConfig,
		},
		"dns": map[string]any{
			"servers": []map[string]any{
				dnsTLSServer("dns-direct", "1.1.1.1", "direct"),
			},
			"final": "dns-direct",
		},
		"inbounds": []map[string]any{
			{
				"type":        "mixed",
				"tag":         "probe-in",
				"listen":      "127.0.0.1",
				"listen_port": ProbeProxyPort,
			},
		},
		"outbounds": append([]any{buildDirectOutbound(st)}, outbounds...),
		"route": map[string]any{
			"rules": []map[string]any{
				{"inbound": []string{"probe-in"}, "outbound": "proxy"},
			},
			"final":                   "direct",
			"default_domain_resolver": "dns-direct",
		},
	}
	if len(endpoints) > 0 {
		cfg["endpoints"] = endpoints
	}
	return writeJSON(path, cfg)
}

func toAny(vals []string) []any {
	out := make([]any, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}
