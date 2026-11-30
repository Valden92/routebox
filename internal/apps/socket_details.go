package apps

import (
	"regexp"
	"strconv"
	"strings"
)

// TCPTimer is a local OS timer reported by ss, not evidence of a sent packet.
type TCPTimer struct {
	Kind    string `json:"kind"`
	Expires string `json:"expires"`
}

var socketTimer = regexp.MustCompile(`^timer:\((keepalive|on|timewait|persist|delack|unknown),([0-9a-zA-Z.]{1,32}),[0-9]+\)$`)

func attachSocketDetails(socket *Socket, extra string) {
	// Process names and cgroup paths are user-controlled. Never parse diagnostics
	// from their contents. A malformed users block fails closed for these fields.
	if i := strings.Index(extra, "users:("); i >= 0 {
		end := strings.LastIndex(extra, "))")
		if end < i {
			return
		}
		extra = extra[:i] + " " + extra[end+2:]
	}
	if i := strings.Index(extra, "cgroup:"); i >= 0 {
		extra = extra[:i]
	}
	var cookies, timers []string
	for _, field := range strings.Fields(extra) {
		if strings.HasPrefix(field, "sk:") {
			cookies = append(cookies, strings.TrimPrefix(field, "sk:"))
		}
		if strings.HasPrefix(field, "timer:") {
			timers = append(timers, field)
		}
	}
	if len(cookies) == 1 {
		cookie, err := strconv.ParseUint(cookies[0], 16, 64)
		if err == nil && cookie != 0 && cookie != ^uint64(0) {
			socket.SocketID = strconv.FormatUint(cookie, 16)
		}
	}
	if socket.Protocol == "tcp" && len(timers) == 1 {
		if match := socketTimer.FindStringSubmatch(timers[0]); match != nil {
			socket.TCPTimer = &TCPTimer{Kind: match[1], Expires: match[2]}
		}
	}
}
