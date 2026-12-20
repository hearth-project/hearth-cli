package client

import "github.com/hearth-project/hearth-cli/internal/paths"

// IsDarwinTCCProtectedPath reports whether path lies inside a macOS
// TCC-protected directory under home or /Volumes.
func IsDarwinTCCProtectedPath(path, home string) bool {
	return paths.IsDarwinTCCProtectedPath(path, home)
}

// IsTCCProtectedPath reports whether path lies inside a macOS TCC-protected
// directory on darwin (always false on non-darwin platforms).
func IsTCCProtectedPath(path string) bool {
	return paths.IsTCCProtectedPath(path)
}

// ResolvesToTCCProtectedPath reports whether path or any symlink along path
// targets a macOS TCC-protected directory on darwin.
func ResolvesToTCCProtectedPath(path string) bool {
	return paths.ResolvesToTCCProtectedPath(path)
}
