//go:build darwin

package client

import "os"

// PinSafeDaemonCwd moves the current working directory out of macOS
// TCC-protected folders (e.g. ~/Documents, ~/Desktop, ~/Downloads, /Volumes)
// when running as a background daemon without an explicit workspace.
func PinSafeDaemonCwd(home string) {
	if WorkspaceOf(home) != "" {
		return
	}
	cwd, err := os.Getwd()
	if err != nil || !ResolvesToTCCProtectedPath(cwd) {
		return
	}
	if home != "" {
		if err := os.MkdirAll(home, 0o700); err == nil {
			if err := os.Chdir(home); err == nil {
				return
			}
		}
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		_ = os.Chdir(h)
	}
}
