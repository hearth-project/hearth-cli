package client

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/internal/mcpcfg"
)

// IsDeviceRemoved reports whether err is the server saying this machine
// was removed from the account (as opposed to an expired login).
func IsDeviceRemoved(err error) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.Status == 410 && he.Body.Error == api.DeviceRemoved
}

// SSH client config block written by `hearth ssh config`.
const (
	SSHConfigBegin = "# >>> hearth ssh (managed; hearth ssh config) >>>"
	SSHConfigEnd   = "# <<< hearth ssh <<<"
)

// decommissionFiles are the files and directories hearth keeps in its home.
// backup/ is left alone: it holds the user's own files hearth replaced.
var decommissionFiles = []string{
	"config.json", "vault.key", "state.json", "server-url", "ca.pem", "net.json",
	"machine.json", "scope.json", "restore-mode.json", "auto-update.json",
	"setup.json", "learn-snooze.json", "env", "agents.local.json", "lib-imported.json",
	"agent-homes.json", "agent-homes", "temp-credentials.json", "temp-credentials.lock",
	"library", "library-base.bundle", "library-state.json", "library-error.json", "library.lock",
	"share-state.json",
	"render.json", "mcp-state.json", "memory", "shell", "shell-off-here", "shell-state.json",
	"ssh", "site", "site-state.json", "recipe-approved.json", "recipe-done.json",
	"daemon-status.json", "daemon.pid", "daemon.log", "daemon.lock",
	"identity-vault-enrolled", "link-updates.json", "team-repos",
	"failed-app-update", "failed-daemon-update", "transfers.json",
}

// UninstallOptions controls how UninstallWithOptions cleans up local Hearth state.
type UninstallOptions struct {
	// KeepData preserves local Hearth configuration, login, state, rendered
	// skills, and backups in home while stopping local background services.
	KeepData bool
}

// ValidateUninstallHome verifies that home and the user's HOME directory are
// safe targets for uninstall/decommission. It guards against empty or invalid
// HOME, relative paths, path traversal (".."), filesystem roots, $HOME itself
// or any strict ancestor of $HOME, symlinks resolving to those protected
// locations, and shared-workspace homes owned by another host.
func ValidateUninstallHome(home string) error {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return errors.New("cannot determine home directory: $HOME is empty or invalid")
	}
	if err := validateUserHomePath(userHome); err != nil {
		return err
	}
	if err := validateHomePath(home, userHome); err != nil {
		return err
	}
	return checkHomeRemovable(filepath.Clean(home))
}

func validateUserHomePath(userHome string) error {
	if strings.TrimSpace(userHome) == "" || !filepath.IsAbs(userHome) {
		return errors.New("cannot determine home directory: $HOME is empty or invalid")
	}
	for _, seg := range strings.Split(filepath.ToSlash(userHome), "/") {
		if seg == ".." {
			return fmt.Errorf("invalid home directory %q: path traversal is not allowed", userHome)
		}
	}
	cleanUser := filepath.Clean(userHome)
	if filepath.Dir(cleanUser) == cleanUser {
		return fmt.Errorf("invalid home directory %q: cannot target filesystem root", userHome)
	}
	return nil
}

func isSameOrAncestor(dir, target string) bool {
	dir = filepath.Clean(dir)
	target = filepath.Clean(target)
	if dir == target {
		return true
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func validateHomePath(home, userHome string) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("refusing to uninstall: Hearth home path is empty")
	}
	for _, seg := range strings.Split(filepath.ToSlash(home), "/") {
		if seg == ".." {
			return fmt.Errorf("refusing to uninstall %q: path traversal is not allowed", home)
		}
	}
	if !filepath.IsAbs(home) {
		return fmt.Errorf("refusing to uninstall %q: Hearth home must be an absolute path", home)
	}
	cleanHome := filepath.Clean(home)
	if filepath.Dir(cleanHome) == cleanHome {
		return fmt.Errorf("refusing to uninstall %q: cannot target filesystem root", home)
	}
	cleanUser := ""
	if strings.TrimSpace(userHome) != "" {
		cleanUser = filepath.Clean(userHome)
		if isSameOrAncestor(cleanHome, cleanUser) {
			return fmt.Errorf("refusing to uninstall %q: cannot target user home directory or its ancestor", home)
		}
	}
	if resolvedHome, err := filepath.EvalSymlinks(cleanHome); err == nil {
		resolvedHome = filepath.Clean(resolvedHome)
		if filepath.Dir(resolvedHome) == resolvedHome {
			return fmt.Errorf("refusing to uninstall %q: resolves to filesystem root", home)
		}
		if cleanUser != "" {
			resolvedUser := cleanUser
			if ru, err := filepath.EvalSymlinks(cleanUser); err == nil {
				resolvedUser = filepath.Clean(ru)
			}
			if isSameOrAncestor(resolvedHome, resolvedUser) {
				return fmt.Errorf("refusing to uninstall %q: resolves to user home directory or its ancestor", home)
			}
		}
	}
	return nil
}

// SSHDActive reports whether Hearth's managed sshd for home is currently active
// without modifying any files on disk.
func SSHDActive(home string) bool {
	if !fileExists(sshStatePath(home)) {
		return false
	}
	s := loadSSHState(home)
	return s.Joint || (!s.External && alive(s.PID))
}

// Decommission undoes what hearth set up on this machine after it was
// removed from the account: it stops the hearth sshd, takes out the hooks,
// rc blocks, rendered skills/agents and MCP servers hearth wrote, deletes
// temporary credentials, and finally the private data in the hearth home.
// Only things hearth recorded as its own are touched; files the user
// changed since are kept. It returns one line per step.
func Decommission(home string) ([]string, error) {
	userHome, userHomeErr := os.UserHomeDir()
	if err := validateHomePath(home, userHome); err != nil {
		return nil, err
	}
	home = filepath.Clean(home)

	var done []string
	var errs []error
	step := func(name string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			done = append(done, name+": "+err.Error())
			return
		}
		done = append(done, name)
	}
	step("stop hearth sshd and its authorized_keys block", StopSSHD(home))
	if userHomeErr == nil && strings.TrimSpace(userHome) != "" {
		_, err := EnsureIdentityRC(home, "")
		step("remove identity rc block", err)
	}
	_, err := RemoveTempCredentials(home, true, nil)
	step("delete temporary credentials", err)
	empty := &mcpcfg.Config{Servers: map[string]mcpcfg.Server{}}
	st := mcpcfg.LoadState(mcpStatePath(home))
	none := func(string) ([]byte, bool, error) { return nil, false, nil }
	_, err = mcpcfg.Render(empty, EnabledMCPTargets(home), none, st, false)
	step("remove MCP servers hearth added", err)
	_, kept, err := library.Unrender(RenderManifest(home))
	step("remove rendered skills and agents", err)
	for _, p := range kept {
		done = append(done, "kept (edited since): "+p)
	}
	if userHomeErr == nil && strings.TrimSpace(userHome) != "" {
		step("remove hearth block from ~/.ssh/config", stripSSHConfig())
		step("remove hearth ssh keys", os.RemoveAll(filepath.Join(userHome, ".ssh", "hearth", sha(home)[:12])))
	}
	cfg, _ := readConfig(home)
	keepRef := false
	if cfg != nil && cfg.KeychainID != "" {
		err := forgetKeychain(cfg.KeychainID)
		step("remove Keychain login", err)
		keepRef = err != nil
	}
	for _, f := range decommissionFiles {
		if keepRef && f == "config.json" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(home, f)); err != nil {
			errs = append(errs, err)
		}
	}
	done = append(done, "delete hearth data in "+home)
	_ = os.Remove(home) // only when nothing else is left in it
	return done, errors.Join(errs...)
}

// PlanDecommission reports what Decommission(home) would remove without
// modifying any files or stopping any processes.
func PlanDecommission(home string) ([]string, error) {
	if err := ValidateUninstallHome(home); err != nil {
		return nil, err
	}
	home = filepath.Clean(home)
	userHome, _ := os.UserHomeDir()
	var lines []string

	if SSHDActive(home) {
		lines = append(lines, "would stop hearth sshd and remove its authorized_keys block")
	} else if p, err := authorizedKeysPath(); err == nil {
		if b, err := os.ReadFile(p); err == nil {
			owner := homeOwner(home)
			mine := append(managedKeys(string(b), owner), deviceKeyLine(home))
			if out := setManagedKeys(string(b), owner, nil, mine); out != string(b) {
				lines = append(lines, "would remove hearth authorized_keys block from "+p)
			}
		}
	}

	script := identityScript(home)
	for _, rc := range rcFiles() {
		if b, err := os.ReadFile(rc); err == nil {
			if _, _, ok := findRCBlock(string(b), script); ok {
				lines = append(lines, "would remove hearth identity rc block from "+rc)
			}
		}
	}

	if creds := loadTempCreds(home); len(creds) > 0 {
		lines = append(lines, fmt.Sprintf("would delete %d temporary credential(s)", len(creds)))
	}

	if st := mcpcfg.LoadState(mcpStatePath(home)); len(st) > 0 {
		lines = append(lines, fmt.Sprintf("would remove %d Hearth-managed MCP registration(s)", len(st)))
	}

	var manifest library.Manifest
	if err := loadJSON(RenderManifest(home), &manifest); err == nil && len(manifest.Entries) > 0 {
		lines = append(lines, fmt.Sprintf("would unrender %d Hearth-managed skill/agent file(s) (edited files kept)", len(manifest.Entries)))
	}

	if userHome != "" {
		sshCfg := filepath.Join(userHome, ".ssh", "config")
		if b, err := os.ReadFile(sshCfg); err == nil {
			text := string(b)
			if i := strings.Index(text, SSHConfigBegin); i >= 0 && strings.Index(text, SSHConfigEnd) > i {
				lines = append(lines, "would remove hearth block from "+sshCfg)
			}
		}
		sshKeyDir := filepath.Join(userHome, ".ssh", "hearth", sha(home)[:12])
		if fileExists(sshKeyDir) {
			lines = append(lines, "would remove hearth ssh keys at "+sshKeyDir)
		}
	}

	if cfg, err := readConfig(home); err == nil && cfg != nil && cfg.KeychainID != "" {
		lines = append(lines, "would remove Keychain login")
	}

	owned := make(map[string]bool, len(decommissionFiles))
	var existing []string
	for _, f := range decommissionFiles {
		owned[f] = true
		p := filepath.Join(home, f)
		if fileExists(p) {
			existing = append(existing, p)
		}
	}
	sort.Strings(existing)
	for _, p := range existing {
		lines = append(lines, "would remove "+p)
	}

	if entries, err := os.ReadDir(home); err == nil {
		var kept []string
		for _, e := range entries {
			if !owned[e.Name()] {
				kept = append(kept, filepath.Join(home, e.Name()))
			}
		}
		sort.Strings(kept)
		for _, p := range kept {
			lines = append(lines, "would keep (not managed by hearth): "+p)
		}
	}
	return lines, nil
}

func readRegularNoFollow(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return io.ReadAll(f)
}

func stripSSHConfig() error {
	h, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(h) == "" {
		return errors.New("cannot determine home directory")
	}
	path := filepath.Join(h, ".ssh", "config")
	target, perm, ok, err := resolveSafeUserFile(path, h)
	if err != nil || !ok {
		return err
	}
	b, err := readRegularNoFollow(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	text := string(b)
	i := strings.Index(text, SSHConfigBegin)
	j := strings.Index(text, SSHConfigEnd)
	if i < 0 || j < i {
		return nil
	}
	text = text[:i] + strings.TrimPrefix(text[j+len(SSHConfigEnd):], "\n")
	if cur, err := os.Lstat(target); err != nil || !cur.Mode().IsRegular() {
		return fmt.Errorf("refusing to edit %s: file changed before write", path)
	}
	return writeFileAtomic(target, []byte(text), perm)
}

// resolveSafeUserFile checks path under userHome without following symlinks
// outside userHome. For a regular file it returns (path, perm, true, nil); for
// an in-home symlink to a regular file it returns the resolved target so an
// atomic rename updates the target while preserving the symlink itself.
func resolveSafeUserFile(path, userHome string) (string, os.FileMode, bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		if !fi.Mode().IsRegular() {
			return "", 0, false, nil
		}
		return path, fi.Mode().Perm(), true, nil
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", 0, false, fmt.Errorf("refusing to edit %s: unreadable symlink (%w)", path, err)
	}
	tfi, err := os.Lstat(resolved)
	if err != nil {
		return "", 0, false, err
	}
	if !tfi.Mode().IsRegular() {
		return "", 0, false, fmt.Errorf("refusing to edit %s: symlink target is not a regular file", path)
	}
	resolvedHome := filepath.Clean(userHome)
	if rh, err := filepath.EvalSymlinks(userHome); err == nil {
		resolvedHome = filepath.Clean(rh)
	}
	rel, err := filepath.Rel(resolvedHome, filepath.Clean(resolved))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", 0, false, fmt.Errorf("refusing to edit %s: symlink points outside home directory", path)
	}
	return resolved, tfi.Mode().Perm(), true, nil
}

// Uninstall removes Hearth from this machine: it stops the daemon, revokes
// this device on the server (so the login no longer authorizes anything),
// then runs Decommission to take out everything Hearth set up locally and
// delete its home. Only files Hearth recorded as its own are touched; files
// the user edited, backups, other machines' homes and other accounts are
// left alone. It returns one line per step; a step that failed is reported
// in the lines and joined into the returned error, so callers can show a
// partial cleanup.
func Uninstall(home string) ([]string, error) {
	return UninstallWithOptions(home, UninstallOptions{})
}

// UninstallWithOptions performs Uninstall with optional behavior such as
// preserving local Hearth data and configuration (--keep-data).
func UninstallWithOptions(home string, opts UninstallOptions) ([]string, error) {
	var status []string
	var errs []error

	if err := ValidateUninstallHome(home); err != nil {
		return nil, err
	}
	home = filepath.Clean(home)

	// Stop the daemon before its files (daemon.pid, daemon.lock) are deleted,
	// so a running daemon is not left orphaned holding a deleted lock.
	if pid := DaemonPID(home); pid != 0 {
		if err := StopDaemon(home, 30*time.Second); err != nil {
			errs = append(errs, fmt.Errorf("stop daemon: %w", err))
			status = append(status, "daemon: "+err.Error())
		} else {
			status = append(status, "daemon stopped")
		}
	} else {
		status = append(status, "daemon not running")
	}

	if opts.KeepData {
		if SSHDActive(home) {
			if err := StopSSHD(home); err != nil {
				errs = append(errs, fmt.Errorf("stop hearth sshd: %w", err))
				status = append(status, "stop hearth sshd: "+err.Error())
			} else {
				status = append(status, "stopped hearth sshd")
			}
		}
		status = append(status, "kept local Hearth data and configuration in "+home)
		return status, errors.Join(errs...)
	}

	// Revoke the device while the login still exists; Decommission removes it.
	cfg, cfgErr := readConfig(home)
	switch {
	case errors.Is(cfgErr, ErrNotLoggedIn):
		status = append(status, "No local login. Remote device authorization was not checked.")
	case cfgErr != nil:
		errs = append(errs, cfgErr)
		status = append(status, "login config: "+cfgErr.Error())
	default:
		if revErr := revokeLogin(home, cfg); revErr == nil || IsDeviceRemoved(revErr) {
			status = append(status, "Remote device "+cfg.DeviceID+": revoked.")
		} else {
			status = append(status, "Remote revocation unconfirmed. From another signed-in device run: hearth device revoke "+cfg.DeviceID)
			errs = append(errs, revErr)
		}
	}

	done, err := Decommission(home)
	status = append(status, done...)
	if err != nil {
		errs = append(errs, err)
	}
	return status, errors.Join(errs...)
}

// checkHomeRemovable refuses to remove a Hearth home that belongs to another
// machine. On a disk several machines mount, a workspace's .hearth belongs to
// the machine that logged in there first; every other machine keeps its own
// home under hosts/<host>. Removing another machine's home would erase its
// login and state, so an explicit HEARTH_HOME pointing there is refused.
func checkHomeRemovable(home string) error {
	if WorkspaceOf(home) == "" {
		return nil
	}
	if homeOfThisHost(home) {
		return nil
	}
	if cfg, err := readConfig(home); err == nil {
		return fmt.Errorf("refusing to uninstall %s: it is device %s's Hearth state on this shared workspace (this machine keeps its own under hosts/%s)", home, cfg.DeviceName, hostKey())
	}
	return fmt.Errorf("refusing to uninstall %s: it is another machine's Hearth state on this shared workspace", home)
}
