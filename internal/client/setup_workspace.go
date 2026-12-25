package client

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hearth-project/hearth-cli/internal/paths"
)

func setupHintsBucketKey(server, email string) string {
	if server == "" || email == "" {
		return ""
	}
	key := strings.Join([]string{hostKey(), strings.TrimRight(server, "/"), strings.ToLower(email)}, "\x00")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

// setupHintsDir is local to this Unix account, host, server and Hearth user.
// Each file contains only a workspace path, never a login or vault key.
func setupHintsDir(server, email string) string {
	dir, err := os.UserCacheDir()
	bucket := setupHintsBucketKey(server, email)
	if err != nil || bucket == "" {
		return ""
	}
	return filepath.Join(dir, "hearth", "setup-workspaces", bucket)
}

// setupWorkspaceCacheRoots lists the cache roots where setup workspace hints
// may live (os.UserCacheDir plus ~/.cache on hosts where XDG_CACHE_HOME varies
// between interactive shells and subprocesses), deduplicated and TCC-safe.
func setupWorkspaceCacheRoots() []string {
	var roots []string
	seen := map[string]bool{}
	add := func(cacheDir string) {
		if cacheDir == "" || paths.ResolvesToTCCProtectedPath(cacheDir) {
			return
		}
		r := filepath.Join(filepath.Clean(cacheDir), "hearth", "setup-workspaces")
		if !seen[r] {
			seen[r] = true
			roots = append(roots, r)
		}
	}
	if dir, err := os.UserCacheDir(); err == nil {
		add(dir)
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		add(filepath.Join(h, ".cache"))
	}
	return roots
}

// RememberSetupWorkspace lets the next install find this login even if SSH
// is disabled and the shell doesn't source an identity block.
func RememberSetupWorkspace(home string, cfg *Config) {
	ws := WorkspaceOf(home)
	if !filepath.IsAbs(ws) {
		return
	}
	dir := setupHintsDir(cfg.Server, cfg.Email)
	if dir == "" || os.MkdirAll(dir, 0o700) != nil {
		return
	}
	_ = writeFileAtomic(filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(ws)))), []byte(ws), 0o600)
}

// WorkspaceLogin is a local candidate, not an authenticated identity.
type WorkspaceLogin struct {
	Home, Workspace string
	Config          *Config
}

// rcIdentityHomes extracts Hearth home paths referenced by managed identity
// blocks in ~/.bashrc and ~/.zshrc without evaluating the files.
func rcIdentityHomes() []string {
	h, _ := os.UserHomeDir()
	seen := map[string]bool{}
	var out []string
	for _, rc := range []string{".bashrc", ".zshrc"} {
		b, _ := os.ReadFile(filepath.Join(h, rc))
		for line := range strings.SplitSeq(string(b), "\n") {
			if p, ok := strings.CutPrefix(line, "# <<< hearth env "); ok {
				if home, ok := strings.CutSuffix(p, "/shell/identity.sh <<<"); ok && filepath.IsAbs(home) {
					clean := filepath.Clean(home)
					if !seen[clean] {
						seen[clean] = true
						out = append(out, clean)
					}
				}
			}
		}
	}
	return out
}

func workspaceCandidateHomes(ws string) []string {
	ws = filepath.Clean(ws)
	base := filepath.Join(ws, ".hearth")
	out := []string{base, filepath.Join(base, "hosts", hostKey())}
	if users, err := os.ReadDir(filepath.Join(base, "users")); err == nil {
		for _, u := range users {
			if !u.IsDir() {
				continue
			}
			uh := filepath.Join(base, "users", u.Name())
			out = append(out, uh, filepath.Join(uh, "hosts", hostKey()))
		}
	}
	return out
}

func verifyLocalWorkspaceLogin(home string) (WorkspaceLogin, bool) {
	home = filepath.Clean(home)
	ws := WorkspaceOf(home)
	if !filepath.IsAbs(ws) || !InWorkspaceState(ws, home) || home == filepath.Clean(DefaultHome()) {
		return WorkspaceLogin{}, false
	}
	cfg, err := LoadConfig(home)
	if err != nil || cfg.DeviceID == "" {
		return WorkspaceLogin{}, false
	}
	// Per-host directory or explicit local owner. For a legacy base with
	// no owner marker, require an exact hostname, not a short-name match.
	marker, err := os.ReadFile(filepath.Join(home, hostMarker))
	if err == nil {
		if strings.TrimSpace(string(marker)) != hostKey() {
			return WorkspaceLogin{}, false
		}
	} else if !os.IsNotExist(err) || (home == filepath.Join(ws, ".hearth") && !strings.EqualFold(cfg.DeviceName, hostname())) {
		return WorkspaceLogin{}, false
	}
	return WorkspaceLogin{Home: home, Workspace: ws, Config: cfg}, true
}

// LocalWorkspaceLogins returns verified workspace logins belonging to this host
// across all accounts recorded in setup hints or shell rc markers.
func LocalWorkspaceLogins() []WorkspaceLogin {
	if paths.WorkspaceDiscoveryDisabled() {
		return nil
	}
	candidates := map[string]bool{}
	for _, root := range setupWorkspaceCacheRoots() {
		if buckets, err := os.ReadDir(root); err == nil {
			for _, bucket := range buckets {
				if !bucket.IsDir() {
					continue
				}
				bdir := filepath.Join(root, bucket.Name())
				files, _ := os.ReadDir(bdir)
				for _, f := range files {
					if !f.Type().IsRegular() || len(f.Name()) != 64 {
						continue
					}
					if b, err := os.ReadFile(filepath.Join(bdir, f.Name())); err == nil {
						ws := strings.TrimSpace(string(b))
						if filepath.IsAbs(ws) && !paths.ResolvesToTCCProtectedPath(ws) {
							for _, h := range workspaceCandidateHomes(ws) {
								candidates[h] = true
							}
						}
					}
				}
			}
		}
	}
	for _, h := range rcIdentityHomes() {
		if paths.ResolvesToTCCProtectedPath(h) {
			continue
		}
		candidates[h] = true
		if ws := WorkspaceOf(h); filepath.IsAbs(ws) && !paths.ResolvesToTCCProtectedPath(ws) {
			for _, ch := range workspaceCandidateHomes(ws) {
				candidates[ch] = true
			}
		}
	}
	var matches []WorkspaceLogin
	for home := range candidates {
		if paths.ResolvesToTCCProtectedPath(home) {
			continue
		}
		if m, ok := verifyLocalWorkspaceLogin(home); ok {
			matches = append(matches, m)
		}
	}
	slices.SortFunc(matches, func(a, b WorkspaceLogin) int { return strings.Compare(a.Home, b.Home) })
	return matches
}

// fallbackWorkspaceHome resolves a verified local workspace login when
// HEARTH_HOME is unset, cwd is outside any workspace, and ~/.hearth has no
// login. When HEARTH_USER is set, it matches strictly by email (if unique).
// Otherwise it falls back only when a single non-shared, exclusive local
// workspace login exists on this host.
func fallbackWorkspaceHome() string {
	if paths.WorkspaceDiscoveryDisabled() {
		return ""
	}
	logins := LocalWorkspaceLogins()
	if len(logins) == 0 {
		return ""
	}
	if u := strings.TrimSpace(os.Getenv("HEARTH_USER")); u != "" {
		var matched string
		for _, l := range logins {
			if strings.EqualFold(l.Config.Email, u) {
				if matched != "" && filepath.Clean(matched) != filepath.Clean(l.Home) {
					return ""
				}
				matched = l.Home
			}
		}
		return matched
	}
	if len(logins) != 1 {
		return ""
	}
	l := logins[0]
	if IsSharedWorkspace(l.Home) || !isExclusiveWorkspaceLogin(l.Home, l.Config.Email) {
		return ""
	}
	return l.Home
}

// DiagnoseNotLoggedIn enriches ErrNotLoggedIn when Hearth fell back to the
// unlogged default ~/.hearth while one or more workspace logins exist on this
// host (for example, in shells where HEARTH_HOME/HEARTH_USER were not set).
// The returned error still wraps ErrNotLoggedIn.
func DiagnoseNotLoggedIn(home string, err error) error {
	if !errors.Is(err, ErrNotLoggedIn) {
		return err
	}
	if filepath.Clean(home) != filepath.Clean(DefaultHome()) {
		return err
	}
	logins := LocalWorkspaceLogins()
	if len(logins) == 0 {
		return err
	}
	if len(logins) == 1 {
		l := logins[0]
		return fmt.Errorf("%w\nchecked %s (HEARTH_HOME is unset and current directory is outside any workspace), but found a workspace login in %s (%s)\nrun from %s, pass --workspace %s, or export HEARTH_HOME=%s",
			err, home, l.Workspace, l.Config.Email, l.Workspace, l.Workspace, l.Home)
	}
	var parts []string
	for _, l := range logins {
		parts = append(parts, fmt.Sprintf("%s (%s, HEARTH_HOME=%s)", l.Workspace, l.Config.Email, l.Home))
	}
	return fmt.Errorf("%w\nchecked %s (HEARTH_HOME is unset and current directory is outside any workspace), but found workspace logins on this host: %s\ncd into your workspace, pass --workspace <dir>, or set HEARTH_HOME",
		err, home, strings.Join(parts, "; "))
}

// SetupWorkspaces finds candidate logins outside the current directory,
// without walking a shared filesystem or evaluating shell configuration.
// Paths are only hints: verify the workspace, owner and account locally;
// the caller must still prove the existing login before using it.
func SetupWorkspaces(server, email string) []WorkspaceLogin {
	candidates := map[string]bool{}
	if bucket := setupHintsBucketKey(server, email); bucket != "" {
		for _, root := range setupWorkspaceCacheRoots() {
			dir := filepath.Join(root, bucket)
			files, _ := os.ReadDir(dir)
			for _, f := range files {
				if !f.Type().IsRegular() || len(f.Name()) != 64 {
					continue
				}
				if b, err := os.ReadFile(filepath.Join(dir, f.Name())); err == nil && filepath.IsAbs(string(b)) {
					candidates[WorkspaceHomeFor(string(b), email)] = true
				}
			}
		}
	}
	// Pre-existing clients leave this exact marker in the shell rc files.
	// Only read the generated marker; do not source the file or the script.
	for _, home := range rcIdentityHomes() {
		candidates[home] = true
	}
	var matches []WorkspaceLogin
	for home := range candidates {
		m, ok := verifyLocalWorkspaceLogin(home)
		if !ok {
			continue
		}
		if !strings.EqualFold(m.Config.Email, email) || strings.TrimRight(m.Config.Server, "/") != strings.TrimRight(server, "/") {
			continue
		}
		matches = append(matches, m)
	}
	slices.SortFunc(matches, func(a, b WorkspaceLogin) int { return strings.Compare(a.Home, b.Home) })
	return matches
}

// NewSetupHome makes an empty private Hearth home next to ~/.hearth for a
// login that must not go into ~/.hearth: on a Unix account several people
// share, ~/.hearth may hold another person's login. Setup logs in there
// and then moves the home into the workspace the user picks.
func NewSetupHome() (string, error) {
	return os.MkdirTemp(filepath.Dir(DefaultHome()), ".hearth-setup-")
}

// LeaveHome undoes what Activate exported for home, so a process that
// switches to another home does not keep the agent homes or profile
// workspace of the first (another person's, on a shared account). Values
// the user set to something else are left alone.
func LeaveHome(home string) {
	if os.Getenv("HEARTH_WORKSPACE_FROM_PROFILE") != "" {
		os.Unsetenv("HEARTH_WORKSPACE")
		os.Unsetenv("HEARTH_WORKSPACE_FROM_PROFILE")
	}
	for v, p := range agentHomeExports(home) {
		if os.Getenv(v) == p {
			os.Unsetenv(v)
		}
	}
	for agent, p := range AgentHomes(home) {
		if v, ok := agentHomeEnv[agent]; ok && os.Getenv(v) == paths.Expand(p) {
			os.Unsetenv(v)
		}
	}
}
