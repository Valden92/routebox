// Package installation locates private executables shipped with the desktop app.
package installation

import (
	"os"
	"path/filepath"
)

// SiblingExecutable never searches PATH or the working directory. Development
// and test binaries without installed siblings retain their existing behavior.
func SiblingExecutable(executable, name string) string {
	if !filepath.IsAbs(executable) || (name != "sing-box" && name != "vpn-router-netclean") {
		return ""
	}
	switch filepath.Base(executable) {
	case "vpn-router-daemon", "vpn-router-netclean":
	default:
		return ""
	}
	path := filepath.Join(filepath.Dir(executable), name)
	if path == executable {
		return "" // The cleanup helper must not invoke itself recursively.
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return ""
	}
	return path
}

func BundledExecutable(name string) string {
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	return SiblingExecutable(executable, name)
}
