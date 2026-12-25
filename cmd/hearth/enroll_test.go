package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/server"
)

func TestParseDurationWithDays(t *testing.T) {
	valid := []struct {
		in   string
		want time.Duration
	}{
		{"7d", 7 * 24 * time.Hour},
		{"30d", 30 * 24 * time.Hour},
		{"1d12h", 36 * time.Hour},
		{"2d3h30m", 51*time.Hour + 30*time.Minute},
		{"0.5d", 12 * time.Hour},
		{"6h", 6 * time.Hour},
		{"45s", 45 * time.Second},
		{"5m", 5 * time.Minute},
		{"1h30m", 90 * time.Minute},
		{"0", 0},
		{"0d", 0},
		{" 7d ", 7 * 24 * time.Hour},
	}
	for _, tc := range valid {
		got, err := parseDurationWithDays(tc.in)
		if err != nil {
			t.Errorf("parseDurationWithDays(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseDurationWithDays(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"d",
		"7dd",
		"-7d",
		"-5s",
		"+7d",
		"7d-1h",
		"7dabc",
		"abc",
		"7x",
		"1e3d",
		"100000000000d",
	}
	for _, in := range invalid {
		if got, err := parseDurationWithDays(in); err == nil {
			t.Errorf("parseDurationWithDays(%q) = %v, want error", in, got)
		}
	}
}

func TestEnrollKeyStatusAndHelpers(t *testing.T) {
	now := time.Unix(1700000000, 0)
	cases := []struct {
		name string
		key  api.EnrollKey
		want string
	}{
		{"active", api.EnrollKey{ExpiresAt: now.Unix() + 3600}, "active"},
		{"active_never_expires", api.EnrollKey{}, "active"},
		{"expired", api.EnrollKey{ExpiresAt: now.Unix() - 1}, "expired"},
		{"revoked_takes_precedence", api.EnrollKey{ExpiresAt: now.Unix() - 1, RevokedAt: now.Unix() - 10}, "revoked"},
		{"exhausted", api.EnrollKey{ExpiresAt: now.Unix() + 3600, MaxUses: 3, UsedCount: 3}, "exhausted"},
	}
	for _, tc := range cases {
		if got := enrollKeyStatus(tc.key, now); got != tc.want {
			t.Errorf("%s: enrollKeyStatus = %q, want %q", tc.name, got, tc.want)
		}
	}

	tags := cleanTags([]string{" gpu ", "", "train", "gpu", "  "})
	if strings.Join(tags, ",") != "gpu,train" {
		t.Errorf("cleanTags = %v, want [gpu train]", tags)
	}

	env := setEnvKey([]string{"A=1", "HEARTH_HOME=/old", "HEARTH_HOME=/dup", "B=2"}, "HEARTH_HOME", "/new")
	got := strings.Join(env, ";")
	if got != "A=1;HEARTH_HOME=/new;B=2" {
		t.Errorf("setEnvKey replace = %q", got)
	}
	env2 := setEnvKey([]string{"A=1"}, "HEARTH_HOME", "/new")
	if strings.Join(env2, ";") != "A=1;HEARTH_HOME=/new" {
		t.Errorf("setEnvKey append = %q", strings.Join(env2, ";"))
	}
}

func TestTracelessGPFSGuardSkipsWorkspaceActivation(t *testing.T) {
	ws := t.TempDir()
	hearthDir := filepath.Join(ws, ".hearth")
	if err := os.MkdirAll(hearthDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hearthDir, "workspace.json"), []byte(`{"path":"`+ws+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hearthDir, "host"), []byte("other-workstation\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(ws); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	t.Setenv("HEARTH_HOME", "")
	t.Setenv("HEARTH_USER", "")
	t.Setenv("HEARTH_WORKSPACE", "")
	t.Setenv("HEARTH_SERVER", "")
	t.Setenv("HEARTH_ENROLL_KEY", "")

	for _, args := range [][]string{
		{"join", "--workspace", ws},
		{"run", "--workspace", ws, "--", "true"},
		{"leave", "--workspace", ws, "--state-dir", filepath.Join(t.TempDir(), "missing")},
	} {
		root := rootCommand()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(args)
		_ = root.Execute()
		if got := os.Getenv("HEARTH_HOME"); got != "" {
			t.Fatalf("args %v activated HEARTH_HOME=%q inside GPFS workspace", args, got)
		}
		if got := os.Getenv("HEARTH_WORKSPACE"); got != "" {
			t.Fatalf("args %v activated HEARTH_WORKSPACE=%q inside GPFS workspace", args, got)
		}
		if _, err := os.Stat(filepath.Join(hearthDir, "hosts")); !os.IsNotExist(err) {
			t.Fatalf("args %v created .hearth/hosts on GPFS workspace", args)
		}
	}
}

func TestJoinFlagsValidation(t *testing.T) {
	t.Setenv("HEARTH_SERVER", "")
	t.Setenv("HEARTH_CA_CERT", "")
	t.Setenv("HEARTH_ENROLL_KEY", "")

	var jf joinFlags
	if _, err := jf.toOptions(); err == nil || !strings.Contains(err.Error(), "--server") {
		t.Fatalf("missing server: got %v", err)
	}

	jf.server = "https://hearth.example.org"
	if _, err := jf.toOptions(); err == nil || !strings.Contains(err.Error(), "--key") {
		t.Fatalf("missing key: got %v", err)
	}

	keyPath := filepath.Join(t.TempDir(), "enroll.key")
	if err := os.WriteFile(keyPath, []byte("  hek_0123456789abcdef.secretvalue \n"), 0o600); err != nil {
		t.Fatal(err)
	}

	jf.key = "hek_inline"
	jf.keyFile = keyPath
	if _, err := jf.toOptions(); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("both --key and --key-file: got %v", err)
	}

	jf.key = ""
	jf.idleTTL = "10m"
	jf.daemonInterval = "30s"
	jf.tags = []string{"gpu", " train ", "gpu"}
	opts, err := jf.toOptions()
	if err != nil {
		t.Fatalf("valid key-file options: %v", err)
	}
	if opts.RawKey != "hek_0123456789abcdef.secretvalue" {
		t.Errorf("RawKey = %q", opts.RawKey)
	}
	if opts.IdleTTL != 10*time.Minute {
		t.Errorf("IdleTTL = %v", opts.IdleTTL)
	}
	if strings.Join(opts.Tags, ",") != "gpu,train" {
		t.Errorf("Tags = %v", opts.Tags)
	}
	if strings.Join(opts.DaemonExtra, " ") != "--interval 30s" {
		t.Errorf("DaemonExtra = %v", opts.DaemonExtra)
	}

	// Environment fallbacks.
	t.Setenv("HEARTH_SERVER", "https://env.example.org")
	t.Setenv("HEARTH_CA_CERT", "/tmp/ca.pem")
	t.Setenv("HEARTH_ENROLL_KEY", "hek_envkey")
	envJF := joinFlags{}
	opts, err = envJF.toOptions()
	if err != nil {
		t.Fatalf("env fallbacks: %v", err)
	}
	if opts.Server != "https://env.example.org" || opts.CACert != "/tmp/ca.pem" || opts.RawKey != "hek_envkey" {
		t.Errorf("unexpected env opts: %+v", opts)
	}
}

func TestMachineWaitAndCommandTree(t *testing.T) {
	root := rootCommand()
	for _, path := range [][]string{
		{"join"},
		{"leave"},
		{"run"},
		{"machine", "wait"},
		{"machine", "enroll-key", "create"},
		{"machine", "enroll-key", "list"},
		{"machine", "enroll-key", "revoke"},
	} {
		cmd, rest, err := root.Find(path)
		if err != nil || len(rest) > 0 || cmd == root {
			t.Fatalf("command %v not found: cmd=%v rest=%v err=%v", path, cmd, rest, err)
		}
	}
	for _, name := range []string{"join", "leave", "run"} {
		cmd, _, _ := root.Find([]string{name})
		if cmd.GroupID != "machines" {
			t.Errorf("%s GroupID = %q, want machines", name, cmd.GroupID)
		}
		if cmd.Hidden {
			t.Errorf("%s should not be hidden", name)
		}
	}

	// `machine wait` requires --tag or --alias.
	waitRoot := rootCommand()
	waitRoot.SetArgs([]string{"machine", "wait"})
	if err := waitRoot.Execute(); err == nil || !strings.Contains(err.Error(), "--tag") {
		t.Fatalf("machine wait without selector: got %v", err)
	}
}

func TestEnrollKeyJoinWaitRunLeaveCLI(t *testing.T) {
	t.Setenv("HEARTH_CREDENTIAL_STORE", "file")
	t.Setenv("HEARTH_SERVER", "")
	t.Setenv("HEARTH_ENROLL_KEY", "")
	t.Setenv("HEARTH_CA_CERT", "")

	srv, err := server.New(server.Config{DataDir: t.TempDir(), AuthPerMin: 1000})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()

	invite, err := srv.CreateInvite(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	pw := []byte("enroll cli test password")
	owner := t.TempDir()
	if _, err := client.Register(owner, httpServer.URL, "owner@example.com", pw, invite); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Login(owner, httpServer.URL, "owner@example.com", pw, "owner-box"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_HOME", owner)

	runCLI := func(args ...string) (string, error) {
		root := rootCommand()
		var buf bytes.Buffer
		root.SetOut(&buf)
		root.SetErr(&buf)
		root.SetArgs(args)
		err := root.Execute()
		return buf.String(), err
	}

	// 1. Create enrollment key (worker scope defaults ephemeral=true, ttl=7d).
	out, err := runCLI("machine", "enroll-key", "create", "--name", "ci-pool", "--ttl", "7d", "--tag", "gpu", "--json")
	if err != nil {
		t.Fatalf("enroll-key create: %v\n%s", err, out)
	}
	var issued client.IssuedEnrollKey
	if err := json.Unmarshal([]byte(out), &issued); err != nil {
		t.Fatalf("unmarshal issued key: %v\n%s", err, out)
	}
	if !strings.HasPrefix(issued.RawKey, api.EnrollKeyPrefix) {
		t.Fatalf("unexpected raw key: %q", issued.RawKey)
	}
	if issued.Scope != api.ScopeWorker || !issued.Ephemeral {
		t.Fatalf("expected worker ephemeral key, got scope=%q ephemeral=%v", issued.Scope, issued.Ephemeral)
	}

	// 2. List enrollment keys (table).
	out, err = runCLI("machine", "enroll-key", "list")
	if err != nil {
		t.Fatalf("enroll-key list: %v", err)
	}
	for _, want := range []string{"ci-pool", "worker", "yes", "0/∞", "gpu", "active"} {
		if !strings.Contains(out, want) {
			t.Errorf("enroll-key list missing %q:\n%s", want, out)
		}
	}

	// 3. `machine wait` timeout returns exit code 124.
	_, err = runCLI("machine", "wait", "--tag", "no-such-tag", "--timeout", "200ms")
	var ec *exitCodeError
	if !errors.As(err, &ec) || ec.code != 124 {
		t.Fatalf("machine wait timeout: got err=%v, want exitCodeError(124)", err)
	}

	// 4. `hearth join` enrolls worker into isolated stateDir without vault.key.
	workerDir := filepath.Join(t.TempDir(), "worker-1")
	out, err = runCLI("join",
		"--server", httpServer.URL,
		"--key", issued.RawKey,
		"--alias", "worker-0",
		"--tag", "job-42",
		"--state-dir", workerDir,
		"--no-daemon",
		"--json",
	)
	if err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	var joinRes client.JoinResult
	if err := json.Unmarshal([]byte(out), &joinRes); err != nil {
		t.Fatalf("unmarshal join result: %v\n%s", err, out)
	}
	if joinRes.Scope != api.ScopeWorker || !joinRes.Ephemeral || joinRes.Alias != "worker-0" {
		t.Fatalf("unexpected join result: %+v", joinRes)
	}
	if _, err := os.Stat(filepath.Join(workerDir, "vault.key")); !os.IsNotExist(err) {
		t.Fatal("worker state dir must not contain vault.key")
	}

	// On platforms where SSHOn defaults to false (macOS) with --no-daemon,
	// publish a synthetic worker SSH endpoint heartbeat so step 5 exercises the
	// SSH-ready `machine wait` path consistently across Darwin and Linux CI.
	if joinRes.SSHPort == 0 {
		we, err := client.NewEngine(workerDir)
		if err != nil {
			t.Fatalf("NewEngine(workerDir): %v", err)
		}
		if _, err := we.API.HeartbeatReport(
			map[string]any{
				"ssh": map[string]any{
					"address":  "127.0.0.1",
					"port":     8022,
					"user":     "worker",
					"host_key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestWorkerKey",
					"updated":  time.Now().Unix(),
				},
			},
			map[string]any{
				"status": "ready",
				"ssh": map[string]any{
					"on":      true,
					"running": true,
					"answers": true,
					"address": "127.0.0.1",
					"port":    8022,
				},
				"checked_at": time.Now().Unix(),
			},
		); err != nil {
			t.Fatalf("worker ready heartbeat: %v", err)
		}
	}

	// 5. `machine wait` resolves the online worker and exits 0.
	out, err = runCLI("machine", "wait", "--tag", "job-42", "--timeout", "5s", "--json")
	if err != nil {
		t.Fatalf("machine wait match: %v\n%s", err, out)
	}
	var waitRes api.MachineWaitResponse
	if err := json.Unmarshal([]byte(out), &waitRes); err != nil {
		t.Fatalf("unmarshal wait response: %v\n%s", err, out)
	}
	if waitRes.Device.ID != joinRes.DeviceID || waitRes.Alias != "worker-0" {
		t.Fatalf("unexpected wait response: %+v", waitRes)
	}

	// 6. `hearth leave` cleans up workerDir cleanly.
	out, err = runCLI("leave", "--state-dir", workerDir)
	if err != nil {
		t.Fatalf("leave: %v\n%s", err, out)
	}
	if _, err := os.Stat(workerDir); !os.IsNotExist(err) {
		t.Fatalf("workerDir %s still exists after leave", workerDir)
	}

	// 7. `hearth run` exports HEARTH_HOME, forwards child exit code, and cleans up.
	runDir := filepath.Join(t.TempDir(), "worker-run")
	_, err = runCLI("run",
		"--server", httpServer.URL,
		"--key", issued.RawKey,
		"--alias", "runner-0",
		"--tag", "run-tag",
		"--state-dir", runDir,
		"--no-daemon",
		"--",
		"sh", "-c", `test "$HEARTH_HOME" = "`+runDir+`" && exit 42`,
	)
	ec = nil
	if !errors.As(err, &ec) || ec.code != 42 {
		t.Fatalf("hearth run exit code: got %v, want exitCodeError(42)", err)
	}
	if _, err := os.Stat(runDir); !os.IsNotExist(err) {
		t.Fatalf("runDir %s still exists after hearth run", runDir)
	}

	// 8. Revoke enrollment key.
	out, err = runCLI("machine", "enroll-key", "revoke", "ci-pool", "--revoke-devices", "--json")
	if err != nil {
		t.Fatalf("enroll-key revoke: %v\n%s", err, out)
	}
	var revResp api.RevokeEnrollKeyResponse
	if err := json.Unmarshal([]byte(out), &revResp); err != nil {
		t.Fatalf("unmarshal revoke response: %v\n%s", err, out)
	}
	if revResp.ID != issued.ID {
		t.Fatalf("revoke returned id=%q, want %q", revResp.ID, issued.ID)
	}
}
