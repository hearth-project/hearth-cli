package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func TestConfirmUninstall(t *testing.T) {
	answer := func(a string) func(string) (string, bool) {
		return func(string) (string, bool) { return a, true }
	}
	eof := func(string) (string, bool) { return "", false }
	tests := []struct {
		name    string
		yes     bool
		ask     func(string) (string, bool)
		tty     bool
		proceed bool
		wantErr bool
	}{
		{"yes flag", true, eof, false, true, false},
		{"tty y", false, answer("y"), true, true, false},
		{"tty YES", false, answer("YES"), true, true, false},
		{"tty padded yes", false, answer("  yes  "), true, true, false},
		{"tty no", false, answer("n"), true, false, false},
		{"tty empty", false, answer(""), true, false, false},
		{"tty eof", false, eof, true, false, false},
		{"non-tty refused", false, eof, false, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proceed, err := confirmUninstall(tt.yes, tt.ask, tt.tty)
			if proceed != tt.proceed || (err != nil) != tt.wantErr {
				t.Fatalf("proceed=%v err=%v, want proceed=%v err=%v", proceed, err, tt.proceed, tt.wantErr)
			}
		})
	}
}

type testUninstallFixture struct {
	userHome       string
	hearthHome     string
	localBin       string
	symlinkDirA    string
	symlinkDirB    string
	symlinkDirC    string
	validLink      string
	unrelatedLink  string
	unrelatedBin   string
	regularInLinkD string
	rcZsh          string
	rcBash         string
	rcProfile      string
	fakeApp        string
	env            uninstallEnv
}

func newUninstallFixture(t *testing.T) *testUninstallFixture {
	t.Helper()
	userHome := t.TempDir()
	hearthHome := filepath.Join(userHome, ".hearth")
	t.Setenv("HOME", userHome)
	t.Setenv("HEARTH_HOME", hearthHome)
	t.Setenv("HEARTH_BIN_DIR", "")
	t.Setenv("CODEX_HOME", filepath.Join(userHome, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(userHome, ".claude"))

	// Isolate macOS system app path so real /Applications is never touched.
	origSys := systemApplicationsDir
	systemApplicationsDir = filepath.Join(t.TempDir(), "Applications")
	t.Cleanup(func() { systemApplicationsDir = origSys })

	write := func(p, content string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}

	// Hearth state + preserved backup & user file.
	write(filepath.Join(hearthHome, "state.json"), `{"v":1}`, 0o600)
	write(filepath.Join(hearthHome, "memory", "graph.json"), `{}`, 0o600)
	write(filepath.Join(hearthHome, "backup", "saved.txt"), "user backup", 0o600)
	write(filepath.Join(hearthHome, "user-extra.txt"), "not managed by hearth", 0o600)

	// Installed binary + symlink directories.
	localBin := filepath.Join(userHome, ".local", "bin", "hearth")
	write(localBin, "#!/bin/sh\necho hearth\n", 0o755)

	symlinkDirA := filepath.Join(t.TempDir(), "homebrew-bin")
	symlinkDirB := filepath.Join(t.TempDir(), "usr-local-bin")
	symlinkDirC := filepath.Join(userHome, "bin")
	for _, d := range []string{symlinkDirA, symlinkDirB, symlinkDirC} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	validLink := filepath.Join(symlinkDirA, "hearth")
	if err := os.Symlink(localBin, validLink); err != nil {
		t.Fatal(err)
	}

	unrelatedBin := filepath.Join(t.TempDir(), "other-tool")
	write(unrelatedBin, "#!/bin/sh\necho other\n", 0o755)
	unrelatedLink := filepath.Join(symlinkDirB, "hearth")
	if err := os.Symlink(unrelatedBin, unrelatedLink); err != nil {
		t.Fatal(err)
	}

	regularInLinkD := filepath.Join(symlinkDirC, "hearth")
	write(regularInLinkD, "#!/bin/sh\necho custom-regular-file\n", 0o755)

	// Shell rc files with installer PATH lines and user lines.
	rcZsh := filepath.Join(userHome, ".zshrc")
	write(rcZsh, "export EDITOR=vim\n\ncase \":$PATH:\" in *\":$HOME/.local/bin:\"*) ;; *) export PATH=\"$HOME/.local/bin:$PATH\" ;; esac  # added by the hearth installer\n", 0o640)
	rcBash := filepath.Join(userHome, ".bashrc")
	write(rcBash, "# my bashrc\nexport PATH=\"$HOME/.local/bin:$PATH\"  # added by the hearth installer\nalias ll='ls -la'\n", 0o600)
	rcProfile := filepath.Join(userHome, ".profile")
	write(rcProfile, "export LANG=C\n", 0o644)

	// Fake macOS menu bar app bundle.
	fakeApp := filepath.Join(userHome, "Applications", "Hearth.app")
	write(filepath.Join(fakeApp, "Contents", "Info.plist"), "<plist/>", 0o644)

	env := uninstallEnv{
		userHome:       func() (string, error) { return userHome, nil },
		hearthHome:     func() string { return hearthHome },
		goos:           "darwin",
		symlinkDirs:    func(string) []string { return []string{symlinkDirA, symlinkDirB, symlinkDirC} },
		executablePath: func() (string, error) { return validLink, nil },
		binDirEnv:      func() string { return "" },
		installedApps:  func() []string { return installedAppDirs() },
		removeApps: func() ([]string, error) {
			var removed []string
			for _, p := range installedAppDirs() {
				if err := os.RemoveAll(p); err != nil {
					return removed, err
				}
				removed = append(removed, p)
			}
			return removed, nil
		},
		stdinIsTTY: func() bool { return false },
		ask:        func(string) (string, bool) { return "", false },
	}

	return &testUninstallFixture{
		userHome:       userHome,
		hearthHome:     hearthHome,
		localBin:       localBin,
		symlinkDirA:    symlinkDirA,
		symlinkDirB:    symlinkDirB,
		symlinkDirC:    symlinkDirC,
		validLink:      validLink,
		unrelatedLink:  unrelatedLink,
		unrelatedBin:   unrelatedBin,
		regularInLinkD: regularInLinkD,
		rcZsh:          rcZsh,
		rcBash:         rcBash,
		rcProfile:      rcProfile,
		fakeApp:        fakeApp,
		env:            env,
	}
}

func assertNoANSI(t *testing.T, s string) {
	t.Helper()
	if strings.Contains(s, "\x1b") {
		t.Errorf("output contains ANSI escape sequence: %q", s)
	}
}

func TestUninstallNonTTYRefusedWithoutYes(t *testing.T) {
	f := newUninstallFixture(t)
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	err := runUninstallWithEnv(cmd, uninstallOptions{}, f.env)
	if err == nil {
		t.Fatal("expected non-TTY refusal error")
	}
	if !strings.Contains(err.Error(), "--yes") {
		t.Errorf("error should mention --yes: %v", err)
	}
	assertNoANSI(t, buf.String())
	assertNoANSI(t, err.Error())

	// Nothing should have been removed.
	for _, p := range []string{f.localBin, f.validLink, f.fakeApp, filepath.Join(f.hearthHome, "state.json")} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("file modified despite refusal: %s (%v)", p, err)
		}
	}
}

func TestUninstallDryRunMakesZeroMutations(t *testing.T) {
	f := newUninstallFixture(t)
	zshBefore, _ := os.ReadFile(f.rcZsh)
	bashBefore, _ := os.ReadFile(f.rcBash)
	profBefore, _ := os.ReadFile(f.rcProfile)

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	// Dry-run must work on non-TTY without --yes and mutate nothing.
	if err := runUninstallWithEnv(cmd, uninstallOptions{DryRun: true}, f.env); err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	out := buf.String()
	assertNoANSI(t, out)

	for _, want := range []string{
		"Dry run:",
		"would remove " + filepath.Join(f.hearthHome, "state.json"),
		"would keep (not managed by hearth): " + filepath.Join(f.hearthHome, "backup"),
		"would remove installer PATH line from " + f.rcZsh,
		"would remove installer PATH line from " + f.rcBash,
		"would remove menu bar app " + f.fakeApp,
		"would remove symlink " + f.validLink,
		"would keep " + f.unrelatedLink,
		"would keep " + f.regularInLinkD,
		"would remove binary " + f.localBin,
		"Dry run complete; no files were modified.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output missing %q;\ngot:\n%s", want, out)
		}
	}

	// Verify zero mutations.
	for _, p := range []string{
		filepath.Join(f.hearthHome, "state.json"),
		filepath.Join(f.hearthHome, "memory", "graph.json"),
		filepath.Join(f.hearthHome, "backup", "saved.txt"),
		f.localBin,
		f.validLink,
		f.unrelatedLink,
		f.regularInLinkD,
		f.fakeApp,
	} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("dry-run removed %s: %v", p, err)
		}
	}
	if b, _ := os.ReadFile(f.rcZsh); !bytes.Equal(b, zshBefore) {
		t.Errorf(".zshrc modified during dry-run")
	}
	if b, _ := os.ReadFile(f.rcBash); !bytes.Equal(b, bashBefore) {
		t.Errorf(".bashrc modified during dry-run")
	}
	if b, _ := os.ReadFile(f.rcProfile); !bytes.Equal(b, profBefore) {
		t.Errorf(".profile modified during dry-run")
	}
}

func TestUninstallInteractiveAcceptAndDecline(t *testing.T) {
	t.Run("decline cancels cleanly", func(t *testing.T) {
		f := newUninstallFixture(t)
		f.env.stdinIsTTY = func() bool { return true }
		f.env.ask = func(string) (string, bool) { return "n", true }

		var buf bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&buf)

		if err := runUninstallWithEnv(cmd, uninstallOptions{}, f.env); err != nil {
			t.Fatalf("decline returned error: %v", err)
		}
		if !strings.Contains(buf.String(), "not uninstalled") {
			t.Errorf("expected 'not uninstalled', got: %q", buf.String())
		}
		for _, p := range []string{f.localBin, f.validLink, f.fakeApp, filepath.Join(f.hearthHome, "state.json")} {
			if _, err := os.Lstat(p); err != nil {
				t.Errorf("%s removed after declining: %v", p, err)
			}
		}
	})

	t.Run("accept completes full uninstall", func(t *testing.T) {
		f := newUninstallFixture(t)
		f.env.stdinIsTTY = func() bool { return true }
		f.env.ask = func(string) (string, bool) { return "y", true }

		var buf bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&buf)

		if err := runUninstallWithEnv(cmd, uninstallOptions{}, f.env); err != nil {
			t.Fatalf("accept failed: %v\n%s", err, buf.String())
		}
		out := buf.String()
		assertNoANSI(t, out)

		// Owned artifacts removed.
		for _, p := range []string{
			filepath.Join(f.hearthHome, "state.json"),
			filepath.Join(f.hearthHome, "memory"),
			f.fakeApp,
			f.validLink,
			f.localBin,
		} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				t.Errorf("%s still exists after uninstall: %v", p, err)
			}
		}

		// User files, backups, unrelated symlinks, and regular files preserved.
		for _, p := range []string{
			filepath.Join(f.hearthHome, "backup", "saved.txt"),
			filepath.Join(f.hearthHome, "user-extra.txt"),
			f.unrelatedLink,
			f.unrelatedBin,
			f.regularInLinkD,
		} {
			if _, err := os.Lstat(p); err != nil {
				t.Errorf("unrelated/preserved file %s was removed: %v", p, err)
			}
		}

		// RC files cleaned while preserving surrounding lines and permissions.
		if b, _ := os.ReadFile(f.rcZsh); string(b) != "export EDITOR=vim\n" {
			t.Errorf(".zshrc = %q, want %q", string(b), "export EDITOR=vim\n")
		}
		if fi, err := os.Stat(f.rcZsh); err != nil || fi.Mode().Perm() != 0o640 {
			t.Errorf(".zshrc perm = %v (err=%v), want 0640", fi.Mode().Perm(), err)
		}
		if b, _ := os.ReadFile(f.rcBash); string(b) != "# my bashrc\nalias ll='ls -la'\n" {
			t.Errorf(".bashrc = %q", string(b))
		}
		if fi, err := os.Stat(f.rcBash); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf(".bashrc perm = %v (err=%v), want 0600", fi.Mode().Perm(), err)
		}
	})
}

func TestUninstallKeepDataCLI(t *testing.T) {
	f := newUninstallFixture(t)
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	if err := runUninstallWithEnv(cmd, uninstallOptions{Yes: true, KeepData: true}, f.env); err != nil {
		t.Fatalf("keep-data uninstall failed: %v\n%s", err, buf.String())
	}
	out := buf.String()
	assertNoANSI(t, out)
	if !strings.Contains(out, "kept local Hearth data") {
		t.Errorf("expected keep-data message in output: %q", out)
	}

	// Hearth home data must be preserved.
	for _, p := range []string{
		filepath.Join(f.hearthHome, "state.json"),
		filepath.Join(f.hearthHome, "memory", "graph.json"),
		filepath.Join(f.hearthHome, "backup", "saved.txt"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s should be preserved with --keep-data: %v", p, err)
		}
	}
	// App, PATH line, verified symlink, and binary must be removed.
	for _, p := range []string{f.fakeApp, f.validLink, f.localBin} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s should be removed with --keep-data: %v", p, err)
		}
	}
	if b, _ := os.ReadFile(f.rcZsh); strings.Contains(string(b), installerPathMarker) {
		t.Errorf(".zshrc still contains installer marker: %q", string(b))
	}
}

func TestUninstallIdempotentRepeatRun(t *testing.T) {
	f := newUninstallFixture(t)
	var first, second bytes.Buffer
	cmd1 := &cobra.Command{}
	cmd1.SetOut(&first)
	if err := runUninstallWithEnv(cmd1, uninstallOptions{Yes: true}, f.env); err != nil {
		t.Fatalf("first uninstall failed: %v\n%s", err, first.String())
	}

	cmd2 := &cobra.Command{}
	cmd2.SetOut(&second)
	if err := runUninstallWithEnv(cmd2, uninstallOptions{Yes: true}, f.env); err != nil {
		t.Fatalf("second uninstall failed: %v\n%s", err, second.String())
	}
	assertNoANSI(t, second.String())
	if !strings.Contains(second.String(), "Hearth removed.") {
		t.Errorf("expected clean summary on repeat run: %q", second.String())
	}
}

func TestCleanInstallerPathLinesEdgeCases(t *testing.T) {
	userHome := t.TempDir()
	outside := t.TempDir()

	// 1. Regular file with no marker: must be a strict no-op (mtime untouched).
	noMarker := filepath.Join(userHome, ".profile")
	if err := os.WriteFile(noMarker, []byte("export PATH=/usr/bin:$PATH\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(noMarker, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	// 2. Legitimate in-home dotfiles symlink: symlink preserved, target edited & mode preserved.
	dotfiles := filepath.Join(userHome, "dotfiles")
	if err := os.MkdirAll(dotfiles, 0o755); err != nil {
		t.Fatal(err)
	}
	dotZsh := filepath.Join(dotfiles, "zshrc")
	if err := os.WriteFile(dotZsh, []byte("setopt histignoredups\n\nexport PATH=\"$HOME/.local/bin:$PATH\"  # added by the hearth installer\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	linkZsh := filepath.Join(userHome, ".zshrc")
	if err := os.Symlink(dotZsh, linkZsh); err != nil {
		t.Fatal(err)
	}

	// 3. Hostile symlink-swap pointing outside $HOME: must be refused and target untouched.
	victim := filepath.Join(outside, "victim")
	victimOrig := "keep me\nexport PATH=\"/x:$PATH\"  # added by the hearth installer\n"
	if err := os.WriteFile(victim, []byte(victimOrig), 0o600); err != nil {
		t.Fatal(err)
	}
	linkBash := filepath.Join(userHome, ".bashrc")
	if err := os.Symlink(victim, linkBash); err != nil {
		t.Fatal(err)
	}

	// 4. All remaining rc files (.zprofile, .bash_profile) with marker.
	zprof := filepath.Join(userHome, ".zprofile")
	if err := os.WriteFile(zprof, []byte("\ncase \":$PATH:\" in *\":/a:\"*) ;; *) export PATH=\"/a:$PATH\" ;; esac  # added by the hearth installer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bprof := filepath.Join(userHome, ".bash_profile")
	if err := os.WriteFile(bprof, []byte("source ~/.bashrc\nexport PATH=\"/a:$PATH\"  # added by the hearth installer\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cleaned, warns, _ := cleanInstallerPathLines(userHome, false)
	if len(cleaned) != 3 {
		t.Fatalf("cleaned = %v, want 3 files (.zshrc, .zprofile, .bash_profile)", cleaned)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "outside home directory") {
		t.Fatalf("warns = %v, want out-of-home symlink warning", warns)
	}

	// No-marker .profile was never rewritten.
	if fi, err := os.Stat(noMarker); err != nil || !fi.ModTime().Equal(oldTime) {
		t.Errorf(".profile was touched despite having no marker: mtime=%v want=%v", fi.ModTime(), oldTime)
	}
	// In-home symlink preserved and target cleaned with original mode.
	if fi, err := os.Lstat(linkZsh); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf(".zshrc symlink was replaced or removed: err=%v mode=%v", err, fi)
	}
	if b, _ := os.ReadFile(dotZsh); string(b) != "setopt histignoredups\n" {
		t.Errorf("dotfiles/zshrc = %q", string(b))
	}
	if fi, err := os.Stat(dotZsh); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("dotfiles/zshrc perm = %v, want 0640", fi.Mode().Perm())
	}
	// Out-of-home victim untouched.
	if b, _ := os.ReadFile(victim); string(b) != victimOrig {
		t.Errorf("out-of-home symlink target was modified: %q", string(b))
	}
	// .zprofile clean (empty) and .bash_profile preserves surrounding line.
	if b, _ := os.ReadFile(zprof); string(b) != "" {
		t.Errorf(".zprofile = %q, want empty", string(b))
	}
	if b, _ := os.ReadFile(bprof); string(b) != "source ~/.bashrc\n" {
		t.Errorf(".bash_profile = %q, want %q", string(b), "source ~/.bashrc\n")
	}

	// Running again is a complete no-op on cleaned files.
	cleaned2, _, _ := cleanInstallerPathLines(userHome, false)
	if len(cleaned2) != 0 {
		t.Errorf("second pass cleaned %v, want none", cleaned2)
	}
}

func TestBinarySymlinkSwapProtectionAndPermissionWarning(t *testing.T) {
	t.Run("refuses symlink-swapped binary target", func(t *testing.T) {
		userHome := t.TempDir()
		outside := t.TempDir()
		victim := filepath.Join(outside, "hearth")
		if err := os.WriteFile(victim, []byte("precious"), 0o755); err != nil {
			t.Fatal(err)
		}
		binPath := filepath.Join(userHome, ".local", "bin", "hearth")
		if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, binPath); err != nil {
			t.Fatal(err)
		}

		bins, _, warns := discoverHearthBinaries(userHome, "", func() (string, error) { return "/tmp/hearth.test", nil })
		if len(bins) != 0 {
			t.Fatalf("expected 0 regular binaries, got %+v", bins)
		}
		if len(warns) == 0 || !strings.Contains(warns[0], "found symlink") {
			t.Fatalf("expected symlink warning, got %v", warns)
		}
		if _, err := os.Stat(victim); err != nil {
			t.Errorf("victim was removed: %v", err)
		}
	})

	t.Run("aggregates permission warning and finishes remaining cleanup", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses directory write permissions")
		}
		f := newUninstallFixture(t)
		// Make symlinkDirA read-only so unlinking validLink fails with EACCES.
		if err := os.Chmod(f.symlinkDirA, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(f.symlinkDirA, 0o755) })

		var buf bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&buf)

		err := runUninstallWithEnv(cmd, uninstallOptions{Yes: true}, f.env)
		if err == nil {
			t.Fatal("expected error when symlink removal fails due to permissions")
		}
		out := buf.String()
		assertNoANSI(t, out)
		if !strings.Contains(out, "Warnings (manual attention may be required):") {
			t.Errorf("expected warnings summary, got:\n%s", out)
		}
		if !strings.Contains(out, f.validLink) {
			t.Errorf("expected failing symlink path in warnings, got:\n%s", out)
		}
		// Despite symlink failure, the binary, rc file, and Hearth home were still cleaned!
		if _, err := os.Lstat(f.localBin); !os.IsNotExist(err) {
			t.Errorf("binary should still be removed after symlink EACCES: %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.hearthHome, "state.json")); !os.IsNotExist(err) {
			t.Errorf("state.json should still be removed: %v", err)
		}
	})
}

func TestUninstallGuardsEmptyHomeAndTraversal(t *testing.T) {
	t.Run("empty HOME refused", func(t *testing.T) {
		env := defaultUninstallEnv()
		env.userHome = func() (string, error) { return "", errors.New("$HOME is not defined") }
		var buf bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&buf)
		if err := runUninstallWithEnv(cmd, uninstallOptions{Yes: true}, env); err == nil {
			t.Fatal("expected error for empty HOME")
		}
	})

	t.Run("traversal HEARTH_HOME refused", func(t *testing.T) {
		user := t.TempDir()
		t.Setenv("HOME", user)
		env := defaultUninstallEnv()
		env.userHome = func() (string, error) { return user, nil }
		env.hearthHome = func() string { return user + "/foo/../.hearth" }
		var buf bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&buf)
		if err := runUninstallWithEnv(cmd, uninstallOptions{Yes: true}, env); err == nil {
			t.Fatal("expected error for path traversal in HEARTH_HOME")
		}
	})
}

func TestUninstallMacOSMenuBarCanonicalPath(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS menu bar app test")
	}
	_, _, shim, lsLog := isolateAppEnv(t)
	writeLaunchShims(t, shim, false)

	userApp := userAppDir()
	sysApp := systemAppDir()
	makeFakeAppBundle(t, userApp, "1.0.0")
	makeFakeAppBundle(t, sysApp, "0.9.0")

	userHome, _ := os.UserHomeDir()
	hearthHome := filepath.Join(userHome, ".hearth")
	env := defaultUninstallEnv()
	env.hearthHome = func() string { return hearthHome }
	env.symlinkDirs = func(string) []string { return nil }
	env.executablePath = func() (string, error) { return "/tmp/hearth.test", nil }
	env.userHome = func() (string, error) { return userHome, nil }

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	if err := runUninstallWithEnv(cmd, uninstallOptions{Yes: true}, env); err != nil {
		t.Fatalf("uninstall with menu bar apps failed: %v\n%s", err, buf.String())
	}
	if appPathExists(userApp) || appPathExists(sysApp) {
		t.Fatalf("menu bar apps remain: user=%v sys=%v", appPathExists(userApp), appPathExists(sysApp))
	}
	logBytes, _ := os.ReadFile(lsLog)
	logStr := string(logBytes)
	for _, want := range []string{"-u " + userApp, "-u " + sysApp} {
		if !strings.Contains(logStr, want) {
			t.Errorf("lsregister log missing %q; got:\n%s", want, logStr)
		}
	}
}

func TestUninstallRootCommandWiringAndFlags(t *testing.T) {
	root := rootCommand()
	cmd, _, err := root.Find([]string{"uninstall"})
	if err != nil || cmd == nil || cmd.Name() != "uninstall" {
		t.Fatalf("uninstall command not registered: cmd=%v err=%v", cmd, err)
	}
	if cmd.GroupID != "machine" {
		t.Errorf("uninstall GroupID = %q, want %q", cmd.GroupID, "machine")
	}
	for _, flag := range []string{"yes", "dry-run", "keep-data"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("missing flag --%s", flag)
		}
	}
	if f := cmd.Flags().ShorthandLookup("y"); f == nil || f.Name != "yes" {
		t.Errorf("missing -y shorthand for --yes")
	}
}
