package client

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
)

func TestIsDeviceRemoved(t *testing.T) {
	removed := &HTTPError{Status: 410, Body: api.Error{Error: api.DeviceRemoved}}
	if !IsDeviceRemoved(fmt.Errorf("push: %w", removed)) {
		t.Error("wrapped removal not detected")
	}
	for _, err := range []error{
		nil,
		errors.New("device removed"),
		&HTTPError{Status: 401, Body: api.Error{Error: "invalid or expired token"}},
		&HTTPError{Status: 410, Body: api.Error{Error: "session deleted"}},
	} {
		if IsDeviceRemoved(err) {
			t.Errorf("%v taken as removal", err)
		}
	}
}

func TestDecommissionTouchesOnlyHearthFiles(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CODEX_HOME", filepath.Join(user, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	home := filepath.Join(user, ".hearth")
	t.Setenv("HEARTH_HOME", home)
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, "config.json"), "{}")
	write(filepath.Join(home, "vault.key"), "secret")
	write(filepath.Join(home, "setup.json"), `{"version":1,"ready":true}`)
	write(filepath.Join(home, "memory", "notes.md"), "private")
	write(filepath.Join(home, "backup", "original.txt"), "user file")
	write(filepath.Join(home, "not-ours.txt"), "someone else")
	sshCfg := filepath.Join(user, ".ssh", "config")
	write(sshCfg, "Host mine\n  User me\n"+SSHConfigBegin+"\nHost h1\n"+SSHConfigEnd+"\nHost other\n")
	write(filepath.Join(user, ".zshrc"), "export MINE=1\n")
	write(filepath.Join(user, ".ssh", "id_ed25519"), "key")

	if _, err := Decommission(home); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"config.json", "vault.key", "setup.json", "memory"} {
		if _, err := os.Stat(filepath.Join(home, p)); !os.IsNotExist(err) {
			t.Errorf("%s not deleted", p)
		}
	}
	for _, p := range []string{
		filepath.Join(home, "backup", "original.txt"),
		filepath.Join(home, "not-ours.txt"),
		filepath.Join(user, ".ssh", "id_ed25519"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed: %v", p, err)
		}
	}
	b, _ := os.ReadFile(sshCfg)
	if got := string(b); strings.Contains(got, "hearth") || !strings.Contains(got, "Host mine") || !strings.Contains(got, "Host other") {
		t.Errorf("ssh config = %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(user, ".zshrc")); string(b) != "export MINE=1\n" {
		t.Errorf(".zshrc = %q", b)
	}
}

func TestUninstallRevokesAndDecommissions(t *testing.T) {
	en := newEnv(t)
	m := en.machine("one")
	// A temporary credential hearth wrote on demand must be removed too.
	p := filepath.Join(t.TempDir(), "temporary")
	if err := m.SetSecret(Secret{Name: "file", Value: []byte("fixture"), RestoreTo: p}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.UseCredentials([]string{"file"}, time.Hour); err != nil {
		t.Fatal(err)
	}

	status, err := Uninstall(m.Home)
	if err != nil {
		t.Fatalf("Uninstall: %v\n%s", err, strings.Join(status, "\n"))
	}
	if got := strings.Join(status, " "); !strings.Contains(got, "revoked") {
		t.Fatalf("revoke not reported: %q", got)
	}
	for _, f := range []string{p, filepath.Join(m.Home, "config.json"), filepath.Join(m.Home, "vault.key")} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s remains after uninstall", f)
		}
	}
	if _, err := m.API.Devices(); !IsDeviceRemoved(err) {
		t.Errorf("device still authorized: %v", err)
	}
}

func TestUninstallOfflineRevokeStillCleansLocal(t *testing.T) {
	m := newEnv(t).machine("offline")
	cfg := *m.Cfg
	cfg.Server = "http://127.0.0.1:1"
	if err := SaveConfig(m.Home, &cfg); err != nil {
		t.Fatal(err)
	}

	status, err := Uninstall(m.Home)
	if err == nil || !strings.Contains(strings.Join(status, " "), "hearth device revoke "+cfg.DeviceID) {
		t.Fatalf("pending revocation not reported: %v\n%s", err, strings.Join(status, "\n"))
	}
	if _, err := LoadConfig(m.Home); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("local login remains after uninstall: %v", err)
	}
}

func TestUninstallIdempotent(t *testing.T) {
	m := newEnv(t).machine("twice")
	if _, err := Uninstall(m.Home); err != nil {
		t.Fatalf("first Uninstall: %v", err)
	}
	// A second run has no login, no daemon and nothing left to remove, and
	// must not error or touch anything outside the (already empty) home.
	status, err := Uninstall(m.Home)
	if err != nil {
		t.Fatalf("second Uninstall: %v\n%s", err, strings.Join(status, "\n"))
	}
	if got := strings.Join(status, " "); !strings.Contains(got, "No local login") {
		t.Errorf("second run should report no local login: %q", got)
	}
}

func TestUninstallRefusesOtherHostHome(t *testing.T) {
	ws := t.TempDir()
	home := filepath.Join(ws, ".hearth")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A shared workspace whose .hearth belongs to another machine: its host
	// marker names a different host, and it holds that device's login.
	write("workspace.json", fmt.Sprintf(`{"path":%q}`, ws))
	write("host", "some-other-host\n")
	write("config.json", `{"server":"https://x","email":"a@example.com","device_id":"d1","device_name":"some-other-host"}`)

	_, err := Uninstall(home)
	if err == nil || !strings.Contains(err.Error(), "refusing to uninstall") {
		t.Fatalf("another machine's home accepted: %v", err)
	}
	for _, f := range []string{"config.json", "host", "workspace.json"} {
		if _, err := os.Stat(filepath.Join(home, f)); err != nil {
			t.Errorf("%s removed: %v", f, err)
		}
	}
}

func TestValidateUninstallHomeGuards(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)

	// Path traversal, relative path, root, empty, $HOME itself, and strict
	// ancestors of $HOME must all be refused.
	bad := []string{
		"",
		"   ",
		".hearth",
		user + "/a/../.hearth",
		"/",
		user,
		filepath.Dir(user),
	}
	for _, h := range bad {
		if err := ValidateUninstallHome(h); err == nil {
			t.Errorf("ValidateUninstallHome(%q) = nil, want error", h)
		}
	}

	// Symlink resolving to userHome or an ancestor of userHome must be refused.
	for name, target := range map[string]string{
		"symlink->HOME":          user,
		"symlink->HOME-ancestor": filepath.Dir(user),
	} {
		link := filepath.Join(t.TempDir(), name)
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if err := ValidateUninstallHome(link); err == nil {
			t.Errorf("ValidateUninstallHome(%s) = nil, want error", name)
		}
	}

	// Valid Hearth home passes.
	if err := ValidateUninstallHome(filepath.Join(user, ".hearth")); err != nil {
		t.Errorf("ValidateUninstallHome(valid) = %v", err)
	}

	// Empty, root, or traversal HOME must be refused.
	for _, badHome := range []string{"", "/", user + "/../" + filepath.Base(user)} {
		t.Setenv("HOME", badHome)
		if err := ValidateUninstallHome(filepath.Join(user, ".hearth")); err == nil {
			t.Errorf("ValidateUninstallHome with HOME=%q = nil, want error", badHome)
		}
	}
}

func TestUninstallKeepDataPreservesHome(t *testing.T) {
	en := newEnv(t)
	m := en.machine("keep")
	backup := filepath.Join(m.Home, "backup", "orig.txt")
	if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	status, err := UninstallWithOptions(m.Home, UninstallOptions{KeepData: true})
	if err != nil {
		t.Fatalf("UninstallWithOptions(KeepData): %v\n%s", err, strings.Join(status, "\n"))
	}
	if got := strings.Join(status, "\n"); !strings.Contains(got, "kept local Hearth data") {
		t.Errorf("expected keep-data message, got: %q", got)
	}
	for _, f := range []string{
		filepath.Join(m.Home, "config.json"),
		filepath.Join(m.Home, "vault.key"),
		backup,
	} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s should be preserved with KeepData: %v", f, err)
		}
	}
	// Device must still be authorized on the server when KeepData is used.
	if _, err := m.API.Devices(); err != nil {
		t.Errorf("device should remain authorized with KeepData: %v", err)
	}
}

func TestPlanDecommissionReadOnly(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	home := filepath.Join(user, ".hearth")
	t.Setenv("HEARTH_HOME", home)
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, "config.json"), "{}")
	write(filepath.Join(home, "memory", "notes.md"), "private")
	write(filepath.Join(home, "backup", "orig.txt"), "user backup")
	write(filepath.Join(home, "custom.txt"), "unrelated")
	sshCfg := filepath.Join(user, ".ssh", "config")
	sshBefore := "Host mine\n" + SSHConfigBegin + "\nHost h1\n" + SSHConfigEnd + "\n"
	write(sshCfg, sshBefore)

	plan, err := PlanDecommission(home)
	if err != nil {
		t.Fatalf("PlanDecommission: %v", err)
	}
	joined := strings.Join(plan, "\n")
	for _, want := range []string{
		"would remove " + filepath.Join(home, "config.json"),
		"would remove " + filepath.Join(home, "memory"),
		"would keep (not managed by hearth): " + filepath.Join(home, "backup"),
		"would keep (not managed by hearth): " + filepath.Join(home, "custom.txt"),
		"would remove hearth block from " + sshCfg,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("plan missing %q;\ngot:\n%s", want, joined)
		}
	}

	// Verify zero mutations occurred.
	for _, p := range []string{
		filepath.Join(home, "config.json"),
		filepath.Join(home, "memory", "notes.md"),
		filepath.Join(home, "backup", "orig.txt"),
		filepath.Join(home, "custom.txt"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("PlanDecommission mutated %s: %v", p, err)
		}
	}
	if b, _ := os.ReadFile(sshCfg); string(b) != sshBefore {
		t.Errorf("PlanDecommission modified ssh config: %q", string(b))
	}
}

func TestStripSSHConfigSymlinkSafety(t *testing.T) {
	t.Run("preserves in-home symlink", func(t *testing.T) {
		user := t.TempDir()
		t.Setenv("HOME", user)
		dotfiles := filepath.Join(user, "dotfiles")
		if err := os.MkdirAll(dotfiles, 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dotfiles, "ssh_config")
		if err := os.WriteFile(target, []byte("Host mine\n"+SSHConfigBegin+"\nHost h1\n"+SSHConfigEnd+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sshDir := filepath.Join(user, ".ssh")
		if err := os.MkdirAll(sshDir, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(sshDir, "config")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}

		if err := stripSSHConfig(); err != nil {
			t.Fatalf("stripSSHConfig: %v", err)
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink not preserved: err=%v mode=%v", err, fi)
		}
		b, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != "Host mine\n" {
			t.Errorf("target content = %q, want %q", string(b), "Host mine\n")
		}
	})

	t.Run("refuses out-of-home symlink", func(t *testing.T) {
		user := t.TempDir()
		outside := t.TempDir()
		t.Setenv("HOME", user)
		victim := filepath.Join(outside, "victim_config")
		orig := "Host keep\n" + SSHConfigBegin + "\nHost h1\n" + SSHConfigEnd + "\n"
		if err := os.WriteFile(victim, []byte(orig), 0o600); err != nil {
			t.Fatal(err)
		}
		sshDir := filepath.Join(user, ".ssh")
		if err := os.MkdirAll(sshDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(sshDir, "config")); err != nil {
			t.Fatal(err)
		}

		if err := stripSSHConfig(); err == nil {
			t.Fatal("expected error for out-of-home symlink")
		}
		if b, _ := os.ReadFile(victim); string(b) != orig {
			t.Errorf("outside file was modified: %q", string(b))
		}
	})
}

func TestDecommissionRemovesDaemonUpdateAndTransfers(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	home := filepath.Join(user, ".hearth")
	t.Setenv("HEARTH_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "backup"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"failed-daemon-update", "transfers.json", "backup/keep.txt"} {
		if err := os.WriteFile(filepath.Join(home, f), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Decommission(home); err != nil {
		t.Fatalf("Decommission: %v", err)
	}
	for _, f := range []string{"failed-daemon-update", "transfers.json"} {
		if _, err := os.Stat(filepath.Join(home, f)); !os.IsNotExist(err) {
			t.Errorf("%s not removed by Decommission", f)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "backup", "keep.txt")); err != nil {
		t.Errorf("backup/keep.txt removed: %v", err)
	}
}

func TestUninstallRCSymlinkSafety(t *testing.T) {
	t.Run("preserves in-home symlink and mode", func(t *testing.T) {
		user := t.TempDir()
		t.Setenv("HOME", user)
		home := filepath.Join(user, ".hearth")
		script := identityScript(home)

		dotfiles := filepath.Join(user, "dotfiles")
		if err := os.MkdirAll(dotfiles, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dotfiles, "zshrc")
		content := "export KEEP=1\n" + rcBlock(script) + "export AFTER=2\n"
		if err := os.WriteFile(target, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(user, ".zshrc")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}

		changed, err := uninstallRC(link, script)
		if err != nil || !changed {
			t.Fatalf("uninstallRC: changed=%v err=%v", changed, err)
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink not preserved: err=%v fi=%v", err, fi)
		}
		if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o640 {
			t.Errorf("target perm = %v (err=%v), want 0640", fi.Mode().Perm(), err)
		}
		if b, _ := os.ReadFile(target); string(b) != "export KEEP=1\nexport AFTER=2\n" {
			t.Errorf("target = %q", string(b))
		}
	})

	t.Run("rejects out-of-home symlink", func(t *testing.T) {
		user := t.TempDir()
		outside := t.TempDir()
		t.Setenv("HOME", user)
		home := filepath.Join(user, ".hearth")
		script := identityScript(home)

		victim := filepath.Join(outside, "zshrc")
		orig := "export KEEP=1\n" + rcBlock(script)
		if err := os.WriteFile(victim, []byte(orig), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(user, ".zshrc")
		if err := os.Symlink(victim, link); err != nil {
			t.Fatal(err)
		}

		if _, err := uninstallRC(link, script); err == nil {
			t.Fatal("expected error for out-of-home symlink")
		}
		if b, _ := os.ReadFile(victim); string(b) != orig {
			t.Errorf("victim modified: %q", string(b))
		}
	})
}
