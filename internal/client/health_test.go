package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMachineHealthDoesNotExposeSecrets(t *testing.T) {
	en := newEnv(t)
	m := en.machine("health")
	// On Linux SSH defaults to enabled; disable it here so the test verifies
	// readiness does not require any agent/tool CLI installations.
	if err := SetSSHHere(m.Home, false); err != nil {
		t.Fatal(err)
	}
	r := m.MachineHealth()
	if r.CheckedAt == 0 {
		t.Fatalf("incomplete report: %+v", r)
	}
	if r.Status != "ready" || len(r.Issues) != 0 {
		t.Fatalf("expected ready without agent/tool install checks, got %+v", r)
	}
}

func TestProbeLocalToolsAndFormat(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("HEARTH_NO_LOGIN_PATH", "1")
	bin := filepath.Join(dir, ".local", "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "ducc"), []byte("#!/bin/sh\necho 2.1.322.3\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "ducx"), []byte("#!/bin/sh\necho 10.172.0.2\n"), 0o755)
	// Leave agy absent to verify missing tools are reported without error.
	t.Setenv("PATH", bin)

	got := ProbeLocalTools()
	if !got["ducc"].Installed || got["ducc"].Version != "2.1.322.3" {
		t.Fatalf("ducc: %+v", got["ducc"])
	}
	if !got["ducx"].Installed || got["ducx"].Version != "10.172.0.2" {
		t.Fatalf("ducx: %+v", got["ducx"])
	}
	if got["agy"].Installed || got["agy"].Version != "" {
		t.Fatalf("agy should be not installed: %+v", got["agy"])
	}
	if s := FormatTools(got); s != "ducc:2.1.322.3 ducx:10.172.0.2 agy:-" {
		t.Fatalf("FormatTools = %q", s)
	}

	raw := map[string]any{
		"codex":       map[string]any{"installed": false, "expected": true},
		"codex-mixin": map[string]any{"installed": false, "expected": true},
		"ducc":        map[string]any{"installed": true, "version": "2.1.322.3"},
		"agy":         map[string]any{"installed": true, "version": "1.5.23"},
	}
	if s := FormatToolsMap(raw); s != "ducc:2.1.322.3 agy:1.5.23" {
		t.Fatalf("FormatToolsMap = %q", s)
	}
}
