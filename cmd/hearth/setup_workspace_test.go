package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
