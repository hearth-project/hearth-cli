package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChooseSetupAccount(t *testing.T) {
	const saved = "alex@example.org"
	for _, tc := range []struct {
		answer, want string
		cancel       bool
	}{
		{"1", saved, false},
		{"2", "", false}, // end setup and run a personal command in the shell
		{"3", "", true}, {"", "", true}, {"EOF", "", true},
	} {
		asked := false
		got, err := chooseSetupAccount(saved, "/opt/output", func(prompt string) (string, bool) {
			if asked {
				t.Fatal("unexpected second prompt for account details")
			}
			asked = true
			return tc.answer, tc.answer != "EOF"
		})
		if got != tc.want || (err != nil) != tc.cancel {
			t.Errorf("%q: got %q, %v", tc.answer, got, err)
		}
	}
}

func TestSetupSummaryKeepsWarningsVisible(t *testing.T) {
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(dir, "hearth")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	for _, tc := range []struct {
		name string
		warn bool
		err  error
		want string
	}{
		{name: "ready", want: "ready"},
		{name: "warning", warn: true, want: "setup finished with warnings"},
		{name: "failed", err: errors.New("setup could not reach the server")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output, err := os.CreateTemp(dir, "terminal-")
			if err != nil {
				t.Fatal(err)
			}
			defer output.Close()
			log, err := os.CreateTemp(dir, "setup-")
			if err != nil {
				t.Fatal(err)
			}
			out := &setupOut{real: output, log: log}
			out.line("login", "using saved login")
			if tc.warn {
				out.warn("library", errors.New("server: 401 invalid or expired token"))
			}

			if tc.err == nil {
				printSetupSummary(out, "alex@example.org", "sample-node", "/opt/output", "192.0.2.42:8022", false)
			}
			out.close(tc.err)
			visible, err := os.ReadFile(output.Name())
			if err != nil {
				t.Fatal(err)
			}
			text := string(visible)
			if tc.err == nil {
				want := fmt.Sprintf("\nHearth %s %s\n\n", version, tc.want) +
					"  Account     alex@example.org\n  Machine     sample-node\n  Workspace   /opt/output\n  SSH         192.0.2.42:8022\n"
				if !strings.HasPrefix(text, want) {
					t.Fatalf("summary = %q, want prefix %q", text, want)
				}
			}
			if strings.Contains(text, filepath.Base(log.Name())) != (tc.warn || tc.err != nil) {
				t.Fatalf("unexpected log visibility:\n%s", text)
			}
			if strings.Contains(text, "using saved login") ||
				strings.Contains(text, "401 invalid or expired token") != tc.warn {
				t.Fatalf("unexpected terminal details:\n%s", text)
			}
			details, err := os.ReadFile(log.Name())
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(details), "using saved login") {
				t.Fatalf("missing login details in log:\n%s", details)
			}
			if tc.err != nil && !strings.Contains(string(details), tc.err.Error()) {
				t.Fatalf("missing setup error in log:\n%s", details)
			}
		})
	}
}
