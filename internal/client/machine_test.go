package client

import (
	"os"
	"path/filepath"
	"testing"

	mach "github.com/hearth-project/hearth-cli/internal/machine"
	"github.com/hearth-project/hearth-cli/internal/paths"
)

// One library, several kinds of machines: each profile keeps its own workspace.
func TestMachineProfilesAcrossMachines(t *testing.T) {
	en := newEnv(t)
	a := en.machine("rtx4090-box")
	home := t.TempDir()
	ws := filepath.Join(home, "work")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("HEARTH_WORKSPACE", ws)
	t.Setenv("HEARTH_WORKSPACE_FROM_PROFILE", "")
	t.Setenv("HEARTH_MACHINE", `{"os":"linux","arch":"x86_64","gpu":"rtx4090"}`)

	prof, created, err := EnsureHereProfile(a.Home)
	if err != nil || prof != "rtx4090" || !created {
		t.Fatalf("profile %q %v %v", prof, created, err)
	}
	m, err := Machine(a.Home)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := m.File.Get("rtx4090"); p.Workspace != ws {
		t.Fatalf("profile workspace %q, want %q", p.Workspace, ws)
	}
	// A Mac profile with its own workspace, defined from the RTX 4090 box.
	m.File.Set(mach.Profile{Name: "mac", Match: map[string]string{"os": "darwin"}, Workspace: "${HOME}/work"})
	if err := m.File.Save(MachinesPath(a.Home)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.LibPush(false); err != nil {
		t.Fatal(err)
	}

	syncProfile := func(e *machine, facts string) string {
		t.Helper()
		h := t.TempDir()
		t.Setenv("HOME", h)
		t.Setenv("HEARTH_MACHINE", facts)
		t.Setenv("HEARTH_WORKSPACE", "")
		t.Setenv("HEARTH_WORKSPACE_FROM_PROFILE", "")
		if _, err := e.LibPull(false); err != nil {
			t.Fatal(err)
		}
		if _, err := EnsureProfileWorkspace(e.Home); err != nil {
			t.Fatal(err)
		}
		return h
	}

	// Another RTX 4090 machine gets the same workspace path.
	b := en.machine("rtx4090-2")
	syncProfile(b, `{"os":"linux","arch":"x86_64","gpu":"rtx4090"}`)
	if paths.Workspace() != ws {
		t.Fatalf("rtx4090 workspace %q want %q", paths.Workspace(), ws)
	}

	// A Mac gets its own workspace expanded under HOME.
	c := en.machine("mac")
	home3 := syncProfile(c, `{"os":"darwin","arch":"arm64","gpu":"none"}`)
	if want := filepath.Join(home3, "work"); paths.Workspace() != want {
		t.Fatalf("mac workspace %q want %q", paths.Workspace(), want)
	} else if fi, err := os.Stat(want); err != nil || !fi.IsDir() {
		t.Fatal("mac workspace not created")
	}

	// An explicit workspace (hearth init) wins over the profile.
	t.Setenv("HEARTH_WORKSPACE", "/explicit")
	t.Setenv("HEARTH_WORKSPACE_FROM_PROFILE", "")
	if got, _ := EnsureProfileWorkspace(c.Home); got != "" || paths.Workspace() != "/explicit" {
		t.Fatalf("explicit workspace overridden: %q", paths.Workspace())
	}
}
