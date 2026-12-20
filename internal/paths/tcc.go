package paths

import (
	"os"
	"path/filepath"
	"strings"
)

var darwinTCCUserSubdirs = []string{
	"Documents",
	"Desktop",
	"Downloads",
	"Movies",
	"Pictures",
	"Music",
	"Library/Mobile Documents",
}

// IsDarwinTCCProtectedPath reports whether path lies at or beneath a macOS
// TCC-protected location under home (Documents, Desktop, Downloads, Movies,
// Pictures, Music, Library/Mobile Documents) or under /Volumes.
//
// It performs purely lexical checks and never issues filesystem syscalls on
// path, so calling it cannot itself trigger a macOS folder permission prompt.
func IsDarwinTCCProtectedPath(path, home string) bool {
	raw := strings.TrimSpace(path)
	if raw == "" {
		return false
	}
	cleanHome := strings.TrimSpace(home)
	if cleanHome != "" {
		cleanHome = filepath.Clean(cleanHome)
		if raw == "~" {
			raw = cleanHome
		} else if strings.HasPrefix(raw, "~/") {
			raw = filepath.Join(cleanHome, raw[2:])
		}
	}
	clean := filepath.Clean(raw)
	if sameOrDescendantFold(clean, "/Volumes") || sameOrDescendantFold(clean, "/private/Volumes") {
		return true
	}
	if cleanHome == "" {
		return false
	}
	for _, sub := range darwinTCCUserSubdirs {
		protected := filepath.Join(cleanHome, filepath.FromSlash(sub))
		if sameOrDescendantFold(clean, protected) {
			return true
		}
	}
	return false
}

func normalizeDarwinSlash(p string) string {
	c := filepath.ToSlash(filepath.Clean(p))
	for _, prefix := range []string{"/private/tmp", "/private/var", "/private/Volumes"} {
		if len(c) >= len(prefix) && strings.EqualFold(c[:len(prefix)], prefix) &&
			(len(c) == len(prefix) || c[len(prefix)] == '/') {
			return c[len("/private"):]
		}
	}
	return c
}

func samePathFold(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(normalizeDarwinSlash(a), normalizeDarwinSlash(b))
}

func sameOrDescendantFold(path, root string) bool {
	p := normalizeDarwinSlash(path)
	r := normalizeDarwinSlash(root)
	if r == "/" {
		return strings.HasPrefix(p, "/")
	}
	r = strings.TrimSuffix(r, "/")
	if len(p) < len(r) {
		return false
	}
	if !strings.EqualFold(p[:len(r)], r) {
		return false
	}
	return len(p) == len(r) || p[len(r)] == '/'
}

// WorkspaceDiscoveryDisabled reports whether implicit workspace discovery from
// the current working directory or local workspace caches is disabled.
func WorkspaceDiscoveryDisabled() bool {
	return isTruthyEnv("HEARTH_NO_WORKSPACE_DISCOVERY")
}

// BackgroundTCCGuarded reports whether background/GUI TCC path guarding is
// active (daemon mode or disabled workspace discovery).
func BackgroundTCCGuarded() bool {
	return WorkspaceDiscoveryDisabled() || isTruthyEnv("HEARTH_DAEMON")
}

func isTruthyEnv(key string) bool {
	v := strings.TrimSpace(os.Getenv(key))
	return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
}

// ResolvesToDarwinTCCProtectedPath checks whether path or any symlink along
// path (or its parent components up to home) points into a macOS TCC-protected
// directory under home or /Volumes, using only Lstat/Readlink and lexical
// prefix checks so TCC-protected targets are never stat'd or opened.
func ResolvesToDarwinTCCProtectedPath(path, home string) bool {
	raw := strings.TrimSpace(path)
	if raw == "" {
		return false
	}
	cleanHome := strings.TrimSpace(home)
	if cleanHome != "" {
		cleanHome = filepath.Clean(cleanHome)
		if raw == "~" {
			raw = cleanHome
		} else if strings.HasPrefix(raw, "~/") {
			raw = filepath.Join(cleanHome, raw[2:])
		}
	}
	cur := filepath.Clean(raw)
	if IsDarwinTCCProtectedPath(cur, cleanHome) {
		return true
	}
	if checkSymlinkChainDarwinTCC(cur, cleanHome) {
		return true
	}
	parent := filepath.Dir(cur)
	for i := 0; i < 8 && parent != "" && parent != cur && parent != "/" && !samePathFold(parent, cleanHome); i++ {
		if checkSymlinkChainDarwinTCC(parent, cleanHome) {
			return true
		}
		next := filepath.Dir(parent)
		if next == parent {
			break
		}
		parent = next
	}
	return false
}

func checkSymlinkChainDarwinTCC(start, home string) bool {
	cur := filepath.Clean(start)
	for hop := 0; hop < 16; hop++ {
		if IsDarwinTCCProtectedPath(cur, home) {
			return true
		}
		fi, err := os.Lstat(cur)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			return false
		}
		target, err := os.Readlink(cur)
		if err != nil {
			return false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(cur), target)
		}
		cur = filepath.Clean(target)
	}
	return false
}
