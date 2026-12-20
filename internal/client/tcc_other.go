//go:build !darwin

package client

// PinSafeDaemonCwd is a no-op on non-macOS platforms.
func PinSafeDaemonCwd(string) {}
