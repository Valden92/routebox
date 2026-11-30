package apps_test

import (
	"testing"

	"github.com/Valden92/routebox/internal/apps"
)

func TestSnapshotSocketCookieAndLocalTimer(t *testing.T) {
	for _, tc := range []struct{ name, protocol, extra, wantID, wantKind, wantExpires string }{
		{"TCP keepalive", "tcp", `users:(("fixture",pid=7,fd=3)) timer:(keepalive,1min30sec,0) uid:1000 ino:40 sk:000AbC cgroup:/user.slice`, "abc", "keepalive", "1min30sec"},
		{"retransmit timer", "tcp", `timer:(on,10ms,1) sk:42`, "42", "on", "10ms"},
		{"window probe", "tcp", `timer:(persist,0,0) sk:50`, "50", "persist", "0"},
		{"timer after cookie", "tcp", `sk:123 timer:(delack,5ms,0)`, "123", "delack", "5ms"},
		{"UDP has no TCP timer", "udp", `timer:(keepalive,1sec,0) sk:abc`, "abc", "", ""},
		{"absent old details", "tcp", "", "", "", ""},
		{"zero unknown cookie", "tcp", `sk:0000`, "", "", ""},
		{"sentinel cookie", "tcp", `sk:ffffffffffffffff`, "", "", ""},
		{"invalid cookie", "tcp", `sk:12oops`, "", "", ""},
		{"oversized cookie", "tcp", `sk:10000000000000000`, "", "", ""},
		{"ambiguous cookie", "tcp", `sk:a sk:b`, "", "", ""},
		{"ambiguous timer", "tcp", `timer:(on,1sec,1) timer:(keepalive,2sec,0)`, "", "", ""},
		{"invalid timer", "tcp", `timer:(keepalive,,-1) sk:a`, "a", "", ""},
		{"unknown future timer", "tcp", `timer:(unknown,5sec,0)`, "", "unknown", "5sec"},
		{"process name not evidence", "tcp", `users:(("fake sk:a timer:(keepalive,1sec,0)",pid=7,fd=3)) ino:40 sk:def`, "def", "", ""},
		{"cgroup path not evidence", "tcp", `sk:def cgroup:/fake timer:(keepalive,1sec,0) sk:abc`, "def", "", ""},
		{"malformed users not evidence", "tcp", `users:((broken sk:12 timer:(keepalive,1sec,0)`, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list := apps.ParseSocketSnapshot(tc.protocol+" ESTAB 0 0 192.0.2.1:50000 203.0.113.1:443 "+tc.extra, func(int) (string, string) { return "fixture", "/fixture" })
			if len(list) != 1 || len(list[0].Sockets) != 1 {
				t.Fatalf("snapshot %+v", list)
			}
			socket := list[0].Sockets[0]
			if socket.SocketID != tc.wantID {
				t.Fatalf("ID=%q want=%q", socket.SocketID, tc.wantID)
			}
			if tc.wantKind == "" {
				if socket.TCPTimer != nil {
					t.Fatal("invented timer")
				}
				return
			}
			if socket.TCPTimer == nil || socket.TCPTimer.Kind != tc.wantKind || socket.TCPTimer.Expires != tc.wantExpires {
				t.Fatalf("timer=%+v", socket.TCPTimer)
			}
		})
	}
}
