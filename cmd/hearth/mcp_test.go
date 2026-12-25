package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/client"
)

func TestMCPHomeSelectionAndExplicitHomePreservation(t *testing.T) {
	homeRoot := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HEARTH_USER", "")
	t.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "")

	ws := filepath.Join(homeRoot, "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	wsHome, err := client.InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	if err := client.SaveConfig(wsHome, &client.Config{
		DeviceID:   "dev-1",
		DeviceName: host,
		Email:      "alice@example.com",
		Server:     "https://h.example.com",
	}); err != nil {
		t.Fatal(err)
	}

	runMCPAndCaptureHome := func(t *testing.T, cwd, explicitHome string) string {
		t.Helper()
		t.Chdir(cwd)
		t.Setenv("HEARTH_HOME", explicitHome)
		t.Setenv("HEARTH_WORKSPACE", "")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		root := rootCommand()
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		root.SetArgs([]string{"mcp"})
		_ = root.ExecuteContext(ctx)
		return os.Getenv("HEARTH_HOME")
	}

	// 1. Implicit launch in $HOME resolves the sole exclusive workspace login.
	if got := runMCPAndCaptureHome(t, homeRoot, ""); got != wsHome {
		t.Fatalf("implicit mcp in $HOME = %q, want %q", got, wsHome)
	}

	// 2. Explicit custom HEARTH_HOME is never clobbered when cwd is $HOME.
	customHome := filepath.Join(t.TempDir(), ".hearth")
	if got := runMCPAndCaptureHome(t, homeRoot, customHome); got != customHome {
		t.Fatalf("explicit custom HEARTH_HOME clobbered: got %q, want %q", got, customHome)
	}

	// 3. Explicit workspace HEARTH_HOME is never clobbered even when a second
	//    workspace login exists (so HomeFor($HOME) would return DefaultHome).
	ws2 := filepath.Join(homeRoot, "workspace-bob")
	if err := os.MkdirAll(ws2, 0o755); err != nil {
		t.Fatal(err)
	}
	ws2Home, err := client.InitWorkspace(ws2)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SaveConfig(ws2Home, &client.Config{
		DeviceID:   "dev-2",
		DeviceName: host,
		Email:      "bob@example.com",
		Server:     "https://h.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	if got := runMCPAndCaptureHome(t, homeRoot, wsHome); got != wsHome {
		t.Fatalf("explicit workspace HEARTH_HOME clobbered in multi-user $HOME: got %q, want %q", got, wsHome)
	}

	// 4. Implicit launch in $HOME with two workspace logins stays on DefaultHome
	//    (no cross-user hijacking).
	if got := runMCPAndCaptureHome(t, homeRoot, ""); got != client.DefaultHome() {
		t.Fatalf("implicit mcp in multi-user $HOME = %q, want %q", got, client.DefaultHome())
	}

	// 5. Implicit launch inside bob's workspace resolves bob's workspace.
	if got := runMCPAndCaptureHome(t, ws2, ""); got != ws2Home {
		t.Fatalf("implicit mcp inside ws2 = %q, want %q", got, ws2Home)
	}
}
