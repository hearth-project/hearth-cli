package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hearth-project/hearth-cli/internal/client"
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
