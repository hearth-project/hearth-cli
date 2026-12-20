package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/library"
)

func TestDarwinTCCProtectedPathGuard(t *testing.T) {
	home := "/Users/testuser"

	protectedCases := []string{
		"/Users/testuser/Documents",
		"/Users/testuser/Documents/work/repo",
		"/Users/testuser/Desktop",
		"/Users/testuser/Desktop/scratch",
		"/Users/testuser/Downloads",
		"/Users/testuser/Downloads/pkg",
		"/Users/testuser/Movies/demo.mp4",
		"/Users/testuser/Pictures/img.png",
		"/Users/testuser/Music/song.mp3",
		"/Users/testuser/Library/Mobile Documents/com~apple~CloudDocs/notes",
		"/Volumes",
		"/Volumes/BackupDrive/code",
		"~/Documents/file.txt",
		"~/Desktop/a",
		"~/Downloads/b",
	}
	for _, p := range protectedCases {
		if !client.IsDarwinTCCProtectedPath(p, home) {
			t.Errorf("expected %q to be detected as macOS TCC-protected", p)
		}
	}

	allowedCases := []string{
		"/Users/testuser/.hearth",
		"/Users/testuser/.hearth/library",
		"/Users/testuser/.codex",
		"/Users/testuser/.codex/skills",
		"/Users/testuser/.claude",
		"/Users/testuser/.gemini",
		"/Users/testuser/.gemini/antigravity",
		"/Users/testuser/.agents/skills",
		"/Users/testuser/.baidu-cx",
		"/Users/testuser/.comate",
		"/tmp/hearth-workspace",
		"/Users/testuser/Projects/hearth-cli",
		"/Users/testuser/DocumentsExtra/file",
	}
	for _, p := range allowedCases {
		if client.IsDarwinTCCProtectedPath(p, home) {
			t.Errorf("expected %q to be allowed (not TCC-protected)", p)
		}
	}

	t.Run("NoWorkspaceDiscoveryDefaultsToGlobalHome", func(t *testing.T) {
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)
		t.Setenv("HEARTH_HOME", "")
		t.Setenv("HEARTH_WORKSPACE", "")
		t.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "1")

		ws := filepath.Join(fakeHome, "proj")
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := client.InitWorkspace(ws); err != nil {
			t.Fatal(err)
		}
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })
		if err := os.Chdir(ws); err != nil {
			t.Fatal(err)
		}

		want := filepath.Join(fakeHome, ".hearth")
		if got := client.Home(); filepath.Clean(got) != filepath.Clean(want) {
			t.Fatalf("client.Home() with HEARTH_NO_WORKSPACE_DISCOVERY=1 = %q, want %q", got, want)
		}
	})

	t.Run("DaemonBackgroundSkipsTCCWorkspaceAndSymlinkEscapes", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("darwin-only TCC runtime guard")
		}
		fakeHome := t.TempDir()
		t.Setenv("HOME", fakeHome)
		t.Setenv("HEARTH_HOME", "")
		t.Setenv("HEARTH_DAEMON", "1")
		t.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "")

		// Create a workspace inside fake ~/Documents/ws and chdir into it.
		docWS := filepath.Join(fakeHome, "Documents", "ws")
		if err := os.MkdirAll(filepath.Join(docWS, ".codex", "skills", "doc-skill"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(docWS, ".codex", "skills", "doc-skill", "SKILL.md"), []byte("# doc skill\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := client.InitWorkspace(docWS); err != nil {
			t.Fatal(err)
		}
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })
		if err := os.Chdir(docWS); err != nil {
			t.Fatal(err)
		}

		// Implicit client.Home() must NOT walk/use ~/Documents/ws; it defaults cleanly to ~/.hearth.
		wantHome := filepath.Join(fakeHome, ".hearth")
		if got := client.Home(); filepath.Clean(got) != filepath.Clean(wantHome) {
			t.Fatalf("client.Home() from ~/Documents/ws = %q, want %q", got, wantHome)
		}

		// Even if HEARTH_WORKSPACE points to ~/Documents/ws, background daemon AutoImportTargets
		// must skip it and keep only home agent roots.
		t.Setenv("HEARTH_WORKSPACE", docWS)
		codexRoot := filepath.Join(fakeHome, ".codex")
		if err := os.MkdirAll(filepath.Join(codexRoot, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CODEX_HOME", codexRoot)

		// Put one normal skill and one symlink escaping into ~/Documents inside ~/.codex/skills.
		if err := os.MkdirAll(filepath.Join(codexRoot, "skills", "safe-skill"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(codexRoot, "skills", "safe-skill", "SKILL.md"), []byte("# safe\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(docWS, ".codex", "skills", "doc-skill"), filepath.Join(codexRoot, "skills", "escape-skill")); err != nil {
			t.Fatal(err)
		}

		targets := client.AutoImportTargets(wantHome)
		for _, tgt := range targets {
			if client.IsTCCProtectedPath(tgt.Root) {
				t.Fatalf("AutoImportTargets returned TCC-protected target %q in daemon mode", tgt.Root)
			}
		}

		lib := library.Library{Root: client.LibraryDir(wantHome)}
		acts, err := library.Import(lib, library.CodexTarget(codexRoot), client.RenderManifest(wantHome), false)
		if err != nil {
			t.Fatalf("library.Import failed: %v", err)
		}
		var importedSafe, skippedEscape bool
		for _, a := range acts {
			if a.Item == "skill:safe-skill" && a.Op == "import" {
				importedSafe = true
			}
			if a.Item == "skill:escape-skill" && a.Op == "skip" {
				skippedEscape = true
			}
			if a.Item == "skill:escape-skill" && a.Op == "import" {
				t.Fatalf("escape-skill symlink into ~/Documents must not be imported in daemon mode")
			}
		}
		if !importedSafe {
			t.Fatalf("expected safe-skill to be imported; actions=%+v", acts)
		}
		if !skippedEscape {
			t.Fatalf("expected escape-skill symlink into ~/Documents to be skipped; actions=%+v", acts)
		}
	})
}
