package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/server"
)

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()
	runErr := fn()
	_ = w.Close()
	os.Stdout = orig
	out := <-done
	_ = r.Close()
	return out, runErr
}

func isolateSetupEnv(t *testing.T) (userHome, hearthHome string) {
	t.Helper()
	userHome = t.TempDir()
	hearthHome = filepath.Join(userHome, ".hearth")
	t.Setenv("HOME", userHome)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HEARTH_HOME", hearthHome)
	t.Setenv("HEARTH_WORKSPACE", "")
	t.Setenv("HEARTH_WORKSPACE_FROM_PROFILE", "")
	t.Setenv("HEARTH_USER", "")
	t.Setenv("HEARTH_SERVER", "")
	t.Setenv("HEARTH_INSTALL_TOKEN", "")
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_NO_APP", "1")
	t.Setenv("HEARTH_NO_SKILLS", "1")
	t.Setenv("HEARTH_AIGATE_PATH", "")
	t.Setenv("CODEX_HOME", filepath.Join(userHome, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(userHome, ".claude"))
	t.Setenv("AGY_HOME", filepath.Join(userHome, ".agy"))
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TERM", "dumb")
	return userHome, hearthHome
}

func TestSetupMidStageFailureAndIdempotentResume(t *testing.T) {
	_, home := isolateSetupEnv(t)

	srv, err := server.New(server.Config{
		DataDir:      t.TempDir(),
		Registration: "open",
		AuthPerMin:   1000,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	const email = "alice@example.com"
	const pass = "correct-horse-battery-staple"
	if _, err := client.Register(home, ts.URL, email, []byte(pass), ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	t.Setenv("HEARTH_PASSWORD", pass)

	// Run 1: inject failure at daemon stage.
	daemonCalls := 0
	prevStartDaemon := startSetupDaemon
	t.Cleanup(func() { startSetupDaemon = prevStartDaemon })
	startSetupDaemon = func() error {
		daemonCalls++
		if daemonCalls == 1 {
			return errors.New("simulated daemon startup failure")
		}
		return nil
	}

	out1, err := captureStdout(t, func() error {
		cmd := setupCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{"--server", ts.URL, "--email", email, "--no-app"})
		return cmd.Execute()
	})
	if err == nil || !strings.Contains(err.Error(), "simulated daemon startup failure") {
		t.Fatalf("run 1 err = %v, want simulated daemon failure", err)
	}
	if strings.Contains(out1, "\x1b") {
		t.Fatalf("run 1 output contains ANSI escape sequence: %q", out1)
	}
	wantResumeCmd := "hearth setup --server " + ts.URL
	if !strings.Contains(out1, "stage daemon failed") || !strings.Contains(out1, wantResumeCmd) {
		t.Fatalf("run 1 missing actionable recovery hint:\n%s", out1)
	}

	// Verify setup.json recorded completed stages and the failed daemon stage.
	st1 := client.LoadSetupState(home)
	if st1 == nil || !st1.Incomplete() || st1.Ready || st1.CompletedAt != 0 {
		t.Fatalf("expected incomplete setup.json after run 1, got %+v", st1)
	}
	if st1.FailedStage != client.SetupStageDaemon || st1.ResumeStage() != client.SetupStageDaemon {
		t.Fatalf("failed/resume stage = (%q, %q), want daemon", st1.FailedStage, st1.ResumeStage())
	}
	if !strings.Contains(st1.LastError, "simulated daemon startup failure") {
		t.Fatalf("last_error = %q", st1.LastError)
	}
	for _, doneStage := range []string{
		client.SetupStageLogin,
		client.SetupStageNamed,
		client.SetupStageWorkspace,
		client.SetupStageLibrary,
		client.SetupStageMCP,
	} {
		if !st1.Done(doneStage) {
			t.Fatalf("expected stage %q done before daemon failure, stages=%+v", doneStage, st1.Stages)
		}
	}
	loginStageBefore, _ := st1.Stage(client.SetupStageLogin)

	// Confirm exactly one device was registered on the server.
	eng, err := client.NewEngine(home)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	devsBefore, err := eng.API.Devices()
	if err != nil {
		t.Fatalf("Devices before resume: %v", err)
	}
	if len(devsBefore) != 1 {
		t.Fatalf("devices before resume = %d, want 1", len(devsBefore))
	}

	// Run 2: resume with plain `hearth setup` (no --email, no --server, no password!).
	t.Setenv("HEARTH_PASSWORD", "")
	out2, err := captureStdout(t, func() error {
		cmd := setupCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{"--no-app"})
		return cmd.Execute()
	})
	if err != nil {
		t.Fatalf("run 2 (resume) failed: %v\noutput:\n%s", err, out2)
	}
	if strings.Contains(out2, "\x1b") {
		t.Fatalf("run 2 output contains ANSI escape sequence: %q", out2)
	}
	if !strings.Contains(out2, "resuming from daemon") || !strings.Contains(out2, "last completed: mcp") {
		t.Fatalf("run 2 missing resume notice:\n%s", out2)
	}
	if daemonCalls != 2 {
		t.Fatalf("daemonCalls = %d, want 2", daemonCalls)
	}

	// Confirm NO duplicate device was created on resume.
	devsAfter, err := eng.API.Devices()
	if err != nil {
		t.Fatalf("Devices after resume: %v", err)
	}
	if len(devsAfter) != 1 || devsAfter[0].ID != devsBefore[0].ID {
		t.Fatalf("duplicate device created on resume: before=%+v after=%+v", devsBefore, devsAfter)
	}

	// Confirm setup.json is now marked ready/completed cleanly.
	st2 := client.LoadSetupState(home)
	if st2 == nil || !st2.IsComplete() || st2.Incomplete() || !st2.Ready || st2.CompletedAt <= 0 {
		t.Fatalf("expected completed setup.json after run 2, got %+v", st2)
	}
	if st2.FailedStage != "" || st2.LastError != "" {
		t.Fatalf("expected cleared failure fields, got %q %q", st2.FailedStage, st2.LastError)
	}
	for _, stage := range client.SetupStageOrder {
		if !st2.Done(stage) {
			t.Fatalf("expected stage %q done after resume, stages=%+v", stage, st2.Stages)
		}
	}
	loginStageAfter, _ := st2.Stage(client.SetupStageLogin)
	if loginStageAfter.UpdatedAt != loginStageBefore.UpdatedAt {
		t.Fatalf("login stage timestamp changed on resume: before=%d after=%d", loginStageBefore.UpdatedAt, loginStageAfter.UpdatedAt)
	}
}

func runOnboardStatusCmd(t *testing.T, args ...string) string {
	t.Helper()
	var buf bytes.Buffer
	cmd := onboardCmd()
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(append([]string{"status"}, args...))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("onboard status %v: %v", args, err)
	}
	return buf.String()
}

func TestOnboardStatusAndStatusSurfaceIncompleteVsCompleteSetup(t *testing.T) {
	_, home := isolateSetupEnv(t)

	srv, err := server.New(server.Config{
		DataDir:      t.TempDir(),
		Registration: "open",
		AuthPerMin:   1000,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	const email = "bob@example.com"
	const pass = "correct-horse-battery-staple"
	if _, err := client.Register(home, ts.URL, email, []byte(pass), ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	cfg, err := client.Login(home, ts.URL, email, []byte(pass), "test-host")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}

	assertClean := func(label string) {
		t.Helper()
		txt := runOnboardStatusCmd(t)
		if strings.Contains(txt, "\x1b") {
			t.Fatalf("%s: onboard status text contains ANSI: %q", label, txt)
		}
		if strings.Contains(txt, "setup:") || strings.Contains(txt, "previous hearth setup") {
			t.Fatalf("%s: unexpected setup line in onboard status:\n%s", label, txt)
		}
		rawJSON := runOnboardStatusCmd(t, "--json")
		var doc map[string]any
		if err := json.Unmarshal([]byte(rawJSON), &doc); err != nil {
			t.Fatalf("%s: unmarshal json: %v", label, err)
		}
		if _, exists := doc["setup"]; exists {
			t.Fatalf("%s: expected setup key omitted from onboard status --json, got %v", label, doc["setup"])
		}
		var st onboardStatus
		if err := json.Unmarshal([]byte(rawJSON), &st); err != nil {
			t.Fatalf("%s: unmarshal onboardStatus: %v", label, err)
		}
		for _, n := range st.Next {
			if n.ID == "setup-resume" {
				t.Fatalf("%s: unexpected setup-resume step: %+v", label, st.Next)
			}
		}
		statusOut, err := captureStdout(t, printStatus)
		if err != nil {
			t.Fatalf("%s: printStatus: %v", label, err)
		}
		if strings.Contains(statusOut, "\x1b") {
			t.Fatalf("%s: status output contains ANSI: %q", label, statusOut)
		}
		if strings.Contains(statusOut, "incomplete (") {
			t.Fatalf("%s: unexpected incomplete setup in hearth status:\n%s", label, statusOut)
		}
	}

	// 1. Absent setup.json: existing behavior unchanged.
	assertClean("absent")

	// 2. Corrupt setup.json: tolerated gracefully without crashing.
	if err := os.WriteFile(client.SetupStatePath(home), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertClean("corrupt")

	// 3. Incomplete setup.json (failed at daemon after mcp): surfaced in onboard status (text + json) and hearth status.
	incomplete := &client.SetupState{
		Server:   ts.URL,
		Email:    email,
		DeviceID: cfg.DeviceID,
		Home:     home,
	}
	for _, s := range []string{client.SetupStageLogin, client.SetupStageNamed, client.SetupStageWorkspace, client.SetupStageLibrary, client.SetupStageMCP} {
		if err := incomplete.MarkDone(home, s, "ok"); err != nil {
			t.Fatal(err)
		}
	}
	if err := incomplete.MarkFailed(home, client.SetupStageDaemon, errors.New("bind failed")); err != nil {
		t.Fatal(err)
	}

	wantCmd := "hearth setup --server " + ts.URL
	txt := runOnboardStatusCmd(t)
	if strings.Contains(txt, "\x1b") {
		t.Fatalf("incomplete onboard status text contains ANSI: %q", txt)
	}
	if !strings.Contains(txt, "setup:     incomplete (failed at daemon, last completed: mcp); resume: "+wantCmd) {
		t.Fatalf("incomplete onboard status text missing setup summary:\n%s", txt)
	}

	rawJSON := runOnboardStatusCmd(t, "--json")
	var st onboardStatus
	if err := json.Unmarshal([]byte(rawJSON), &st); err != nil {
		t.Fatalf("unmarshal incomplete json: %v", err)
	}
	if st.Setup == nil || !st.Setup.Incomplete || st.Setup.FailedStage != client.SetupStageDaemon ||
		st.Setup.LastCompletedStage != client.SetupStageMCP || st.Setup.ResumeStage != client.SetupStageDaemon ||
		st.Setup.LastError != "bind failed" || st.Setup.ResumeCommand != wantCmd {
		t.Fatalf("unexpected st.Setup: %+v", st.Setup)
	}
	if len(st.Next) == 0 || st.Next[0].ID != "setup-resume" || st.Next[0].Command != wantCmd {
		t.Fatalf("expected setup-resume step first in Next, got %+v", st.Next)
	}
	// Existing nextStep IDs (e.g. daemon) remain intact.
	foundDaemon := false
	for _, n := range st.Next {
		if n.ID == "daemon" {
			foundDaemon = true
		}
	}
	if !foundDaemon {
		t.Fatalf("expected existing daemon nextStep preserved, got %+v", st.Next)
	}

	statusOut, err := captureStdout(t, printStatus)
	if err != nil {
		t.Fatalf("incomplete printStatus: %v", err)
	}
	if strings.Contains(statusOut, "\x1b") {
		t.Fatalf("incomplete status output contains ANSI: %q", statusOut)
	}
	if !strings.Contains(statusOut, "incomplete (failed at daemon, last completed: mcp); resume: "+wantCmd) {
		t.Fatalf("incomplete hearth status missing setup summary:\n%s", statusOut)
	}

	// 4. Complete setup.json: existing output/behavior restored unchanged.
	if err := incomplete.MarkDone(home, client.SetupStageDaemon, "running"); err != nil {
		t.Fatal(err)
	}
	if err := incomplete.MarkReady(home, "ready"); err != nil {
		t.Fatal(err)
	}
	assertClean("complete")
}

func TestOnboardStatusNotLoggedInWithFailedLoginSetup(t *testing.T) {
	_, home := isolateSetupEnv(t)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	stFile := &client.SetupState{
		Server: "https://hearth.example.com",
		Email:  "carol@example.com",
		Home:   home,
	}
	if err := stFile.MarkFailed(home, client.SetupStageLogin, errors.New("network timeout")); err != nil {
		t.Fatal(err)
	}

	rawJSON := runOnboardStatusCmd(t, "--json")
	var st onboardStatus
	if err := json.Unmarshal([]byte(rawJSON), &st); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if st.LoggedIn {
		t.Fatal("expected LoggedIn=false")
	}
	if st.Setup == nil || !st.Setup.Incomplete || st.Setup.FailedStage != client.SetupStageLogin ||
		st.Setup.ResumeCommand != "hearth setup --server https://hearth.example.com" {
		t.Fatalf("unexpected st.Setup when not logged in: %+v", st.Setup)
	}
	// Existing "login" nextStep ID must be preserved untouched.
	foundLogin := false
	for _, n := range st.Next {
		if n.ID == "login" {
			foundLogin = true
		}
		if n.ID == "setup-resume" {
			t.Fatalf("unexpected duplicate setup-resume step when not logged in: %+v", st.Next)
		}
	}
	if !foundLogin {
		t.Fatalf("expected existing login nextStep preserved, got %+v", st.Next)
	}

	txt := runOnboardStatusCmd(t)
	if !strings.Contains(txt, "setup:     incomplete (failed at login); resume: hearth setup --server https://hearth.example.com") {
		t.Fatalf("missing setup line when not logged in:\n%s", txt)
	}

	statusOut, err := captureStdout(t, printStatus)
	if err != nil {
		t.Fatalf("printStatus not logged in: %v", err)
	}
	if !strings.Contains(statusOut, "incomplete (failed at login); resume: hearth setup --server https://hearth.example.com") {
		t.Fatalf("hearth status missing setup line when not logged in:\n%s", statusOut)
	}
}

func TestSetupResumeCommandQuotingAndSharedWorkspace(t *testing.T) {
	cases := []struct {
		name   string
		ws     string
		server string
		email  string
		want   string
	}{
		{
			name: "empty server and workspace",
			want: "hearth setup",
		},
		{
			name:   "trailing slash trimmed",
			server: "https://hearth.example.com/",
			want:   "hearth setup --server https://hearth.example.com",
		},
		{
			name:   "workspace with spaces",
			ws:     "/work/my project",
			server: "https://hearth.example.com",
			want:   "cd '/work/my project' && hearth setup --server https://hearth.example.com",
		},
		{
			name:   "workspace with single quote",
			ws:     "/work/bob's dir",
			server: "https://hearth.example.com",
			want:   `cd '/work/bob'\''s dir' && hearth setup --server https://hearth.example.com`,
		},
		{
			name:   "metacharacters in server and email",
			ws:     "/work/team$1",
			server: "https://h.example.com/?a=1&b=2",
			email:  "a$b@example.com",
			want:   "cd '/work/team$1' && hearth setup --server 'https://h.example.com/?a=1&b=2' --email 'a$b@example.com'",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := setupResumeCommand(tc.ws, tc.server, tc.email); got != tc.want {
				t.Fatalf("setupResumeCommand(%q, %q, %q) = %q, want %q", tc.ws, tc.server, tc.email, got, tc.want)
			}
		})
	}

	// Shared multi-user workspace home includes --email; single-user workspace omits it.
	ws := t.TempDir()
	singleHome := filepath.Join(ws, ".hearth")
	if got := setupResumeCommandForHome(singleHome, ws, "https://h.example.com", "alice@example.com"); got != "cd "+shellWord(ws)+" && hearth setup --server https://h.example.com" {
		t.Fatalf("single-user workspace cmd = %q", got)
	}
	sharedHome := filepath.Join(ws, ".hearth", "users", "sam@example.com")
	wantShared := "cd " + shellWord(ws) + " && hearth setup --server https://h.example.com --email sam@example.com"
	if got := setupResumeCommandForHome(sharedHome, ws, "https://h.example.com", "sam@example.com"); got != wantShared {
		t.Fatalf("shared-user workspace cmd = %q, want %q", got, wantShared)
	}
}

func TestSetupSwitchAndDifferentServerDoNotResumeStaleState(t *testing.T) {
	_, home := isolateSetupEnv(t)

	srv1, err := server.New(server.Config{DataDir: t.TempDir(), Registration: "open", AuthPerMin: 1000})
	if err != nil {
		t.Fatal(err)
	}
	ts1 := httptest.NewServer(srv1)
	defer ts1.Close()

	srv2, err := server.New(server.Config{DataDir: t.TempDir(), Registration: "open", AuthPerMin: 1000})
	if err != nil {
		t.Fatal(err)
	}
	ts2 := httptest.NewServer(srv2)
	defer ts2.Close()

	const pass = "correct-horse-battery-staple"
	if _, err := client.Register(home, ts1.URL, "alice@example.com", []byte(pass), ""); err != nil {
		t.Fatal(err)
	}
	cfg1, err := client.Login(home, ts1.URL, "alice@example.com", []byte(pass), "host-1")
	if err != nil {
		t.Fatal(err)
	}
	// Seed an incomplete setup.json from srv1 with post-login stages marked done.
	stale := &client.SetupState{Server: ts1.URL, Email: "alice@example.com", DeviceID: cfg1.DeviceID, Home: home}
	for _, s := range []string{client.SetupStageLogin, client.SetupStageNamed, client.SetupStageWorkspace, client.SetupStageLibrary, client.SetupStageMCP, client.SetupStageSSH} {
		if err := stale.MarkDone(home, s, "srv1"); err != nil {
			t.Fatal(err)
		}
	}
	if err := stale.MarkFailed(home, client.SetupStageDaemon, errors.New("srv1 daemon failed")); err != nil {
		t.Fatal(err)
	}

	// Register bob on srv2 and run `hearth setup --switch` against srv2.
	if _, err := client.Register(home, ts2.URL, "bob@example.com", []byte(pass), ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_PASSWORD", pass)
	prevStartDaemon := startSetupDaemon
	t.Cleanup(func() { startSetupDaemon = prevStartDaemon })
	startSetupDaemon = func() error { return nil }

	out, err := captureStdout(t, func() error {
		cmd := setupCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{"--server", ts2.URL, "--email", "bob@example.com", "--switch", "--no-app"})
		return cmd.Execute()
	})
	if err != nil {
		t.Fatalf("switch setup failed: %v\n%s", err, out)
	}
	if strings.Contains(out, "resuming from") {
		t.Fatalf("switch setup should not resume stale srv1 state:\n%s", out)
	}
	cfg2, err := client.LoadConfig(home)
	if err != nil {
		t.Fatal(err)
	}
	st := client.LoadSetupState(home)
	if st == nil || !st.IsComplete() || st.Server != ts2.URL || st.Email != "bob@example.com" || st.DeviceID != cfg2.DeviceID {
		t.Fatalf("unexpected setup.json after --switch: %+v (cfg2=%+v)", st, cfg2)
	}
	// Post-login SSH stage must have been executed fresh (not kept from srv1).
	if sshStage, ok := st.Stage(client.SetupStageSSH); !ok || sshStage.Note == "srv1" {
		t.Fatalf("ssh stage reused stale srv1 state: %+v", sshStage)
	}
}

func TestSetupAfterLogoutAndOrphanedSetupState(t *testing.T) {
	_, home := isolateSetupEnv(t)

	srv, err := server.New(server.Config{DataDir: t.TempDir(), Registration: "open", AuthPerMin: 1000})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	const email = "dana@example.com"
	const pass = "correct-horse-battery-staple"
	if _, err := client.Register(home, ts.URL, email, []byte(pass), ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_PASSWORD", pass)

	prevStartDaemon := startSetupDaemon
	t.Cleanup(func() { startSetupDaemon = prevStartDaemon })
	daemonFail := true
	startSetupDaemon = func() error {
		if daemonFail {
			return errors.New("daemon down")
		}
		return nil
	}

	// Run 1 fails at daemon, leaving incomplete setup.json with DeviceID set.
	if _, err := captureStdout(t, func() error {
		cmd := setupCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{"--server", ts.URL, "--email", email, "--no-app"})
		return cmd.Execute()
	}); err == nil {
		t.Fatal("expected run 1 to fail at daemon")
	}
	st1 := client.LoadSetupState(home)
	if st1 == nil || st1.DeviceID == "" {
		t.Fatalf("expected setup.json with DeviceID after run 1, got %+v", st1)
	}
	oldDeviceID := st1.DeviceID

	// Logout must remove setup.json.
	if _, err := client.Logout(home); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if client.LoadSetupState(home) != nil {
		t.Fatal("Logout left stale setup.json behind")
	}

	// Even if an orphaned post-login setup.json (with oldDeviceID and ssh done)
	// were left on disk after logout, onboard status must ignore it and a fresh
	// setup must NOT resume or skip post-login stages.
	orphan := &client.SetupState{Server: ts.URL, Email: email, DeviceID: oldDeviceID, Home: home}
	for _, s := range []string{client.SetupStageLogin, client.SetupStageNamed, client.SetupStageWorkspace, client.SetupStageLibrary, client.SetupStageMCP, client.SetupStageSSH} {
		if err := orphan.MarkDone(home, s, "stale-old-device"); err != nil {
			t.Fatal(err)
		}
	}
	if err := orphan.MarkFailed(home, client.SetupStageDaemon, errors.New("stale error")); err != nil {
		t.Fatal(err)
	}

	rawJSON := runOnboardStatusCmd(t, "--json")
	var ob onboardStatus
	if err := json.Unmarshal([]byte(rawJSON), &ob); err != nil {
		t.Fatal(err)
	}
	if ob.Setup != nil {
		t.Fatalf("expected onboard status to ignore orphaned post-login setup.json when logged out, got %+v", ob.Setup)
	}

	daemonFail = false
	out, err := captureStdout(t, func() error {
		cmd := setupCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{"--server", ts.URL, "--email", email, "--no-app"})
		return cmd.Execute()
	})
	if err != nil {
		t.Fatalf("fresh setup after logout failed: %v\n%s", err, out)
	}
	if strings.Contains(out, "resuming from") {
		t.Fatalf("fresh setup after logout should not resume orphaned old device state:\n%s", out)
	}
	cfgNew, err := client.LoadConfig(home)
	if err != nil {
		t.Fatal(err)
	}
	if cfgNew.DeviceID == oldDeviceID {
		t.Fatalf("expected new device after logout, still got %q", oldDeviceID)
	}
	stNew := client.LoadSetupState(home)
	if stNew == nil || !stNew.IsComplete() || stNew.DeviceID != cfgNew.DeviceID {
		t.Fatalf("unexpected setup.json after fresh setup: %+v", stNew)
	}
	if sshStage, ok := stNew.Stage(client.SetupStageSSH); !ok || sshStage.Note == "stale-old-device" {
		t.Fatalf("ssh stage skipped using stale old-device progress: %+v", sshStage)
	}
}

func TestOnboardStatusIgnoresMismatchedDeviceOrServerSetupJSON(t *testing.T) {
	_, home := isolateSetupEnv(t)

	srv, err := server.New(server.Config{DataDir: t.TempDir(), Registration: "open", AuthPerMin: 1000})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	const email = "erin@example.com"
	const pass = "correct-horse-battery-staple"
	if _, err := client.Register(home, ts.URL, email, []byte(pass), ""); err != nil {
		t.Fatal(err)
	}
	cfg, err := client.Login(home, ts.URL, email, []byte(pass), "erin-host")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		state *client.SetupState
	}{
		{
			name:  "mismatched device id",
			state: &client.SetupState{Server: ts.URL, Email: email, DeviceID: "other-device-id", Home: home},
		},
		{
			name:  "mismatched server",
			state: &client.SetupState{Server: "https://other.example.com", Email: email, DeviceID: cfg.DeviceID, Home: home},
		},
		{
			name:  "mismatched email",
			state: &client.SetupState{Server: ts.URL, Email: "other@example.com", DeviceID: cfg.DeviceID, Home: home},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.state.MarkFailed(home, client.SetupStageDaemon, errors.New("old failure")); err != nil {
				t.Fatal(err)
			}
			raw := runOnboardStatusCmd(t, "--json")
			var st onboardStatus
			if err := json.Unmarshal([]byte(raw), &st); err != nil {
				t.Fatal(err)
			}
			if st.Setup != nil {
				t.Fatalf("%s: expected st.Setup nil, got %+v", tc.name, st.Setup)
			}
			for _, n := range st.Next {
				if n.ID == "setup-resume" {
					t.Fatalf("%s: unexpected setup-resume step: %+v", tc.name, st.Next)
				}
			}
		})
	}
}

func TestVerifySetupReuseFailurePreservesReadySetupState(t *testing.T) {
	_, home := isolateSetupEnv(t)

	srv, err := server.New(server.Config{DataDir: t.TempDir(), Registration: "open", AuthPerMin: 1000})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	const email = "frank@example.com"
	const pass = "correct-horse-battery-staple"
	if _, err := client.Register(home, ts.URL, email, []byte(pass), ""); err != nil {
		t.Fatal(err)
	}
	cfg, err := client.Login(home, ts.URL, email, []byte(pass), "frank-host")
	if err != nil {
		t.Fatal(err)
	}

	ready := &client.SetupState{Server: ts.URL, Email: email, DeviceID: cfg.DeviceID, Home: home}
	if err := ready.MarkDone(home, client.SetupStageLogin, "signed in"); err != nil {
		t.Fatal(err)
	}
	if err := ready.MarkReady(home, "ready"); err != nil {
		t.Fatal(err)
	}

	// Pass an invalid/expired --token: verifySetupReuse fails before mutating local state.
	_, err = captureStdout(t, func() error {
		cmd := setupCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{"--server", ts.URL, "--email", email, "--token", "invalid-token", "--no-app"})
		return cmd.Execute()
	})
	if err == nil {
		t.Fatal("expected verifySetupReuse error for invalid token")
	}

	after := client.LoadSetupState(home)
	if after == nil || !after.IsComplete() || after.Incomplete() || !after.Ready || after.FailedStage != "" {
		t.Fatalf("ready setup.json was overwritten on verifySetupReuse failure: %+v", after)
	}
}
