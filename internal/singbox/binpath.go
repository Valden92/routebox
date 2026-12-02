package singbox

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/Valden92/routebox/internal/installation"
)

// ResolveBin uses the pinned installed core when shipped beside the daemon.
// Source checkouts keep their configured binary and local/PATH fallback.
func ResolveBin(configured string) string {
	if bundled := installation.BundledExecutable("sing-box"); bundled != "" {
		return bundled
	}
	if configured != "" {
		if filepath.IsAbs(configured) {
			return configured
		}
		if abs, err := exec.LookPath(configured); err == nil {
			return abs
		}
		return configured
	}
	if home, err := os.UserHomeDir(); err == nil {
		local := filepath.Join(home, ".local", "bin", "sing-box")
		if st, err := os.Stat(local); err == nil && !st.IsDir() {
			return local
		}
	}
	if p, err := exec.LookPath("sing-box"); err == nil {
		return p
	}
	return "sing-box"
}
