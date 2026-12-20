//go:build !darwin

package paths

// IsTCCProtectedPath always returns false on non-macOS platforms.
func IsTCCProtectedPath(string) bool { return false }

// ResolvesToTCCProtectedPath always returns false on non-macOS platforms.
func ResolvesToTCCProtectedPath(string) bool { return false }
