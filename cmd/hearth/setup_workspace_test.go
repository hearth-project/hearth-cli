package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
)

// Stop before any sign-in: the fixture has only workspace metadata and no
// vault. This exercises setup's actual home selection without a live server.
func TestSetupSharedAccountSelection(t *testing.T) {
	const server = "https://hearth.example.org"
	const first, second = "alex@example.org", "sam@example.org"
	for _, tc := range []struct {
		name       string
		args       []string
		wantErr    string
		wantSecond bool
	}{
		{"generic unattended", []string{"--yes"}, "pass --email", false},
		{"one-time cannot register", []string{"--email", second, "--token", "test-only", "--new"}, "cannot be combined", false},
		{"incomplete one-time", []string{"--token", "test-only"}, "requires --email", false},
		{"one-time in inherited shell", []string{"--email", second, "--token", "test-only"}, "cannot reuse login", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			t.Setenv("HEARTH_INSTALL_TOKEN", "")
			t.Setenv("HEARTH_USER", "")
			ws := t.TempDir()
			t.Chdir(ws)
			ws, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			for _, email := range []string{first, second} {
				home, err := client.InitWorkspaceHome(ws, client.WorkspaceHomeFor(ws, email))
				if err != nil {
					t.Fatal(err)
				}
				if err := client.SaveConfig(home, &client.Config{Email: email, Server: server, DeviceID: email}); err != nil {
					t.Fatal(err)
				}
			}
			primary := client.WorkspaceHome(ws)
			t.Setenv("HEARTH_HOME", primary)
			t.Setenv("HEARTH_WORKSPACE", ws)
			for _, key := range []string{"HEARTH_WORKSPACE_FROM_PROFILE", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "AGY_HOME"} {
				t.Setenv(key, "")
			}
			cmd := setupCmd()
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs(append([]string{"--server", server}, tc.args...))
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("unexpected result: %v", err)
			}
			want := primary
			if tc.wantSecond {
				want = client.WorkspaceHomeFor(ws, second)
			}
			if got := client.Home(); got != want {
				t.Fatalf("got home %q, want %q", got, want)
			}
			if cfg, err := client.LoadConfig(primary); err != nil || cfg.Email != first {
				t.Fatal("first login changed")
			}
		})
	}
}

func TestExistingSetupWorkspaceDoesNotGuess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const server, email = "https://hearth.example.org", "user@example.org"
	add := func(id string) string {
		ws := t.TempDir()
		home, err := client.InitWorkspace(ws)
		if err != nil {
			t.Fatal(err)
		}
		cfg := &client.Config{Server: server, Email: email, DeviceID: id}
		if err := client.SaveConfig(home, cfg); err != nil {
			t.Fatal(err)
		}
		client.RememberSetupWorkspace(home, cfg)
		return ws
	}
	ws := add("one")
	for _, tc := range []struct{ defaultLogin, proof bool }{{false, false}, {true, true}} {
		if got, err := existingSetupWorkspace(server, email, tc.defaultLogin, tc.proof, nil); got != nil || err == nil || !strings.Contains(err.Error(), ws) || !strings.Contains(err.Error(), "--workspace") {
			t.Fatalf("expected workspace choice; got %v", err)
		}
	}
	if got, err := existingSetupWorkspace(server, email, false, true, nil); err != nil || got == nil || got.Workspace != ws {
		t.Fatalf("single proven candidate: %v", err)
	}
	// With both the old workspace and the default login, the user may choose
	// the workspace in place. Blank input must never pick either identity.
	for _, tc := range []struct{ input, want string }{{"1", ws}, {"2", ""}, {"", "invalid"}} {
		m, err := existingSetupWorkspace(server, email, true, true, func(options []string) (string, bool) {
			if len(options) != 2 || !strings.Contains(options[0], ws) || !strings.Contains(options[1], "current home") {
				t.Fatal("unexpected workspace choices")
			}
			return tc.input, true
		})
		if tc.want == "invalid" {
			if err == nil || m != nil {
				t.Fatal("selected a workspace without confirmation")
			}
		} else if err != nil || m == nil || m.Workspace != tc.want {
			t.Fatal("did not honor workspace selection")
		}
	}
	ws2 := add("two")
	if got, err := existingSetupWorkspace(server, email, false, true, nil); got != nil || err == nil || !strings.Contains(err.Error(), ws) || !strings.Contains(err.Error(), ws2) {
		t.Fatalf("expected both workspaces; got %v", err)
	}
	if _, err := os.Stat(filepath.Join(client.DefaultHome(), "config.json")); !os.IsNotExist(err) {
		t.Fatal("discovery created a login")
	}
}

// A legacy workspace without a discovery hint can still be chosen manually.
// If it is occupied, setup must stop rather than start sync in the fallback home.
func TestMoveSetupHomeRefusesOccupiedWorkspace(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("HEARTH_HOME", filepath.Join(h, ".hearth"))
	ws := t.TempDir()
	existing, err := client.InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SaveConfig(existing, &client.Config{DeviceID: "original"}); err != nil {
		t.Fatal(err)
	}
	if got, err := moveSetupHome(&setupOut{}, client.DefaultHome(), h, ws, ""); got != "" || err == nil || !strings.Contains(err.Error(), "before starting background sync") {
		t.Fatalf("unexpected fallback: %q, %v", got, err)
	}
	if cfg, err := client.LoadConfig(existing); err != nil || cfg.DeviceID != "original" {
		t.Fatal("existing login changed")
	}
}

// On a shared Unix account ~/.hearth may be another person's login. A new
// login made in a temporary home must move into a directory of its own;
// without a terminal to ask, setup says to pass --workspace.
func TestSetupWorkspaceMustMoveOutOfSharedHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HEARTH_WORKSPACE", "")
	staging, err := client.NewSetupHome()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(staging) != filepath.Dir(client.DefaultHome()) || staging == client.DefaultHome() {
		t.Fatalf("setup home %s", staging)
	}
	out := newSetupOut()
	defer out.close(nil)
	cfg := &client.Config{Email: "a.b+c@example.org"}
	if _, err := chooseSetupWorkspace(out, staging, cfg, nil, true); err == nil || !strings.Contains(err.Error(), "--workspace") {
		t.Fatalf("no terminal: %v", err)
	}
	if got, err := chooseSetupWorkspace(out, staging, cfg, nil, false); err != nil || got != staging {
		t.Fatalf("ordinary login without a terminal stays: %q %v", got, err)
	}
	for in, want := range map[string]string{"a.b+c@example.org": "a.b-c", "@x": "hearth-workspace", "..@x": "hearth-workspace"} {
		if got := setupUserName(in); got != want {
			t.Errorf("setupUserName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChooseSetupWorkspaceSingleUserAndPVCTakeover(t *testing.T) {
	homeRoot := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HEARTH_WORKSPACE", "")
	t.Setenv("HEARTH_WORKSPACE_FROM_PROFILE", "")

	defHome := client.DefaultHome()
	if err := client.SaveConfig(defHome, &client.Config{
		Server: "https://hearth.example.org", Email: "alice@example.com", DeviceID: "new-dev",
	}); err != nil {
		t.Fatal(err)
	}
	out := newSetupOut()
	defer out.close(nil)
	cfg, _ := client.LoadConfig(defHome)

	// 1. Fresh single-user setup (mustMove=false, prev=nil) stays in ~/.hearth without prompting.
	got, err := chooseSetupWorkspace(out, defHome, cfg, nil, false)
	if err != nil || got != defHome {
		t.Fatalf("fresh single-user chooseSetupWorkspace = %q, %v; want %q", got, err, defHome)
	}

	// 2. Takeover when previous device's workspace has NO surviving .hearth on disk stays in ~/.hearth.
	emptyWS := filepath.Join(homeRoot, "empty-ws")
	if err := os.MkdirAll(emptyWS, 0o755); err != nil {
		t.Fatal(err)
	}
	prevNoPVC := &takenOver{old: api.Device{
		ID:      "old-dev",
		Machine: map[string]any{"workspace": emptyWS},
	}}
	got, err = chooseSetupWorkspace(out, defHome, cfg, prevNoPVC, false)
	if err != nil || got != defHome {
		t.Fatalf("takeover without surviving .hearth = %q, %v; want %q", got, err, defHome)
	}

	// 3. Takeover when previous device's workspace HAS surviving .hearth on disk (PVC) reuses it.
	pvcWS := filepath.Join(homeRoot, "pvc-ws")
	pvcHearth := filepath.Join(pvcWS, ".hearth")
	if err := os.MkdirAll(filepath.Join(pvcHearth, "library"), 0o700); err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	if err := client.SaveConfig(pvcHearth, &client.Config{
		Server: "https://hearth.example.org", Email: "alice@example.com", DeviceID: "old-pvc", DeviceName: host,
	}); err != nil {
		t.Fatal(err)
	}
	prevPVC := &takenOver{old: api.Device{
		ID:      "old-pvc",
		Machine: map[string]any{"workspace": pvcWS},
	}}
	got, err = chooseSetupWorkspace(out, defHome, cfg, prevPVC, false)
	if err != nil || got != pvcHearth {
		t.Fatalf("takeover with surviving PVC .hearth = %q, %v; want %q", got, err, pvcHearth)
	}
	if client.IsSharedWorkspace(got) {
		t.Fatal("single-user PVC takeover should not mark workspace shared")
	}

	// 4. mustMove=true takeover marks the moved workspace Shared=true.
	staging, err := client.NewSetupHome()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staging)
	if err := client.SaveConfig(staging, &client.Config{
		Server: "https://hearth.example.org", Email: "bob@example.com", DeviceID: "bob-dev",
	}); err != nil {
		t.Fatal(err)
	}
	bobWS := filepath.Join(homeRoot, "bob-ws")
	if err := os.MkdirAll(bobWS, 0o755); err != nil {
		t.Fatal(err)
	}
	prevShared := &takenOver{old: api.Device{
		ID:      "old-bob",
		Machine: map[string]any{"workspace": bobWS},
	}}
	got, err = chooseSetupWorkspace(out, staging, &client.Config{Email: "bob@example.com"}, prevShared, true)
	if err != nil || filepath.Clean(got) != filepath.Clean(filepath.Join(bobWS, ".hearth")) {
		t.Fatalf("mustMove=true takeover = %q, %v", got, err)
	}
	if !client.IsSharedWorkspace(got) {
		t.Fatal("mustMove=true must mark workspace Shared=true")
	}
}

func TestSetupSharedFlagAndSecondUserAuthGuard(t *testing.T) {
	homeRoot := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HEARTH_HOME", "")
	t.Setenv("HEARTH_WORKSPACE", "")
	t.Setenv("HEARTH_USER", "")
	t.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")

	// 1. `hearth init --shared <dir>` creates a shared workspace (no $HOME fallback).
	sharedDir := filepath.Join(homeRoot, "shared-ws")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(homeRoot)
	root := rootCommand()
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"init", "--shared", sharedDir})
	if err := root.Execute(); err != nil {
		t.Fatalf("hearth init --shared: %v", err)
	}
	sharedHome := filepath.Join(sharedDir, ".hearth")
	if !client.IsSharedWorkspace(sharedHome) {
		t.Fatal("hearth init --shared did not mark workspace Shared=true")
	}

	// 2. `hearth setup --shared` non-TTY outside any workspace fails before login.
	t.Setenv("HEARTH_HOME", "")
	t.Setenv("HEARTH_WORKSPACE", "")
	root = rootCommand()
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"setup", "--shared", "--server", "https://hearth.example.org"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "--shared requires --workspace") {
		t.Fatalf("hearth setup --shared non-TTY: got %v", err)
	}

	// 3. Shared-root 2nd-user guard: Alice has an exclusive workspace login,
	//    and Bob runs `hearth setup` / `hearth login` / `hearth init` from $HOME.
	//    Auth-mutation commands must NOT fall back into Alice's workspace.
	aliceWS := filepath.Join(homeRoot, "alice-ws")
	if err := os.MkdirAll(aliceWS, 0o755); err != nil {
		t.Fatal(err)
	}
	aliceHome, err := client.InitWorkspace(aliceWS)
	if err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	if err := client.SaveConfig(aliceHome, &client.Config{
		Server: "https://hearth.example.org", Email: "alice@example.com", DeviceID: "alice-dev", DeviceName: host,
	}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(homeRoot)
	// Confirm normal read command resolves Alice's exclusive workspace.
	t.Setenv("HEARTH_HOME", "")
	if got := client.Home(); got != aliceHome {
		t.Fatalf("expected normal Home() to resolve Alice's exclusive workspace %q, got %q", aliceHome, got)
	}
	// Now Bob runs `hearth setup` from $HOME with an incomplete one-time token (stops before network).
	t.Setenv("HEARTH_HOME", "")
	t.Setenv("HEARTH_WORKSPACE", "")
	root = rootCommand()
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"setup", "--server", "https://hearth.example.org", "--token", "test-only"})
	err = root.Execute()
	if err == nil || !strings.Contains(err.Error(), "requires --email") {
		t.Fatalf("setup from $HOME: unexpected err %v", err)
	}
	if got := os.Getenv("HEARTH_HOME"); filepath.Clean(got) != filepath.Clean(client.DefaultHome()) {
		t.Fatalf("auth-mutation setup fell back into Alice's workspace: HEARTH_HOME=%q, want %q", got, client.DefaultHome())
	}
	// Bob runs `hearth init` for his own directory from $HOME.
	bobWS := filepath.Join(homeRoot, "bob-ws")
	if err := os.MkdirAll(bobWS, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_HOME", "")
	t.Setenv("HEARTH_WORKSPACE", "")
	root = rootCommand()
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"init", bobWS})
	if err := root.Execute(); err != nil {
		t.Fatalf("hearth init bob-ws from $HOME: %v", err)
	}
	if got := os.Getenv("HEARTH_HOME"); filepath.Clean(got) != filepath.Clean(client.DefaultHome()) {
		t.Fatalf("auth-mutation init fell back into Alice's workspace: HEARTH_HOME=%q, want %q", got, client.DefaultHome())
	}
}
