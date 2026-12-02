package installation_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Valden92/routebox/internal/installation"
)

func TestInstalledExecutablesAreIndependentOfCWDAndAvoidSelfRecursion(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"sing-box", "vpn-router-netclean"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	daemon := filepath.Join(dir, "vpn-router-daemon")
	for _, name := range []string{"sing-box", "vpn-router-netclean"} {
		if got := installation.SiblingExecutable(daemon, name); got != filepath.Join(dir, name) {
			t.Fatalf("installed executable not resolved: %q", got)
		}
	}
	for _, tc := range []struct{ executable, name string }{
		{filepath.Join(dir, "vpn-router-netclean"), "vpn-router-netclean"},
		{filepath.Join(dir, "app.test"), "sing-box"},
		{"vpn-router-daemon", "sing-box"},
		{daemon, "../sing-box"},
		{filepath.Join(dir, "missing", "vpn-router-daemon"), "sing-box"},
	} {
		if got := installation.SiblingExecutable(tc.executable, tc.name); got != "" {
			t.Fatalf("unexpected sibling for %+v: %q", tc, got)
		}
	}
	if err := os.Chmod(filepath.Join(dir, "sing-box"), 0o644); err != nil {
		t.Fatal(err)
	}
	if installation.SiblingExecutable(daemon, "sing-box") != "" {
		t.Fatal("non-executable core accepted")
	}
}
