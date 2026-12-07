package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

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

// Exercise bundle swap and launch failure with private bundles and stand-in
// launch tools, so the developer's running app is never touched.
func TestPreparedAppHandoff(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint("launchFailure=", failed), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			shim := t.TempDir()
			t.Setenv("PATH", shim)
			open := "#!/bin/sh\nfor arg do last=$arg; done\n: > \"$last\"\n"
			if failed {
				open = "#!/bin/sh\nexit 1\n"
			}
			for name, script := range map[string]string{"pgrep": "#!/bin/sh\nexit 1\n", "xattr": "#!/bin/sh\nexit 0\n", "open": open} {
				if err := os.WriteFile(filepath.Join(shim, name), []byte(script), 0755); err != nil {
					t.Fatal(err)
				}
			}
			stage := filepath.Join(filepath.Dir(appDir()), ".hearth-app-test")
			for dir, v := range map[string]string{appDir(): "1.0.0", filepath.Join(stage, "Hearth.app"): "1.0.1"} {
				contents := filepath.Join(dir, "Contents")
				if err := os.MkdirAll(contents, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte("<key>CFBundleShortVersionString</key><string>"+v+"</string>"), 0644); err != nil {
					t.Fatal(err)
				}
			}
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
		})
	}
}
