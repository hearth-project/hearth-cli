package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func isolateAppEnv(t *testing.T) (home, sysApps, shim, lsLog string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	sysApps = filepath.Join(t.TempDir(), "Applications")
	if err := os.MkdirAll(sysApps, 0755); err != nil {
		t.Fatal(err)
	}
	shim = t.TempDir()
	lsLog = filepath.Join(shim, "lsregister.log")
	lsShim := filepath.Join(shim, "lsregister")
	lsScript := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\n", lsLog)
	if err := os.WriteFile(lsShim, []byte(lsScript), 0755); err != nil {
		t.Fatal(err)
	}
	origSys, origLS := systemApplicationsDir, lsregisterPath
	systemApplicationsDir = sysApps
	lsregisterPath = lsShim
	t.Cleanup(func() {
		systemApplicationsDir = origSys
		lsregisterPath = origLS
	})
	return home, sysApps, shim, lsLog
}

func makeFakeAppBundle(t *testing.T, bundleDir, version string) {
	t.Helper()
	contents := filepath.Join(bundleDir, "Contents")
	macos := filepath.Join(contents, "MacOS")
	if err := os.MkdirAll(macos, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte("<key>CFBundleShortVersionString</key><string>"+version+"</string>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(macos, "Hearth"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
}

func writeLaunchShims(t *testing.T, shim string, openFailed bool) {
	t.Helper()
	t.Setenv("PATH", shim)
	open := "#!/bin/sh\nfor arg do last=$arg; done\n: > \"$last\"\n"
	if openFailed {
		open = "#!/bin/sh\nexit 1\n"
	}
	for name, script := range map[string]string{
		"pgrep": "#!/bin/sh\nexit 1\n",
		"xattr": "#!/bin/sh\nexit 0\n",
		"open":  open,
	} {
		if err := os.WriteFile(filepath.Join(shim, name), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWantMenuBarApp(t *testing.T) {
	for _, c := range []struct {
		goos      string
		noApp     bool
		env       string
		installed bool
		want      bool
	}{
		{"darwin", false, "", false, true},   // a Mac without the app: setup installs it
		{"darwin", true, "", false, false},   // --no-app
		{"darwin", false, "1", false, false}, // HEARTH_NO_APP=1
		{"darwin", false, "0", false, true},  // only "1" turns it off
		{"darwin", false, "", true, false},   // already there: hearth app install updates it
		{"linux", false, "", false, false},   // the app runs on macOS only
	} {
		if got := wantMenuBarApp(c.goos, c.noApp, c.env, c.installed); got != c.want {
			t.Errorf("%+v: got %v, want %v", c, got, c.want)
		}
	}
}

func TestAppDirResolution(t *testing.T) {
	_, _, _, _ = isolateAppEnv(t)
	user := userAppDir()
	sys := systemAppDir()

	if got := appDir(); got != user {
		t.Fatalf("neither installed: got %q, want %q", got, user)
	}

	// Only /Applications/Hearth.app exists: resolve to it in place.
	makeFakeAppBundle(t, sys, "1.0.0")
	if got := appDir(); got != sys {
		t.Fatalf("only system installed: got %q, want %q", got, sys)
	}
	if dups := duplicateAppDirs(sys); len(dups) != 0 {
		t.Fatalf("only system installed: unexpected duplicates %v", dups)
	}

	// Both exist: prefer ~/Applications/Hearth.app and report /Applications/Hearth.app as duplicate.
	makeFakeAppBundle(t, user, "1.0.1")
	if got := appDir(); got != user {
		t.Fatalf("both installed: got %q, want %q", got, user)
	}
	dups := duplicateAppDirs(user)
	if len(dups) != 1 || dups[0] != sys {
		t.Fatalf("both installed: got duplicates %v, want [%q]", dups, sys)
	}
}

func TestStageMenuBarArchiveMarksMetadataNeverIndex(t *testing.T) {
	_, _, shim, lsLog := isolateAppEnv(t)
	parent := filepath.Dir(userAppDir())
	archive := filepath.Join(t.TempDir(), "hearth-menubar-darwin.zip")
	if err := os.WriteFile(archive, []byte("zip-placeholder"), 0644); err != nil {
		t.Fatal(err)
	}

	// Shim ditto verifies .metadata_never_index ALREADY exists before extraction.
	dittoScript := `#!/bin/sh
stage="$4"
if [ ! -f "$stage/.metadata_never_index" ]; then
  echo "missing .metadata_never_index before ditto" >&2
  exit 1
fi
mkdir -p "$stage/Hearth.app/Contents/MacOS"
printf '#!/bin/sh\n' > "$stage/Hearth.app/Contents/MacOS/Hearth"
chmod +x "$stage/Hearth.app/Contents/MacOS/Hearth"
`
	if err := os.WriteFile(filepath.Join(shim, "ditto"), []byte(dittoScript), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+":/bin:/usr/bin")

	stage, err := stageMenuBarArchive(parent, archive, "abc123")
	if err != nil {
		t.Fatalf("stageMenuBarArchive: %v", err)
	}
	defer removeAppStage(stage)

	if !appPathExists(filepath.Join(stage, ".metadata_never_index")) {
		t.Fatal("stage missing .metadata_never_index")
	}
	if got, _ := os.ReadFile(filepath.Join(stage, "sha256")); string(got) != "abc123" {
		t.Fatalf("stage sha256: got %q, want abc123", got)
	}

	// Failure path (archive missing binary inside Hearth.app) cleans up and unregisters.
	badDitto := `#!/bin/sh
stage="$4"
if [ ! -f "$stage/.metadata_never_index" ]; then
  exit 2
fi
mkdir -p "$stage/Hearth.app/Contents"
`
	if err := os.WriteFile(filepath.Join(shim, "ditto"), []byte(badDitto), 0755); err != nil {
		t.Fatal(err)
	}
	if badStage, err := stageMenuBarArchive(parent, archive, "bad"); err == nil {
		removeAppStage(badStage)
		t.Fatal("expected error for incomplete bundle")
	}
	if runtime.GOOS == "darwin" {
		logBytes, _ := os.ReadFile(lsLog)
		if !strings.Contains(string(logBytes), "-u ") || !strings.Contains(string(logBytes), "Hearth.app") {
			t.Fatalf("expected lsregister -u on failed staged bundle, got %q", string(logBytes))
		}
	}
}

// Exercise bundle swap and launch failure with private bundles and stand-in
// launch tools, so the developer's running app is never touched.
func TestPreparedAppHandoff(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint("launchFailure=", failed), func(t *testing.T) {
			home, _, shim, lsLog := isolateAppEnv(t)
			writeLaunchShims(t, shim, failed)
			stage := filepath.Join(filepath.Dir(appDir()), ".hearth-app-test")
			makeFakeAppBundle(t, appDir(), "1.0.0")
			makeFakeAppBundle(t, filepath.Join(stage, "Hearth.app"), "1.0.1")
			if err := os.WriteFile(filepath.Join(stage, "sha256"), []byte("tested-digest"), 0600); err != nil {
				t.Fatal(err)
			}
			err := applyPreparedMenuBar(home, stage)
			if failed {
				b, _ := os.ReadFile(filepath.Join(home, "failed-app-update"))
				if err == nil || installedMenuBarVersion() != "1.0.0" || string(b) != "tested-digest" {
					t.Fatalf("rollback: %v %s", err, b)
				}
			} else if err != nil || installedMenuBarVersion() != "1.0.1" {
				t.Fatalf("activation: %v", err)
			}
			if appPathExists(stage) {
				t.Error("left staged bundle behind")
			}
			if runtime.GOOS == "darwin" {
				logBytes, _ := os.ReadFile(lsLog)
				if !failed && !strings.Contains(string(logBytes), "-u "+filepath.Join(stage, "previous.app")) {
					t.Errorf("expected lsregister -u on previous.app, got %q", string(logBytes))
				}
			}
		})
	}
}

func TestSwapMenuBarUpdatesSystemAppInPlace(t *testing.T) {
	home, _, shim, _ := isolateAppEnv(t)
	writeLaunchShims(t, shim, false)

	sys := systemAppDir()
	user := userAppDir()
	makeFakeAppBundle(t, sys, "1.0.0")

	if got := appDir(); got != sys {
		t.Fatalf("appDir: got %q, want %q", got, sys)
	}
	stage := filepath.Join(filepath.Dir(sys), ".hearth-app-sys")
	makeFakeAppBundle(t, filepath.Join(stage, "Hearth.app"), "1.0.1")
	if err := os.WriteFile(filepath.Join(stage, "sha256"), []byte("sys-digest"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := applyPreparedMenuBar(home, stage); err != nil {
		t.Fatalf("applyPreparedMenuBar: %v", err)
	}
	if got := menuBarVersionAt(sys); got != "1.0.1" {
		t.Fatalf("system app version: got %q, want 1.0.1", got)
	}
	if appPathExists(user) {
		t.Fatalf("unexpected duplicate created at %s", user)
	}
	if appPathExists(stage) {
		t.Fatalf("left stage behind at %s", stage)
	}
}

func TestSwapMenuBarDeduplicatesAndCleansStaleStages(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint("launchFailure=", failed), func(t *testing.T) {
			home, _, shim, lsLog := isolateAppEnv(t)
			writeLaunchShims(t, shim, failed)

			user := userAppDir()
			sys := systemAppDir()
			makeFakeAppBundle(t, user, "1.0.0")
			makeFakeAppBundle(t, sys, "0.9.0")

			stale := filepath.Join(filepath.Dir(user), ".hearth-app-orphaned")
			makeFakeAppBundle(t, filepath.Join(stale, "Hearth.app"), "0.9.5")

			stage := filepath.Join(filepath.Dir(user), ".hearth-app-current")
			makeFakeAppBundle(t, filepath.Join(stage, "Hearth.app"), "1.0.1")
			if err := os.WriteFile(filepath.Join(stage, "sha256"), []byte("dedup-digest"), 0600); err != nil {
				t.Fatal(err)
			}

			err := applyPreparedMenuBar(home, stage)
			if failed {
				if err == nil {
					t.Fatal("expected launch failure")
				}
				if !appPathExists(sys) {
					t.Fatal("rollback should not delete duplicate app")
				}
				return
			}
			if err != nil {
				t.Fatalf("applyPreparedMenuBar: %v", err)
			}
			if got := menuBarVersionAt(user); got != "1.0.1" {
				t.Fatalf("user app version: got %q, want 1.0.1", got)
			}
			if appPathExists(sys) {
				t.Fatalf("duplicate app not removed: %s", sys)
			}
			if appPathExists(stale) {
				t.Fatalf("stale stage not removed: %s", stale)
			}
			if runtime.GOOS == "darwin" {
				logStr := func() string { b, _ := os.ReadFile(lsLog); return string(b) }()
				for _, want := range []string{
					"-u " + sys,
					"-u " + filepath.Join(stale, "Hearth.app"),
					"-u " + filepath.Join(stage, "previous.app"),
				} {
					if !strings.Contains(logStr, want) {
						t.Errorf("lsregister log missing %q; got:\n%s", want, logStr)
					}
				}
			}
		})
	}
}

func TestUninstallMenuBarAppsRemovesDuplicates(t *testing.T) {
	_, _, shim, lsLog := isolateAppEnv(t)
	writeLaunchShims(t, shim, false)

	user := userAppDir()
	sys := systemAppDir()
	makeFakeAppBundle(t, user, "1.0.1")
	makeFakeAppBundle(t, sys, "0.9.0")

	removed, err := uninstallMenuBarApps()
	if err != nil {
		t.Fatalf("uninstallMenuBarApps: %v", err)
	}
	if len(removed) != 2 {
		t.Fatalf("removed %v, want 2 bundles", removed)
	}
	if appPathExists(user) || appPathExists(sys) {
		t.Fatalf("bundles still exist: user=%v sys=%v", appPathExists(user), appPathExists(sys))
	}
	if runtime.GOOS == "darwin" {
		logBytes, _ := os.ReadFile(lsLog)
		logStr := string(logBytes)
		for _, want := range []string{"-u " + user, "-u " + sys} {
			if !strings.Contains(logStr, want) {
				t.Errorf("lsregister log missing %q; got:\n%s", want, logStr)
			}
		}
	}
}
