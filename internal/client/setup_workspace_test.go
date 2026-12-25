package client

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupWorkspaces(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const server = "https://hearth.example.org"
	const email = "user@example.org"
	rc := filepath.Join(h, ".bashrc")
	// The shared base belongs to a different host. Both identity scripts can
	// appear in the same shell file. Only the current host's login qualifies.
	ws := t.TempDir()
	base := filepath.Join(ws, ".hearth")
	if _, err := InitWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	other := &Config{DeviceID: "other", DeviceName: "elsewhere", Email: email, Server: server}
	if err := SaveConfig(base, other); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, hostMarker), []byte("elsewhere\n"), 0600); err != nil {
		t.Fatal(err)
	}
	own, err := InitWorkspace(ws)
	if err != nil || own == base {
		t.Fatalf("host home: %q %v", own, err)
	}
	cfg := &Config{DeviceID: "mine", DeviceName: "custom-name", Email: email, Server: server}
	if err := SaveConfig(own, cfg); err != nil {
		t.Fatal(err)
	}
	for _, home := range []string{base, own} {
		if _, err := installRC(rc, identityScript(home)); err != nil {
			t.Fatal(err)
		}
	}
	check := func() {
		t.Helper()
		ms := SetupWorkspaces(server+"/", "User@example.org")
		if len(ms) != 1 || ms[0].Home != own || ms[0].Workspace != ws || ms[0].Config.DeviceID != "mine" {
			t.Fatal("wrong workspace match")
		}
		if len(SetupWorkspaces("https://other.example.org", email))+len(SetupWorkspaces(server, "other@example.org")) != 0 {
			t.Fatal("cross-account or cross-server match")
		}
	}
	check() // an old installation, with only rc markers
	RememberSetupWorkspace(own, cfg)
	check() // both hints identify the same device
	if err := os.Remove(rc); err != nil {
		t.Fatal(err)
	}
	check() // SSH and identity blocks are not required for future installs
	if err := os.Remove(filepath.Join(own, "config.json")); err != nil {
		t.Fatal(err)
	}
	if len(SetupWorkspaces(server, email)) != 0 {
		t.Fatal("stale hint matched")
	}
}

// Switching away from another person's ~/.hearth drops the agent homes
// Activate exported from it, and keeps the ones the user set.
func TestLeaveHome(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	other := DefaultHome()
	if err := SetAgentHome(other, "codex", filepath.Join(h, "colleague-codex")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "/mine/claude")
	t.Setenv("HEARTH_WORKSPACE", "/colleague/ws")
	t.Setenv("HEARTH_WORKSPACE_FROM_PROFILE", "1")
	os.Unsetenv("CODEX_HOME")
	t.Setenv("HEARTH_HOME", other)
	Activate()
	if os.Getenv("CODEX_HOME") != filepath.Join(h, "colleague-codex") {
		t.Fatalf("Activate did not export the colleague's codex home: %q", os.Getenv("CODEX_HOME"))
	}
	LeaveHome(other)
	if v := os.Getenv("CODEX_HOME"); v != "" {
		t.Fatalf("CODEX_HOME kept: %q", v)
	}
	if os.Getenv("HEARTH_WORKSPACE") != "" || os.Getenv("HEARTH_WORKSPACE_FROM_PROFILE") != "" {
		t.Fatal("profile workspace kept")
	}
	if os.Getenv("CLAUDE_CONFIG_DIR") != "/mine/claude" {
		t.Fatal("the user's own setting removed")
	}
}

// One workspace directory several people use on one machine: the first
// keeps <ws>/.hearth, each other person gets <ws>/.hearth/users/<email>,
// and HEARTH_USER picks whose home a command uses.
func TestWorkspaceHomesPerPerson(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HEARTH_USER", "")
	ws := t.TempDir()
	base, err := InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	login := func(home, email string) {
		t.Helper()
		if err := SaveConfig(home, &Config{Server: "https://h.example.org", Email: email, DeviceID: email, DeviceName: hostname()}); err != nil {
			t.Fatal(err)
		}
	}
	login(base, "a@example.org")
	if got := WorkspaceHomeFor(ws, "A@example.org"); got != base {
		t.Fatalf("a's home: %s", got)
	}
	bHome := WorkspaceHomeFor(ws, "b@example.org")
	if bHome != filepath.Join(ws, ".hearth", "users", "b@example.org") {
		t.Fatalf("b's new home: %s", bHome)
	}
	if h, err := InitWorkspaceHome(ws, bHome); err != nil || h != bHome || WorkspaceOf(bHome) != ws {
		t.Fatalf("init b: %s %v", h, err)
	}
	login(bHome, "b@example.org")
	if _, err := InitWorkspaceHome(ws, t.TempDir()); err == nil {
		t.Fatal("a home outside the workspace accepted")
	}
	if got := WorkspacePeople(ws); len(got) != 2 || got[0] != "a@example.org" || got[1] != "b@example.org" {
		t.Fatalf("people: %v", got)
	}
	if WorkspaceHomeHere(ws) != base {
		t.Fatal("without HEARTH_USER the first person's home")
	}
	t.Setenv("HEARTH_USER", "b@example.org")
	if WorkspaceHomeHere(ws) != bHome {
		t.Fatal("HEARTH_USER not honoured")
	}
	t.Setenv("HEARTH_USER", "")
	// A third person's login moved in (setup's workspace prompt).
	from := filepath.Join(t.TempDir(), ".hearth")
	login(from, "c@example.org")
	cHome, err := MoveHome(from, ws)
	if err != nil || cHome != filepath.Join(ws, ".hearth", "users", "c@example.org") || WorkspaceOf(cHome) != ws {
		t.Fatalf("move c: %s %v", cHome, err)
	}
	if cfg, err := LoadConfig(base); err != nil || cfg.Email != "a@example.org" {
		t.Fatal("a's login touched")
	}
	for _, h := range []string{base, bHome, cHome} {
		if !InWorkspaceState(ws, h) {
			t.Fatalf("%s not in the workspace state", h)
		}
	}
	if InWorkspaceState(ws, filepath.Join(ws, ".hearthx")) {
		t.Fatal("InWorkspaceState")
	}
}

func TestLocalWorkspaceLoginsAndDiagnoseNotLoggedIn(t *testing.T) {
	homeRoot := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	// Without any workspace login, DiagnoseNotLoggedIn returns ErrNotLoggedIn untouched.
	if got := DiagnoseNotLoggedIn(DefaultHome(), ErrNotLoggedIn); got != ErrNotLoggedIn {
		t.Fatalf("expected bare ErrNotLoggedIn, got %v", got)
	}

	ws := t.TempDir()
	wsHome, err := InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{DeviceID: "dev1", DeviceName: hostname(), Email: "alice@example.org", Server: "https://h.example.org"}
	if err := SaveConfig(wsHome, cfg); err != nil {
		t.Fatal(err)
	}
	RememberSetupWorkspace(wsHome, cfg)

	logins := LocalWorkspaceLogins()
	if len(logins) != 1 || logins[0].Home != wsHome || logins[0].Workspace != ws {
		t.Fatalf("LocalWorkspaceLogins: got %+v", logins)
	}

	diag := DiagnoseNotLoggedIn(DefaultHome(), ErrNotLoggedIn)
	if !errors.Is(diag, ErrNotLoggedIn) {
		t.Fatalf("diagnosed error must still wrap ErrNotLoggedIn: %v", diag)
	}
	msg := diag.Error()
	for _, want := range []string{ws, "alice@example.org", "--workspace", "HEARTH_HOME=" + wsHome} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected %q in diagnostic:\n%s", want, msg)
		}
	}

	// Explicit non-default home should not be rewritten with unrelated hints.
	otherHome := filepath.Join(t.TempDir(), ".hearth")
	if got := DiagnoseNotLoggedIn(otherHome, ErrNotLoggedIn); got != ErrNotLoggedIn {
		t.Fatalf("non-default home should stay bare ErrNotLoggedIn, got %v", got)
	}
}

func TestHomeExclusiveWorkspaceFallback(t *testing.T) {
	homeRoot := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(homeRoot, ".cache"))
	t.Setenv("HEARTH_HOME", "")
	t.Setenv("HEARTH_WORKSPACE", "")
	t.Setenv("HEARTH_USER", "")
	t.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "")

	ws := filepath.Join(homeRoot, "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	wsHome, err := InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	aliceCfg := &Config{DeviceID: "dev-a", DeviceName: hostname(), Email: "alice@example.com", Server: "https://h.example.com"}
	if err := SaveConfig(wsHome, aliceCfg); err != nil {
		t.Fatal(err)
	}

	// 1. From outside any workspace, sole exclusive login resolves automatically.
	t.Chdir(homeRoot)
	if got := Home(); got != wsHome {
		t.Fatalf("Home() from $HOME = %q, want %q", got, wsHome)
	}
	if got := HomeFor(homeRoot); got != wsHome {
		t.Fatalf("HomeFor($HOME) = %q, want %q", got, wsHome)
	}
	if got := HomeWithFallback(false); got != DefaultHome() {
		t.Fatalf("HomeWithFallback(false) = %q, want %q", got, DefaultHome())
	}

	// 2. XDG_CACHE_HOME drift still finds hints stored in $HOME/.cache.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if got := Home(); got != wsHome {
		t.Fatalf("Home() with drifted XDG_CACHE_HOME = %q, want %q", got, wsHome)
	}
	t.Setenv("XDG_CACHE_HOME", filepath.Join(homeRoot, ".cache"))

	// 3. HEARTH_NO_WORKSPACE_DISCOVERY disables fallback (TCC guard).
	t.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "1")
	if got := Home(); got != DefaultHome() {
		t.Fatalf("Home() with HEARTH_NO_WORKSPACE_DISCOVERY=1 = %q, want %q", got, DefaultHome())
	}
	if got := HomeFor(homeRoot); got != DefaultHome() {
		t.Fatalf("HomeFor() with HEARTH_NO_WORKSPACE_DISCOVERY=1 = %q, want %q", got, DefaultHome())
	}
	t.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "")

	// 4. Explicit FindWorkspace(cwd) beats fallback (a newly initialized colleague workspace).
	wsBob := filepath.Join(homeRoot, "bob")
	if err := os.MkdirAll(wsBob, 0o755); err != nil {
		t.Fatal(err)
	}
	bobHome, err := InitWorkspace(wsBob)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(wsBob)
	if got := Home(); got != bobHome {
		t.Fatalf("Home() inside unlogged wsBob = %q, want %q", got, bobHome)
	}
	t.Chdir(homeRoot)

	// 5. Marking workspace shared disables unset-HEARTH_USER fallback, while HEARTH_USER still matches.
	if err := SetWorkspaceShared(wsHome, true); err != nil {
		t.Fatal(err)
	}
	if !IsSharedWorkspace(wsHome) {
		t.Fatal("expected IsSharedWorkspace=true after SetWorkspaceShared(true)")
	}
	if got := Home(); got != DefaultHome() {
		t.Fatalf("Home() with Shared=true and unset HEARTH_USER = %q, want %q", got, DefaultHome())
	}
	t.Setenv("HEARTH_USER", "alice@example.com")
	if got := Home(); got != wsHome {
		t.Fatalf("Home() with Shared=true and matching HEARTH_USER = %q, want %q", got, wsHome)
	}
	t.Setenv("HEARTH_USER", "bob@example.com")
	if got := Home(); got != DefaultHome() {
		t.Fatalf("Home() with non-matching HEARTH_USER = %q, want %q", got, DefaultHome())
	}
	t.Setenv("HEARTH_USER", "")
	if err := SetWorkspaceShared(wsHome, false); err != nil {
		t.Fatal(err)
	}

	// 6. Second workspace login disables unset-HEARTH_USER fallback; HEARTH_USER selects per user.
	bobCfg := &Config{DeviceID: "dev-b", DeviceName: hostname(), Email: "bob@example.com", Server: "https://h.example.com"}
	if err := SaveConfig(bobHome, bobCfg); err != nil {
		t.Fatal(err)
	}
	if got := Home(); got != DefaultHome() {
		t.Fatalf("Home() with 2 workspace logins and unset HEARTH_USER = %q, want %q", got, DefaultHome())
	}
	t.Setenv("HEARTH_USER", "alice@example.com")
	if got := Home(); got != wsHome {
		t.Fatalf("Home() with HEARTH_USER=alice = %q, want %q", got, wsHome)
	}
	t.Setenv("HEARTH_USER", "bob@example.com")
	if got := Home(); got != bobHome {
		t.Fatalf("Home() with HEARTH_USER=bob = %q, want %q", got, bobHome)
	}
	if got := HomeFor(homeRoot); got != bobHome {
		t.Fatalf("HomeFor() with HEARTH_USER=bob = %q, want %q", got, bobHome)
	}
}
