package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/internal/mcpserver"
)

func TestLimitedBuffer(t *testing.T) {
	b := newLimitedBuffer(5)
	if _, err := b.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if b.truncated || b.String() != "abc" || b.total != 3 {
		t.Fatalf("after abc: %+v %q", b, b.String())
	}
	if _, err := b.Write([]byte("defgh")); err != nil {
		t.Fatal(err)
	}
	if !b.truncated || b.String() != "abcde" || b.total != 8 {
		t.Fatalf("after defgh: truncated=%v total=%d str=%q", b.truncated, b.total, b.String())
	}
}

func TestBuildRemoteCommand(t *testing.T) {
	if _, err := buildRemoteCommand("   ", "", nil, ""); err == nil {
		t.Fatal("expected error for empty command")
	}
	if _, err := buildRemoteCommand("echo hi", "", map[string]string{"BAD-KEY": "1"}, ""); err == nil {
		t.Fatal("expected error for invalid env key")
	}
	script, err := buildRemoteCommand("echo $FOO", "/tmp/my dir", map[string]string{"FOO": "bar baz", "A": "1"}, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"export HEARTH_USER='alice@example.com'",
		"export A='1'",
		"export FOO='bar baz'",
		"cd '/tmp/my dir'",
		"echo $FOO",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script missing %q:\n%s", want, script)
		}
	}
}

func TestInstallAGYMCP(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AGY_HOME", tmp)
	t.Setenv("HEARTH_HOME", filepath.Join(tmp, "custom-hearth"))

	// Seed an existing MCP server to ensure installAGYMCP preserves it.
	cfgPath := filepath.Join(tmp, "mcp_config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"mcpServers":{"other":{"command":"other-bin"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	ok, err := installAGYMCP("/usr/local/bin/hearth", true)
	if err != nil || !ok {
		t.Fatalf("installAGYMCP = %v, %v", ok, err)
	}

	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if _, hasOther := doc.MCPServers["other"]; !hasOther {
		t.Fatalf("existing server 'other' was removed: %s", string(b))
	}
	h, hasHearth := doc.MCPServers["hearth"]
	if !hasHearth {
		t.Fatalf("hearth server missing: %s", string(b))
	}
	if h.Command != "/usr/local/bin/hearth" || len(h.Args) != 1 || h.Args[0] != "mcp" {
		t.Fatalf("unexpected hearth entry: %+v", h)
	}
	if h.Env["HEARTH_HOME"] != filepath.Join(tmp, "custom-hearth") {
		t.Fatalf("expected custom HEARTH_HOME in env, got %+v", h.Env)
	}
	if !mcpRegistered("agy") {
		t.Fatal("mcpRegistered(agy) = false, want true")
	}
}

func TestRunOnMachineLocal(t *testing.T) {
	tmp := t.TempDir()
	e := &client.Engine{Home: tmp, Cfg: &client.Config{DeviceID: "dev-local", DeviceName: "local-box"}}

	res, err := runOnMachine(context.Background(), e, mcpserver.RemoteExecRequest{
		Machine: "local",
		Cwd:     tmp,
		Env:     map[string]string{"GREETING": "hello-hearth"},
		Command: "pwd && echo $GREETING && echo warn >&2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.Route != "local" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.Stdout, tmp) || !strings.Contains(res.Stdout, "hello-hearth") {
		t.Fatalf("unexpected stdout: %q", res.Stdout)
	}
	if !strings.Contains(res.Stderr, "warn") {
		t.Fatalf("unexpected stderr: %q", res.Stderr)
	}

	// Non-zero exit code should return ExitCode without an RPC error.
	res2, err := runOnMachine(context.Background(), e, mcpserver.RemoteExecRequest{
		Machine: "local",
		Command: "exit 7",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.ExitCode != 7 {
		t.Fatalf("ExitCode = %d, want 7", res2.ExitCode)
	}

	// Timeout should set TimedOut=true and ExitCode=124.
	res3, err := runOnMachine(context.Background(), e, mcpserver.RemoteExecRequest{
		Machine:    "local",
		Command:    "sleep 5",
		TimeoutSec: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res3.TimedOut || res3.ExitCode != 124 {
		t.Fatalf("expected timeout (124), got %+v", res3)
	}
}

func TestBuildJobScriptLifecycle(t *testing.T) {
	runtimeDir := t.TempDir()
	runSH := func(script string) string {
		t.Helper()
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+runtimeDir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("sh failed: %v\noutput:\n%s\nscript:\n%s", err, string(out), script)
		}
		return string(out)
	}

	// 1. Start a quick job that writes 3 lines and exits 0.
	jobID, startScript, err := buildJobScript(mcpserver.RemoteJobRequest{
		Action:  "start",
		JobID:   "job-quick-1",
		Command: "echo line1; echo line2; echo line3",
	}, runtimeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	out := runSH(startScript)
	if !strings.Contains(out, "job_id: job-quick-1") {
		t.Fatalf("unexpected start output: %s", out)
	}

	// Poll until job finishes (should take < 200ms).
	_, statusScript, err := buildJobScript(mcpserver.RemoteJobRequest{Action: "status", JobID: jobID}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var stOut string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stOut = runSH(statusScript)
		if strings.Contains(stOut, "state: exited") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(stOut, "state: exited") || !strings.Contains(stOut, "exit_code: 0") {
		t.Fatalf("job did not finish cleanly:\n%s", stOut)
	}

	// 2. List jobs.
	_, listScript, err := buildJobScript(mcpserver.RemoteJobRequest{Action: "list"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if listOut := runSH(listScript); !strings.Contains(listOut, "job-quick-1") {
		t.Fatalf("list missing job-quick-1:\n%s", listOut)
	}

	// 3. Read tail logs and offset logs.
	_, tailScript, err := buildJobScript(mcpserver.RemoteJobRequest{Action: "logs", JobID: jobID, TailLines: 2}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	tailOut := runSH(tailScript)
	if !strings.Contains(tailOut, "line2") || !strings.Contains(tailOut, "line3") || strings.Contains(tailOut, "line1") {
		t.Fatalf("unexpected tail output:\n%s", tailOut)
	}

	_, offScript, err := buildJobScript(mcpserver.RemoteJobRequest{Action: "logs", JobID: jobID, OffsetBytes: 6}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	offOut := runSH(offScript)
	if !strings.Contains(offOut, "line2") {
		t.Fatalf("unexpected offset log output:\n%s", offOut)
	}

	// 4. Start a long-running job and stop it.
	sleepID, sleepScript, err := buildJobScript(mcpserver.RemoteJobRequest{
		Action:  "start",
		JobID:   "job-sleep-1",
		Command: "sleep 30",
	}, runtimeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	runSH(sleepScript)

	_, stSleepScript, _ := buildJobScript(mcpserver.RemoteJobRequest{Action: "status", JobID: sleepID}, "", "")
	if got := runSH(stSleepScript); !strings.Contains(got, "state: running") {
		t.Fatalf("expected sleep job running, got:\n%s", got)
	}

	_, stopScript, err := buildJobScript(mcpserver.RemoteJobRequest{Action: "stop", JobID: sleepID}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := runSH(stopScript); !strings.Contains(got, "stopped") {
		t.Fatalf("expected stopped output, got:\n%s", got)
	}
}

func TestRunOnMachinesLocalBatch(t *testing.T) {
	tmp := t.TempDir()
	e := &client.Engine{Home: tmp, Cfg: &client.Config{DeviceID: "dev-local", DeviceName: "local-box"}}

	res, err := runOnMachines(context.Background(), e, mcpserver.BatchExecRequest{
		Machines:    []string{"local", "local-box"},
		Command:     "echo batch-ok",
		Cwd:         tmp,
		Concurrency: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 2 || res.Succeeded != 2 || res.Failed != 0 {
		t.Fatalf("unexpected batch result: %+v", res)
	}
	for _, item := range res.Results {
		if item.Error != "" || item.Result.ExitCode != 0 || !strings.Contains(item.Result.Stdout, "batch-ok") {
			t.Fatalf("unexpected item: %+v", item)
		}
	}
	formatted := formatBatchCLI(res)
	if !strings.Contains(formatted, "batch: 2/2 succeeded, 0 failed") || !strings.Contains(formatted, "batch-ok") {
		t.Fatalf("unexpected formatted batch output:\n%s", formatted)
	}
}

func TestReadRemoteFileAndListRemoteDirLocal(t *testing.T) {
	tmp := t.TempDir()
	e := &client.Engine{Home: tmp, Cfg: &client.Config{DeviceID: "dev-local", DeviceName: "local-box"}}

	txtPath := filepath.Join(tmp, "sample.txt")
	if err := os.WriteFile(txtPath, []byte("alpha\nbeta\ngamma\ndelta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(tmp, "blob.bin")
	if err := os.WriteFile(binPath, []byte{0x7f, 'E', 'L', 'F', 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(tmp, "subdir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Read slice of lines 2..3.
	out, err := readRemoteFile(context.Background(), e, mcpserver.ReadRemoteFileRequest{
		Machine:   "local",
		Path:      txtPath,
		StartLine: 2,
		Limit:     2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "total_lines: 4") || !strings.Contains(out, "2: beta") || !strings.Contains(out, "3: gamma") || strings.Contains(out, "1: alpha") || strings.Contains(out, "4: delta") {
		t.Fatalf("unexpected read_remote_file output:\n%s", out)
	}

	// Binary file detection.
	binOut, err := readRemoteFile(context.Background(), e, mcpserver.ReadRemoteFileRequest{
		Machine: "local",
		Path:    binPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(binOut, "binary: true") {
		t.Fatalf("expected binary detection, got:\n%s", binOut)
	}

	// Directory returns helpful error.
	if _, err := readRemoteFile(context.Background(), e, mcpserver.ReadRemoteFileRequest{Machine: "local", Path: subDir}); err == nil {
		t.Fatal("expected error reading directory as file")
	}

	// List directory.
	dirOut, err := listRemoteDir(context.Background(), e, mcpserver.ListRemoteDirRequest{
		Machine: "local",
		Path:    tmp,
		Limit:   10,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"sample.txt", "blob.bin", "subdir", "total_entries: 3 (shown: 3)"} {
		if !strings.Contains(dirOut, want) {
			t.Errorf("list_remote_dir missing %q:\n%s", want, dirOut)
		}
	}

	// List directory with tight limit.
	limOut, err := listRemoteDir(context.Background(), e, mcpserver.ListRemoteDirRequest{
		Machine: "local",
		Path:    tmp,
		Limit:   1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(limOut, "total_entries: 3 (shown: 1)") {
		t.Fatalf("expected shown: 1, got:\n%s", limOut)
	}
}

func TestParseForwardSpec(t *testing.T) {
	cases := []struct {
		spec    string
		bind    string
		reverse bool
		wantArg string
		wantErr bool
	}{
		{"8000", "127.0.0.1", false, "127.0.0.1:8000:127.0.0.1:8000", false},
		{"8080:8000", "127.0.0.1", false, "127.0.0.1:8080:127.0.0.1:8000", false},
		{"8080:10.0.0.5:8000", "127.0.0.1", false, "127.0.0.1:8080:10.0.0.5:8000", false},
		{"0.0.0.0:8080:127.0.0.1:8000", "127.0.0.1", false, "0.0.0.0:8080:127.0.0.1:8000", false},
		{"9000:3000", "127.0.0.1", true, "127.0.0.1:9000:127.0.0.1:3000", false},
		{"0", "127.0.0.1", false, "", true},
		{"70000:80", "127.0.0.1", false, "", true},
		{"a:b:c:d:e", "127.0.0.1", false, "", true},
		{"", "127.0.0.1", false, "", true},
	}
	for _, tc := range cases {
		arg, disp, err := parseForwardSpec(tc.spec, tc.bind, tc.reverse)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseForwardSpec(%q) succeeded (%q), want error", tc.spec, arg)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseForwardSpec(%q) unexpected error: %v", tc.spec, err)
			continue
		}
		if arg != tc.wantArg {
			t.Errorf("parseForwardSpec(%q) = %q, want %q", tc.spec, arg, tc.wantArg)
		}
		if tc.reverse && !strings.HasPrefix(disp, "remote ") {
			t.Errorf("reverse display = %q", disp)
		}
		if !tc.reverse && !strings.HasPrefix(disp, "local ") {
			t.Errorf("local display = %q", disp)
		}
	}
}

func TestListMachinesSummarySurfacesSSHDown(t *testing.T) {
	home := t.TempDir()
	now := time.Now().Unix()
	devices := []api.Device{
		{ID: "self-id", Name: "macbook", Status: "active", Online: true, LastSeen: now},
		{
			ID:       "down-id",
			Name:     "gpu-container",
			Alias:    "gpu-a",
			Status:   "active",
			Online:   true,
			LastSeen: now,
			Env: map[string]any{
				"status": "error",
				"ssh": map[string]any{
					"status": "down",
					"detail": "no sshd on this machine",
				},
			},
		},
		{
			ID:       "off-id",
			Name:     "mac-mini",
			Status:   "active",
			Online:   true,
			LastSeen: now,
			Env: map[string]any{
				"status": "ok",
				"ssh": map[string]any{
					"status": "off",
				},
			},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/devices":
			_ = json.NewEncoder(w).Encode(devices)
		case "/v1/relay/status":
			_ = json.NewEncoder(w).Encode(map[string][]string{"devices": {}})
		case "/v1/secrets":
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	e := &client.Engine{
		Home: home,
		Cfg:  &client.Config{Server: srv.URL, Email: "alice@example.com", DeviceID: "self-id", DeviceName: "macbook"},
		API:  client.NewAPI(srv.URL, "tok", srv.Client()),
	}
	out, err := listMachinesSummary(context.Background(), e, false, "")
	if err != nil {
		t.Fatalf("listMachinesSummary: %v", err)
	}
	if !strings.Contains(out, "ssh:down (no sshd on this machine)") {
		t.Fatalf("expected ssh:down detail for broken container, got:\n%s", out)
	}
	if !strings.Contains(out, "mac-mini (mac-mini) | online | ssh:off") {
		t.Fatalf("expected ssh:off for machine with SSH disabled, got:\n%s", out)
	}
}

func TestCollectOnboardAddsSSHNextStepWhenSSHDNotRunning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HEARTH_HOME", home)
	t.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "1")
	t.Setenv("HOME", t.TempDir())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		case "/v1/teams", "/v1/devices", "/v1/secrets":
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if err := client.SaveConfig(home, &client.Config{
		Server:     srv.URL,
		Email:      "alice@example.com",
		DeviceID:   "dev-1",
		DeviceName: "container-1",
		Token:      "tok",
		Scope:      api.ScopeWorker,
	}); err != nil {
		t.Fatal(err)
	}
	on := true
	ucfg, _ := client.UserConfig(home)
	ucfg.SSH = &library.SSHConfig{Enabled: &on}
	if err := client.SaveUserConfig(home, ucfg); err != nil {
		t.Fatal(err)
	}
	// Record an ssh state with a last_error and no running sshd.
	if err := os.MkdirAll(filepath.Join(home, "ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "ssh", "state.json"), []byte(`{"last_error":"no sshd on this machine"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	st := collectOnboard()
	foundSSH := false
	for _, n := range st.Next {
		if n.ID == "ssh" {
			foundSSH = true
			if !strings.Contains(n.Why, "no sshd on this machine") || n.Command != "hearth ssh status" {
				t.Fatalf("unexpected ssh nextStep: %+v", n)
			}
		}
	}
	if !foundSSH {
		t.Fatalf("expected ssh nextStep when SSHOn && !Running, got %+v", st.Next)
	}
}

func generateTestEd25519Key(t *testing.T, privPath, comment string) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(privPath, pem.EncodeToMemory(blk), 0o600); err != nil {
		t.Fatal(err)
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " " + comment
}

// TestBuiltinSSHDChildSessionResolvesWorkspaceFallback verifies the cross-track
// integration between Track A's detached `hearth _sshd` and Track B's exclusive
// workspace home fallback:
//  1. `_sshd` strips daemon-inherited HEARTH_DAEMON / HEARTH_HOME /
//     HEARTH_NO_WORKSPACE_DISCOVERY so an SSH session landing in $HOME resolves
//     an exclusive workspace login at $HOME/workspace/.hearth via client.Home().
//  2. When authorized_keys carries environment="HEARTH_USER=...,HEARTH_HOME=...",
//     `_sshd` injects those overrides and `hearth whoami` honors the explicit home.
func TestBuiltinSSHDChildSessionResolvesWorkspaceFallback(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh client not installed")
	}
	binDir := t.TempDir()
	hearthBin := filepath.Join(binDir, "hearth")
	if out, err := exec.Command("go", "build", "-o", hearthBin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build hearth binary: %v\n%s", err, string(out))
	}

	fakeHome := t.TempDir()
	// Set up an exclusive workspace login at <fakeHome>/workspace/.hearth (and NO <fakeHome>/.hearth/config.json).
	wsDir := filepath.Join(fakeHome, "workspace")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)
	t.Setenv("HEARTH_HOME", "")
	t.Setenv("HEARTH_USER", "")
	t.Setenv("HEARTH_WORKSPACE", "")
	t.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "")

	wsHome, err := client.InitWorkspace(wsDir)
	if err != nil {
		t.Fatalf("InitWorkspace: %v", err)
	}
	host, _ := os.Hostname()
	aliceCfg := &client.Config{
		Server:     "https://hearth.example.com",
		Email:      "alice@example.com",
		DeviceID:   "dev-alice",
		DeviceName: host,
		Token:      "tok-alice",
	}
	if err := client.SaveConfig(wsHome, aliceCfg); err != nil {
		t.Fatal(err)
	}
	client.RememberSetupWorkspace(wsHome, aliceCfg)

	// Set up a second key with explicit authorized_keys environment= override (shared mode).
	bobHome := filepath.Join(fakeHome, "shared-bob", ".hearth")
	if err := os.MkdirAll(bobHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := client.SaveConfig(bobHome, &client.Config{
		Server:     "https://hearth.example.com",
		Email:      "bob@example.com",
		DeviceID:   "dev-bob",
		DeviceName: host,
		Token:      "tok-bob",
	}); err != nil {
		t.Fatal(err)
	}

	sshTmp := t.TempDir()
	hostKey := filepath.Join(sshTmp, "host_ed25519")
	hostPub := generateTestEd25519Key(t, hostKey, "test-host")
	aliceKey := filepath.Join(sshTmp, "alice_ed25519")
	alicePub := generateTestEd25519Key(t, aliceKey, "alice")
	bobKey := filepath.Join(sshTmp, "bob_ed25519")
	bobPub := generateTestEd25519Key(t, bobKey, "bob")

	authFile := filepath.Join(sshTmp, "authorized_keys")
	authBody := fmt.Sprintf(
		"%s\nenvironment=\"HEARTH_USER=bob@example.com\",environment=\"HEARTH_HOME=%s\" %s\n",
		alicePub, bobHome, bobPub,
	)
	if err := os.WriteFile(authFile, []byte(authBody), 0o600); err != nil {
		t.Fatal(err)
	}

	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}

	knownHosts := filepath.Join(sshTmp, "known_hosts")
	if err := os.WriteFile(knownHosts, []byte(fmt.Sprintf("[127.0.0.1]:%d %s\n", port, hostPub)), 0o600); err != nil {
		t.Fatal(err)
	}

	// Launch real `hearth _sshd` with daemon-like polluted env to confirm `_sshd`
	// skips PersistentPreRunE and strips daemon-internal env vars in child sessions.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sshdCmd := exec.CommandContext(ctx, hearthBin,
		"_sshd",
		"--listen", fmt.Sprintf("127.0.0.1:%d", port),
		"--host-key", hostKey,
		"--authorized-keys", authFile,
		"--user", u.Username,
		"--permit-user-env", "HEARTH_USER,HEARTH_HOME",
	)
	sshdCmd.Env = append(os.Environ(),
		"HOME="+fakeHome,
		"HEARTH_DAEMON=1",
		"HEARTH_NO_WORKSPACE_DISCOVERY=1",
		"HEARTH_HOME="+filepath.Join(fakeHome, "polluted-daemon-home"),
	)
	if err := sshdCmd.Start(); err != nil {
		t.Fatalf("start hearth _sshd: %v", err)
	}
	defer func() {
		cancel()
		_ = sshdCmd.Wait()
	}()

	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 100*time.Millisecond); err == nil {
			_ = c.Close()
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("hearth _sshd did not listen on 127.0.0.1:%d", port)
	}

	runSSH := func(keyPath, remoteCmd string) string {
		t.Helper()
		out, err := exec.Command("ssh",
			"-F", "/dev/null",
			"-i", keyPath,
			"-o", "IdentitiesOnly=yes",
			"-o", "BatchMode=yes",
			"-o", "UserKnownHostsFile="+knownHosts,
			"-o", "StrictHostKeyChecking=yes",
			"-o", "LogLevel=ERROR",
			"-p", strconv.Itoa(port),
			"-T", u.Username+"@127.0.0.1",
			remoteCmd,
		).CombinedOutput()
		if err != nil {
			t.Fatalf("ssh %q failed: %v\n%s", remoteCmd, err, string(out))
		}
		return string(out)
	}

	// 1) Alice connects -> lands in fakeHome (outside workspace), daemon env vars stripped ->
	//    Track B's client.Home() fallback resolves <fakeHome>/workspace/.hearth!
	aliceCmd := fmt.Sprintf(`printf 'ENV=%%s|%%s|%%s\nPWD=%%s\n' "${HEARTH_DAEMON:-}" "${HEARTH_NO_WORKSPACE_DISCOVERY:-}" "${HEARTH_HOME:-}" "$(pwd)"; %s whoami; %s daemon rc status`,
		shellQuote(hearthBin), shellQuote(hearthBin))
	aliceOut := runSSH(aliceKey, aliceCmd)
	if !strings.Contains(aliceOut, "ENV=||") {
		t.Fatalf("daemon env vars leaked into child session:\n%s", aliceOut)
	}
	if !strings.Contains(aliceOut, "alice@example.com") || !strings.Contains(aliceOut, wsHome) {
		t.Fatalf("expected exclusive workspace fallback to resolve alice@example.com (%s), got:\n%s", wsHome, aliceOut)
	}

	// 2) Bob connects with authorized_keys environment= -> explicit HEARTH_HOME/HEARTH_USER honored!
	bobCmd := fmt.Sprintf(`%s whoami; %s daemon rc status`, shellQuote(hearthBin), shellQuote(hearthBin))
	bobOut := runSSH(bobKey, bobCmd)
	if !strings.Contains(bobOut, "bob@example.com") || !strings.Contains(bobOut, bobHome) {
		t.Fatalf("expected authorized_keys env override to resolve bob@example.com (%s), got:\n%s", bobHome, bobOut)
	}
}
