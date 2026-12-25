// Package client implements the hearth CLI side: login, the encrypted
// session sync engine and restore.
package client

import (
	"github.com/hearth-project/hearth-cli/internal/paths"

	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

var (
	implicitWorkspaceFallbackDisabled atomic.Bool
	explicitHomeEnvSet                atomic.Bool
)

// SetImplicitWorkspaceFallback enables or disables falling back to a verified
// local workspace login when HEARTH_HOME is unset, cwd is outside any workspace,
// and ~/.hearth has no login.
func SetImplicitWorkspaceFallback(enabled bool) {
	implicitWorkspaceFallbackDisabled.Store(!enabled)
}

func implicitWorkspaceFallbackAllowed() bool {
	return !implicitWorkspaceFallbackDisabled.Load()
}

// ExplicitHomeEnv reports whether HEARTH_HOME was already set in the environment
// before Activate ran (for example, by the user or by --workspace).
func ExplicitHomeEnv() bool {
	return explicitHomeEnvSet.Load()
}

// SetExplicitHomeEnv overrides the recorded explicit HEARTH_HOME state (tests).
func SetExplicitHomeEnv(explicit bool) {
	explicitHomeEnvSet.Store(explicit)
}

// Home returns the client state directory: $HEARTH_HOME, else the
// .hearth directory of the workspace containing the current directory
// (found like .git, so several people sharing one Unix account each get
// their own state), else ~/.hearth (falling back to a sole exclusive or
// HEARTH_USER-matched local workspace login when ~/.hearth is unlogged).
func Home() string {
	return HomeWithFallback(implicitWorkspaceFallbackAllowed())
}

// HomeWithFallback resolves the client state directory with explicit control
// over whether an unlogged ~/.hearth may fall back to a local workspace login.
func HomeWithFallback(allowFallback bool) string {
	if h := os.Getenv("HEARTH_HOME"); h != "" {
		return h
	}
	if !paths.WorkspaceDiscoveryDisabled() {
		if cwd, err := os.Getwd(); err == nil && !paths.ResolvesToTCCProtectedPath(cwd) {
			if ws := FindWorkspace(cwd); ws != "" {
				return WorkspaceHomeHere(ws)
			}
		}
	}
	def := DefaultHome()
	if fileExists(filepath.Join(def, "config.json")) {
		return def
	}
	if allowFallback && !paths.WorkspaceDiscoveryDisabled() {
		if fb := fallbackWorkspaceHome(); fb != "" {
			return fb
		}
	}
	return def
}

// workspaceMarker marks <workspace>/.hearth as a workspace's state dir.
const workspaceMarker = "workspace.json"

type workspaceFile struct {
	Path   string `json:"path"`
	Shared bool   `json:"shared,omitempty"`
}

// FindWorkspace walks up from dir to the nearest initialised workspace.
func FindWorkspace(dir string) string {
	d, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(d, ".hearth", workspaceMarker)); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
}

// InitWorkspace makes dir a workspace and returns its hearth home (the one
// of whoever asks, WorkspaceHomeHere).
func InitWorkspace(dir string) (string, error) {
	return InitWorkspaceHome(dir, "")
}

// InitWorkspaceHome makes dir a workspace with home as one of its homes
// ("" = WorkspaceHomeHere), and returns that home.
func InitWorkspaceHome(dir, home string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s is not a directory", abs)
	}
	base := filepath.Join(abs, ".hearth")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	// The marker FindWorkspace looks for, also when this machine's home is
	// another one (a shared disk where another machine owns <ws>/.hearth).
	var baseFile workspaceFile
	baseHasMarker := loadJSON(filepath.Join(base, workspaceMarker), &baseFile) == nil && baseFile.Path != ""
	if !baseHasMarker {
		if err := saveJSON(filepath.Join(base, workspaceMarker), workspaceFile{Path: abs}); err != nil {
			return "", err
		}
	}
	if home == "" {
		home = WorkspaceHomeHere(abs)
	} else if !InWorkspaceState(abs, home) {
		return "", fmt.Errorf("%s is not a home of workspace %s", home, abs)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	// The installer put the server CA into ~/.hearth before this workspace
	// existed: bring it along.
	if err := adoptCA(home); err != nil {
		return "", err
	}
	var homeFile workspaceFile
	_ = loadJSON(filepath.Join(home, workspaceMarker), &homeFile)
	shared := baseFile.Shared || homeFile.Shared || strings.Contains(filepath.ToSlash(filepath.Clean(home)), "/.hearth/users/")
	return home, saveJSON(filepath.Join(home, workspaceMarker), workspaceFile{Path: abs, Shared: shared})
}

// IsSharedWorkspace reports whether home belongs to a multi-user shared
// workspace (explicitly marked shared in workspace.json, located under
// <ws>/.hearth/users/, or sharing a workspace that has user subdirectories).
func IsSharedWorkspace(home string) bool {
	if home == "" {
		return false
	}
	clean := filepath.Clean(home)
	if strings.Contains(filepath.ToSlash(clean), "/.hearth/users/") {
		return true
	}
	var w workspaceFile
	if loadJSON(filepath.Join(clean, workspaceMarker), &w) != nil || w.Path == "" {
		return false
	}
	if w.Shared {
		return true
	}
	base := filepath.Join(w.Path, ".hearth")
	if filepath.Clean(base) != clean {
		var bw workspaceFile
		if loadJSON(filepath.Join(base, workspaceMarker), &bw) == nil && bw.Shared {
			return true
		}
	}
	if entries, err := os.ReadDir(filepath.Join(base, "users")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				return true
			}
		}
	}
	return false
}

// SetWorkspaceShared records whether an initialized workspace home is shared
// across multiple people on the same Unix account.
func SetWorkspaceShared(home string, shared bool) error {
	clean := filepath.Clean(home)
	var w workspaceFile
	if err := loadJSON(filepath.Join(clean, workspaceMarker), &w); err != nil {
		return err
	}
	if w.Path == "" {
		return fmt.Errorf("%s is not a workspace home", home)
	}
	w.Shared = shared
	if err := saveJSON(filepath.Join(clean, workspaceMarker), w); err != nil {
		return err
	}
	if shared {
		base := filepath.Join(w.Path, ".hearth")
		if filepath.Clean(base) != clean {
			var bw workspaceFile
			if loadJSON(filepath.Join(base, workspaceMarker), &bw) == nil && bw.Path != "" && !bw.Shared {
				bw.Shared = true
				_ = saveJSON(filepath.Join(base, workspaceMarker), bw)
			}
		}
	}
	return nil
}

// InitOnlyFile reports whether a file in a home is one InitWorkspace writes
// (so a home holding only those has no state of its own yet).
func InitOnlyFile(name string) bool { return name == workspaceMarker || name == "ca.pem" }

// OwnState returns the first entry of home that holds state of its own
// ("" when there is none): anything but init's files and empty
// directories, which commands such as `hearth mcp` create before a login.
func OwnState(home string) string {
	entries, _ := os.ReadDir(home)
	for _, en := range entries {
		if InitOnlyFile(en.Name()) {
			continue
		}
		if en.Name() == SetupStateFile && !fileExists(filepath.Join(home, "config.json")) {
			if ss := LoadSetupState(home); ss == nil || !ss.Done(SetupStageLogin) {
				continue
			}
		}
		if en.IsDir() && emptyTree(filepath.Join(home, en.Name())) {
			continue
		}
		return en.Name()
	}
	return ""
}

func emptyTree(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, en := range entries {
		if !en.IsDir() || !emptyTree(filepath.Join(dir, en.Name())) {
			return false
		}
	}
	return true
}

// MovableLogin returns the login of ~/.hearth when home is a workspace
// that is not logged in yet and holds no state of its own, so that
// `hearth init --move-login` can bring that login here. Whether that login
// is this person's is for the caller to judge: on a shared Unix account it
// may be someone else's.
func MovableLogin(home string) (*Config, bool) {
	def := DefaultHome()
	if filepath.Clean(def) == filepath.Clean(home) || WorkspaceOf(home) == "" {
		return nil, false
	}
	if _, err := LoadConfig(home); err == nil {
		return nil, false
	}
	cfg, err := LoadConfig(def)
	if err != nil || OwnState(home) != "" {
		return nil, false
	}
	return cfg, true
}

// WorkspaceOf returns the workspace a home belongs to ("" for ~/.hearth).
func WorkspaceOf(home string) string {
	var w workspaceFile
	if loadJSON(filepath.Join(home, workspaceMarker), &w) == nil {
		return w.Path
	}
	return ""
}

// Activate exports the environment every hearth process (and the
// daemon / MCP children it starts) should see: HEARTH_HOME,
// HEARTH_WORKSPACE and the configured agent homes (CODEX_HOME, ...),
// without overriding values the user already set.
func Activate() string {
	return ActivateWithFallback(implicitWorkspaceFallbackAllowed())
}

// ActivateWithFallback is Activate with explicit control over whether an
// unlogged ~/.hearth may fall back to a local workspace login.
func ActivateWithFallback(allowFallback bool) string {
	explicitHomeEnvSet.Store(strings.TrimSpace(os.Getenv("HEARTH_HOME")) != "")
	home := HomeWithFallback(allowFallback)
	os.Setenv("HEARTH_HOME", home)
	if ws := WorkspaceOf(home); ws != "" && os.Getenv("HEARTH_WORKSPACE") == "" {
		os.Setenv("HEARTH_WORKSPACE", ws)
	}
	// Otherwise the working directory of this kind of machine, if a
	// profile (library/machines.toml) defines one.
	if os.Getenv("HEARTH_WORKSPACE") == "" && !paths.WorkspaceDiscoveryDisabled() {
		if ws := profileWorkspace(home); ws != "" && (WorkspaceOf(home) != "" || !paths.ResolvesToTCCProtectedPath(ws)) {
			os.Setenv("HEARTH_WORKSPACE", ws)
			os.Setenv("HEARTH_WORKSPACE_FROM_PROFILE", "1")
		}
	}
	if WorkspaceOf(home) != "" {
		// A shared account: the CODEX_HOME this process inherited may come
		// from another person's rc lines. Hearth works on this person's
		// agent homes (configured, else the defaults).
		for v, p := range agentHomeExports(home) {
			os.Setenv(v, p)
		}
		return home
	}
	for agent, p := range AgentHomes(home) {
		if v, ok := agentHomeEnv[agent]; ok && os.Getenv(v) == "" {
			os.Setenv(v, paths.Expand(p))
		}
	}
	return home
}

// Config is the per-machine login state.
type Config struct {
	Server      string   `json:"server"`
	Email       string   `json:"email"`
	DeviceID    string   `json:"device_id"`
	DeviceName  string   `json:"device_name"`
	KeychainID  string   `json:"keychain_id,omitempty"`
	Token       string   `json:"token,omitempty"`
	ExpiresAt   int64    `json:"expires_at"`
	Scope       string   `json:"scope,omitempty"`
	Ephemeral   bool     `json:"ephemeral,omitempty"`
	IdleTTLSecs int      `json:"idle_ttl_secs,omitempty"`
	Alias       string   `json:"alias,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// IsWorker reports whether this device is a vault-less worker-scoped device.
func (c *Config) IsWorker() bool { return c != nil && c.Scope == api.ScopeWorker }

// ErrNotLoggedIn is returned when no config or vault key exists.
var ErrNotLoggedIn = errors.New("not logged in on this machine: run `hearth setup` (or ask your agent: \"用 hearth\")")

// writeFileAtomic writes data with mode perm via temp file + rename.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func loadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func jsonIndent(v any) ([]byte, error) { return json.MarshalIndent(v, "", "  ") }

func saveJSON(path string, v any) error {
	b, err := jsonIndent(v)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b, 0o600)
}

// LoadConfig reads config.json.
func LoadConfig(home string) (*Config, error) {
	c, err := readConfig(home)
	if err != nil {
		return nil, err
	}
	if c.KeychainID != "" {
		s, err := keychainLogin(c)
		if err != nil {
			return nil, err
		}
		c.Token = s.Token
	}
	return c, nil
}

func readConfig(home string) (*Config, error) {
	var c Config
	if err := loadJSON(filepath.Join(home, "config.json"), &c); err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotLoggedIn
		}
		return nil, err
	}
	return &c, nil
}

// SaveConfig writes config.json with 0600 permissions.
func SaveConfig(home string, c *Config) error {
	disk := *c
	if disk.KeychainID != "" {
		disk.Token = ""
	}
	if err := saveJSON(filepath.Join(home, "config.json"), disk); err != nil {
		return err
	}
	if !c.Ephemeral && !c.IsWorker() {
		claimHost(home)
		if WorkspaceOf(home) != "" {
			RememberSetupWorkspace(home, c)
		}
	}
	return nil
}

// The decrypted vault key is cached locally (0600) so the daemon can run
// without the password. Anyone with root on this machine can read it; see
// the threat model in the design doc (section 5.3).
func saveVaultKey(home string, key []byte) error {
	return writeFileAtomic(filepath.Join(home, "vault.key"), []byte(base64.StdEncoding.EncodeToString(key)), 0o600)
}

// LoadVault opens the cached vault key.
func LoadVault(home string) (*crypto.Vault, error) {
	if c, err := readConfig(home); err == nil {
		if c.IsWorker() {
			return nil, ErrWorkerScope
		}
		if c.KeychainID != "" {
			s, err := keychainLogin(c)
			if err != nil {
				return nil, err
			}
			return crypto.OpenVault(s.Key)
		}
	}
	return loadFileVault(home)
}

func loadFileVault(home string) (*crypto.Vault, error) {
	b, err := os.ReadFile(filepath.Join(home, "vault.key"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotLoggedIn
		}
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(string(b))
	if err != nil {
		return nil, fmt.Errorf("corrupt vault.key: %w", err)
	}
	return crypto.OpenVault(key)
}
