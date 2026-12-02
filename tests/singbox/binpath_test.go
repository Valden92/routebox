package singbox_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Valden92/routebox/internal/singbox"
)

func TestSourceCheckoutRetainsConfiguredCore(t *testing.T) {
	dir := t.TempDir()
	core := filepath.Join(dir, "custom-core")
	if err := os.WriteFile(core, []byte("fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, tc := range []struct{ configured, want string }{{core, core}, {"custom-core", core}, {"missing-core", "missing-core"}} {
		if got := singbox.ResolveBin(tc.configured); got != tc.want {
			t.Fatalf("configured %q resolved to %q", tc.configured, got)
		}
	}
}
