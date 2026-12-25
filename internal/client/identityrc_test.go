package client

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIdentityRCInPlaceUpgradeAndNoRewrite(t *testing.T) {
	homeRoot := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HEARTH_NO_RC", "")

	ws := t.TempDir()
	home, err := InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{DeviceID: "d1", DeviceName: hostname(), Email: "alice@example.com", Server: "https://h.example.com"}
	if err := SaveConfig(home, cfg); err != nil {
		t.Fatal(err)
	}

	script := identityScript(home)
	rc := filepath.Join(homeRoot, ".bashrc")
	legacy := "# user top\n" +
		"# >>> hearth env " + script + " (managed; remove with `hearth env uninstall`) >>>\n" +
		"[ -f " + shq(script) + " ] && . " + shq(script) + "\n" +
		"# <<< hearth env " + script + " <<<\n" +
		"# user fallback after hearth\n" +
		"export MY_FALLBACK=1\n"
	if err := os.WriteFile(rc, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	// First refresh upgrades the legacy header in place without reordering user lines.
	changed, err := RefreshIdentityRC(home, cfg.Email)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 1 || changed[0] != rc {
		t.Fatalf("expected %s to be upgraded once, got %v", rc, changed)
	}
	gotBytes, err := os.ReadFile(rc)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	if strings.Contains(got, "hearth env uninstall") {
		t.Fatalf("legacy dead command comment still present:\n%s", got)
	}
	if !strings.Contains(got, "hearth daemon rc off") {
		t.Fatalf("expected updated disable hint in header:\n%s", got)
	}
	endIdx := strings.Index(got, rcEnd(script))
	fbIdx := strings.Index(got, "# user fallback after hearth")
	if endIdx < 0 || fbIdx < 0 || fbIdx < endIdx {
		t.Fatalf("expected user fallback to remain after managed block:\n%s", got)
	}

	// Subsequent refreshes must be a complete no-op (no rewrite / mtime churn).
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(rc, past, past); err != nil {
		t.Fatal(err)
	}
	changed, err = RefreshIdentityRC(home, cfg.Email)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 0 {
		t.Fatalf("second refresh unexpectedly rewrote rc: %v", changed)
	}
	fi, err := os.Stat(rc)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(past) {
		t.Fatalf("rc mtime changed on no-op refresh: got %v want %v", fi.ModTime(), past)
	}
}

func TestIdentityRCManualDeleteAndOptOut(t *testing.T) {
	homeRoot := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HEARTH_NO_RC", "")

	ws := t.TempDir()
	home, err := InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{DeviceID: "d1", DeviceName: hostname(), Email: "alice@example.com", Server: "https://h.example.com"}
	if err := SaveConfig(home, cfg); err != nil {
		t.Fatal(err)
	}
	rc := filepath.Join(homeRoot, ".bashrc")
	if err := os.WriteFile(rc, []byte("# existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if changed, err := EnsureIdentityRC(home, cfg.Email); err != nil || len(changed) != 1 {
		t.Fatalf("EnsureIdentityRC: changed=%v err=%v", changed, err)
	}

	// User removes the block manually; daemon refresh must not re-add it.
	if err := os.WriteFile(rc, []byte("# existing\n# my own setup\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := RefreshIdentityRC(home, cfg.Email); err != nil || len(changed) != 0 {
		t.Fatalf("RefreshIdentityRC re-inserted deleted block: changed=%v err=%v", changed, err)
	}
	if b, _ := os.ReadFile(rc); strings.Contains(string(b), "hearth env") {
		t.Fatalf("deleted block reappeared:\n%s", string(b))
	}

	// Re-enabling explicitly restores it, and disabling strips it and blocks future writes.
	if changed, err := SetIdentityRC(home, true); err != nil || len(changed) != 1 {
		t.Fatalf("SetIdentityRC(true): changed=%v err=%v", changed, err)
	}
	if changed, err := SetIdentityRC(home, false); err != nil || len(changed) != 1 {
		t.Fatalf("SetIdentityRC(false): changed=%v err=%v", changed, err)
	}
	if IdentityRCEnabled(home) {
		t.Fatal("IdentityRCEnabled should be false after SetIdentityRC(false)")
	}
	if _, err := os.Stat(identityScript(home)); !os.IsNotExist(err) {
		t.Fatalf("identity.sh should be removed when disabled, err=%v", err)
	}
	if changed, err := EnsureIdentityRC(home, cfg.Email); err != nil || len(changed) != 0 {
		t.Fatalf("EnsureIdentityRC should be no-op while disabled: changed=%v err=%v", changed, err)
	}
}

func TestIdentityScriptExclusiveFallbackAndSharedIsolation(t *testing.T) {
	homeRoot := t.TempDir()
	t.Setenv("HOME", homeRoot)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HEARTH_NO_RC", "")

	ws := t.TempDir()
	home, err := InitWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{DeviceID: "d1", DeviceName: hostname(), Email: "alice@example.com", Server: "https://h.example.com"}
	if err := SaveConfig(home, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureIdentityRC(home, cfg.Email); err != nil {
		t.Fatal(err)
	}

	runScript := func(hearthUser, hearthHome string) string {
		t.Helper()
		cmd := exec.Command("sh", "-c", `. "$1"; printf '%s|%s' "${HEARTH_HOME:-}" "${HEARTH_WORKSPACE:-}"`, "_", identityScript(home))
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + homeRoot,
		}
		if hearthUser != "" {
			cmd.Env = append(cmd.Env, "HEARTH_USER="+hearthUser)
		}
		if hearthHome != "" {
			cmd.Env = append(cmd.Env, "HEARTH_HOME="+hearthHome)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("sh failed: %v (%s)", err, string(out))
		}
		return string(out)
	}

	want := home + "|" + ws
	// Sole workspace login: works both with matching HEARTH_USER and in plain shells.
	if got := runScript("alice@example.com", ""); got != want {
		t.Fatalf("matching HEARTH_USER: got %q want %q", got, want)
	}
	if got := runScript("", ""); got != want {
		t.Fatalf("unset HEARTH_USER fallback: got %q want %q", got, want)
	}
	// Explicit HEARTH_HOME is preserved rather than overwritten by fallback.
	if got := runScript("", "/custom/hearth"); got != "/custom/hearth|" {
		t.Fatalf("explicit HEARTH_HOME overwritten: got %q", got)
	}
	// Another user's HEARTH_USER must never pick up alice's home.
	if got := runScript("bob@example.com", ""); got != "|" {
		t.Fatalf("other HEARTH_USER hijacked: got %q", got)
	}

	// Inside a different initialized workspace (e.g. colleague's newly created workspace),
	// exclusive fallback must not trap the shell with alice's HEARTH_HOME.
	otherWS := t.TempDir()
	if _, err := InitWorkspace(otherWS); err != nil {
		t.Fatal(err)
	}
	runInDir := func(dir, hearthUser string) string {
		t.Helper()
		cmd := exec.Command("sh", "-c", `. "$1"; printf '%s|%s' "${HEARTH_HOME:-}" "${HEARTH_WORKSPACE:-}"`, "_", identityScript(home))
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + homeRoot,
			"PWD=" + dir,
		}
		if hearthUser != "" {
			cmd.Env = append(cmd.Env, "HEARTH_USER="+hearthUser)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("sh failed: %v (%s)", err, string(out))
		}
		return string(out)
	}
	if got := runInDir(otherWS, ""); got != "|" {
		t.Fatalf("exclusive identity.sh trapped another initialized workspace: got %q", got)
	}
	if got := runInDir(ws, ""); got != want {
		t.Fatalf("exclusive identity.sh inside own workspace: got %q want %q", got, want)
	}

	// Explicit Shared=true in workspace.json tightens identity.sh to HEARTH_USER-only.
	if err := SetWorkspaceShared(home, true); err != nil {
		t.Fatal(err)
	}
	if _, err := RefreshIdentityRC(home, cfg.Email); err != nil {
		t.Fatal(err)
	}
	if got := runScript("", ""); got != "|" {
		t.Fatalf("shared-marked workspace must not fallback when HEARTH_USER is unset: got %q", got)
	}
	if got := runScript("alice@example.com", ""); got != want {
		t.Fatalf("shared-marked workspace matching HEARTH_USER: got %q want %q", got, want)
	}
	if err := SetWorkspaceShared(home, false); err != nil {
		t.Fatal(err)
	}
	if _, err := RefreshIdentityRC(home, cfg.Email); err != nil {
		t.Fatal(err)
	}

	// Once a second workspace login exists on this account, identity.sh tightens to HEARTH_USER only.
	ws2 := t.TempDir()
	home2, err := InitWorkspace(ws2)
	if err != nil {
		t.Fatal(err)
	}
	cfg2 := &Config{DeviceID: "d2", DeviceName: hostname(), Email: "bob@example.com", Server: "https://h.example.com"}
	if err := SaveConfig(home2, cfg2); err != nil {
		t.Fatal(err)
	}
	RememberSetupWorkspace(home2, cfg2)

	if _, err := RefreshIdentityRC(home, cfg.Email); err != nil {
		t.Fatal(err)
	}
	if got := runScript("", ""); got != "|" {
		t.Fatalf("shared account must not fallback when HEARTH_USER is unset: got %q", got)
	}
	if got := runScript("alice@example.com", ""); got != want {
		t.Fatalf("shared account matching HEARTH_USER: got %q want %q", got, want)
	}
}
