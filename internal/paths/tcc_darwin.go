//go:build darwin

package paths

import "os"

// IsTCCProtectedPath reports whether path lies inside a macOS TCC-protected
// directory under $HOME or /Volumes.
func IsTCCProtectedPath(path string) bool {
	h, _ := os.UserHomeDir()
	return IsDarwinTCCProtectedPath(path, h)
}

// ResolvesToTCCProtectedPath reports whether path itself or any symlink target
// along path resolves into a macOS TCC-protected directory.
func ResolvesToTCCProtectedPath(path string) bool {
	h, _ := os.UserHomeDir()
	return ResolvesToDarwinTCCProtectedPath(path, h)
}
