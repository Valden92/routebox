package singbox

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
)

// A lease prevents a UI/client connection borrowing the candidate port while
// config validation runs. Ownership passes to the core immediately before Start.
type PersonalProbeLease struct {
	Port     int
	listener net.Listener
	once     sync.Once
	err      error
}

func LeasePersonalProbePort() (*PersonalProbeLease, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("локальный вход личного VPN: %w", err)
	}
	return &PersonalProbeLease{Port: listener.Addr().(*net.TCPAddr).Port, listener: listener}, nil
}
func (l *PersonalProbeLease) Close() error {
	l.once.Do(func() { l.err = l.listener.Close() })
	return l.err
}
func routerPersonalProbePort(snapshot RouterNetworkSnapshot) int {
	if snapshot.PersonalProbePort > 0 {
		return snapshot.PersonalProbePort
	}
	return personalProbePort
}

type PersonalProbeAddress struct {
	URL  string
	Port int
}

// Read only the published config, including configs written by older versions.
// Never fall back to a direct request when the personal entry is unavailable.
func ReadPersonalProbeURL(path string) (PersonalProbeAddress, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return PersonalProbeAddress{}, err
	}
	var cfg struct {
		Inbounds []struct {
			Tag    string `json:"tag"`
			Type   string `json:"type"`
			Listen string `json:"listen"`
			Port   int    `json:"listen_port"`
		} `json:"inbounds"`
	}
	if err = json.Unmarshal(body, &cfg); err != nil {
		return PersonalProbeAddress{}, err
	}
	result := PersonalProbeAddress{}
	for _, inbound := range cfg.Inbounds {
		if inbound.Tag != "personal-probe-in" {
			continue
		}
		if result.Port != 0 || inbound.Type != "mixed" || inbound.Listen != "127.0.0.1" || inbound.Port < 1 || inbound.Port > 65535 {
			return PersonalProbeAddress{}, fmt.Errorf("некорректный локальный вход личного VPN")
		}
		result = PersonalProbeAddress{Port: inbound.Port, URL: "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(inbound.Port))}
	}
	if result.Port == 0 {
		return result, fmt.Errorf("локальный вход личного VPN отсутствует")
	}
	return result, nil
}
