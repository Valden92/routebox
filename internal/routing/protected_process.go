package routing

import (
	"os"
	"path/filepath"

	"github.com/Valden92/routebox/internal/config"
)

// A process deny must not sever the router's own transport or DNS traffic.
func ProtectedRouterProcess(name string, st config.Settings) bool {
	executable, _ := os.Executable()
	for _, candidate := range []string{"sing-box", "vpn-router-daemon", filepath.Base(st.SingBoxPath), filepath.Base(executable)} {
		if candidate == "" || candidate == "." {
			continue
		}
		if name == candidate || len(candidate) > 15 && name == candidate[:15] {
			return true
		}
	}
	return false
}
