package client

import (
	"os"
	"path/filepath"
	"testing"
)

// An on-demand machine writes no credential files of skills.
func TestOnDemandMachine(t *testing.T) {
	en := newEnv(t)
	a, b := en.machine("a"), en.machine("b")
	libWrite(t, a, "skills/bos/SKILL.md", "---\nname: bos\ndescription: d\n---\nupload\n")
	libWrite(t, a, "skills/bos/assets/credentials", "[Defaults]\nAk = 0123456789abcdef0123\n")
	if _, err := a.LibPush(false); err != nil {
		t.Fatal(err)
	}
	if err := SetOnDemand(b.Home, true); err != nil || !OnDemand(b.Home) {
		t.Fatalf("mode: %v", err)
	}
	if _, err := b.LibAuto(); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(LibraryDir(b.Home), "skills/bos/assets/credentials")) {
		t.Fatal("credential written on an on-demand machine")
	}
	// b pushes a change of its own: a's credential secret survives.
	libWrite(t, b, "skills/other/SKILL.md", "---\nname: other\ndescription: d\n---\nx\n")
	if _, err := b.LibAuto(); err != nil {
		t.Fatal(err)
	}
	if fs := LibSecretFiles(a.Home); len(fs) != 1 {
		t.Fatalf("a's credential files: %v", fs)
	}
	ss, _ := a.Secrets()
	n := 0
	for _, s := range ss {
		if s.RestoreTo == libRestorePrefix+"skills/bos/assets/credentials" {
			n++
		}
	}
	if n != 1 {
		t.Fatal("the on-demand machine deleted the credential secret")
	}
}

func TestAgentInstalledHereSupportsAGY(t *testing.T) {
	binDir := t.TempDir()
	agyBin := filepath.Join(binDir, "agy")
	if err := os.WriteFile(agyBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("PATH", binDir)
	t.Setenv("HOME", t.TempDir())
	if !AgentInstalledHere("agy") {
		t.Fatal("expected agy to be detected when on PATH")
	}
	if AgentInstalledHere("unknown-agent") {
		t.Fatal("expected unknown agent not to be detected")
	}
}

func TestAgentCLIAndLibTargetsForDucxAndDucc(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	t.Setenv("PATH", "/nonexistent")

	// Without ducx binary or ~/.baidu-cx, ducx is not added to EnabledLibTargets.
	hearthHome := filepath.Join(home, ".hearth")
	for _, tg := range EnabledLibTargets(hearthHome) {
		if tg.Name == "ducx" {
			t.Fatalf("unexpected ducx target when not installed: %+v", tg)
		}
	}

	// Installing ducc (without claude) satisfies AgentInstalledHere("claude"),
	// and installing ducx satisfies AgentInstalledHere("ducx") + EnabledLibTargets.
	ccBin := filepath.Join(home, ".baidu-cc", "baidu-cc", "bin")
	cxBin := filepath.Join(home, ".baidu-cx", "baidu-cx", "bin")
	os.MkdirAll(ccBin, 0o755)
	os.MkdirAll(cxBin, 0o755)
	os.WriteFile(filepath.Join(ccBin, "ducc"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	os.WriteFile(filepath.Join(cxBin, "ducx"), []byte("#!/bin/sh\nexit 0\n"), 0o755)

	if p, err := LookAgentCLI("claude"); err != nil || filepath.Base(p) != "ducc" {
		t.Fatalf("claude fallback to ducc: %q %v", p, err)
	}
	if p, err := LookAgentCLI("ducx"); err != nil || filepath.Base(p) != "ducx" {
		t.Fatalf("ducx lookup: %q %v", p, err)
	}
	foundDucx := false
	for _, tg := range EnabledLibTargets(hearthHome) {
		if tg.Name == "ducx" && tg.Root == filepath.Join(home, ".baidu-cx") {
			foundDucx = true
		}
	}
	if !foundDucx {
		t.Fatal("expected ducx target (~/.baidu-cx) when ducx is installed")
	}
}
