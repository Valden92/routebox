package routing_test

import (
	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/routing"
	"testing"
)

func TestProtectRouterTransportProcesses(t *testing.T) {
	st := config.DefaultSettings(t.TempDir())
	st.SingBoxPath = "/opt/router/custom-network-core"
	for _, name := range []string{"sing-box", "vpn-router-daemon", "vpn-router-daem", "custom-network-core", "custom-network-"} {
		if !routing.ProtectedRouterProcess(name, st) {
			t.Fatal("router process unprotected", name)
		}
	}
	if routing.ProtectedRouterProcess("Browser", st) {
		t.Fatal("unrelated app protected")
	}
}
