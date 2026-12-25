package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/mcpserver"
)

const (
	defaultExecTimeoutSec = 60
	maxExecTimeoutSec     = 600
	defaultMaxOutputBytes = 32 * 1024
	maxAllowedOutputBytes = 512 * 1024
)

var (
	envKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	jobIDRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// limitedBuffer captures up to max bytes and tracks truncation and total length.
type limitedBuffer struct {
	buf       bytes.Buffer
	max       int
	total     int
	truncated bool
}

func newLimitedBuffer(max int) *limitedBuffer {
	if max <= 0 {
		max = defaultMaxOutputBytes
	}
	return &limitedBuffer{max: max}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.total += len(p)
	if b.buf.Len() < b.max {
		rem := b.max - b.buf.Len()
		if len(p) <= rem {
			b.buf.Write(p)
		} else {
			b.buf.Write(p[:rem])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

func validEnvKey(k string) bool { return envKeyRE.MatchString(k) }

func validJobID(id string) bool { return jobIDRE.MatchString(id) }

func generateJobID() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// buildRemoteCommand wraps a user command with optional env exports and cd.
func buildRemoteCommand(command, cwd string, env map[string]string, hearthUser string) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", errors.New("command is required")
	}
	var b strings.Builder
	if hearthUser != "" {
		fmt.Fprintf(&b, "export HEARTH_USER=%s\n", shellQuote(hearthUser))
	}
	if len(env) > 0 {
		keys := make([]string, 0, len(env))
		for k := range env {
			if !validEnvKey(k) {
				return "", fmt.Errorf("invalid environment variable name %q", k)
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "export %s=%s\n", k, shellQuote(env[k]))
		}
	}
	if cwd != "" {
		fmt.Fprintf(&b, "cd %s || exit $?\n", shellQuote(cwd))
	}
	b.WriteString(command)
	return b.String(), nil
}

// deviceWorkspace returns the workspace reported by a device, if any.
func deviceWorkspace(d api.Device) string {
	ws, _ := d.Machine["workspace"].(string)
	return ws
}

// deviceHardwareSummary returns a concise OS/arch/GPU summary from device facts.
func deviceHardwareSummary(d api.Device) string {
	f, _ := d.Machine["facts"].(map[string]any)
	if len(f) == 0 {
		return "-"
	}
	osName, _ := f["os"].(string)
	arch, _ := f["arch"].(string)
	hw := strings.TrimSpace(osName + "/" + arch)
	if hw == "/" {
		hw = ""
	}
	gpuName, _ := f["gpu_name"].(string)
	if gpuName == "" {
		gpuName, _ = f["gpu"].(string)
	}
	if gpuName != "" {
		cnt, _ := f["gpu_count"].(float64)
		gpu := gpuName
		if cnt > 0 {
			gpu = fmt.Sprintf("%dx%s", int(cnt), gpuName)
		}
		if hw != "" {
			hw += " " + gpu
		} else {
			hw = gpu
		}
	}
	if hw == "" {
		return "-"
	}
	return hw
}

// listMachinesSummary formats active machines in the account for MCP/CLI,
// including tags and live GPU/CPU/RAM/disk resources from recent heartbeats.
func listMachinesSummary(_ context.Context, e *client.Engine, onlineOnly bool, tag string) (string, error) {
	ds, err := e.API.Devices()
	if err != nil {
		return "", err
	}
	eps, _ := e.SSHEndpoints()
	epByID := map[string]client.SSHEndpoint{}
	for _, ep := range eps {
		epByID[ep.DeviceID] = ep
	}
	relayed := map[string]bool{}
	if ids, err := e.RelayDevices(); err == nil {
		for _, id := range ids {
			relayed[id] = true
		}
	}
	aliases := deviceAliases(e, ds)
	online := e.OnlineDevices()

	var b strings.Builder
	count := 0
	for _, d := range ds {
		if d.Status != "" && d.Status != "active" {
			continue
		}
		isSelf := d.ID == e.Cfg.DeviceID
		_, isOnline := online[d.ID]
		if isSelf {
			isOnline = true
		}
		if onlineOnly && !isOnline {
			continue
		}
		if tag != "" && !client.HasTag(e.Home, d, tag) {
			continue
		}
		count++
		alias := aliases[d.ID]
		if alias == "" {
			alias = d.Name
		}
		state := "offline"
		if isOnline {
			state = "online"
		}
		sshInfo := "ssh:off"
		if isSelf {
			sshInfo = "local"
		} else if ep, ok := epByID[d.ID]; ok {
			if relayed[d.ID] {
				sshInfo = fmt.Sprintf("ssh:%s:%d (relay-ready)", ep.Address, ep.Port)
			} else {
				sshInfo = fmt.Sprintf("ssh:%s:%d", ep.Address, ep.Port)
			}
		} else if envSSH, ok := d.Env["ssh"].(map[string]any); ok {
			if st, _ := envSSH["status"].(string); st == "down" {
				if detail, _ := envSSH["detail"].(string); strings.TrimSpace(detail) != "" {
					sshInfo = fmt.Sprintf("ssh:down (%s)", strings.TrimSpace(detail))
				} else {
					sshInfo = "ssh:down"
				}
			}
		}
		selfTag := ""
		if isSelf {
			selfTag = " [this machine]"
		}
		ws := deviceWorkspace(d)
		if ws == "" {
			ws = "-"
		}
		tags := client.DeviceTags(e.Home, d)
		tagPart := ""
		if len(tags) > 0 {
			tagPart = " | tags: " + strings.Join(tags, ",")
		}
		resSummary := client.FormatResourceMap(d.Health["resources"])
		if resSummary == "" && isSelf {
			resSummary = client.FormatResources(client.SampleResources(e.Home))
		}
		resPart := ""
		if resSummary != "" {
			resPart = " | res: " + resSummary
		}
		toolsSummary := client.FormatToolsMap(d.Health["tools"])
		if toolsSummary == "" && isSelf {
			toolsSummary = client.FormatTools(client.ProbeLocalTools())
		}
		toolsPart := ""
		if toolsSummary != "" {
			toolsPart = " | tools: " + toolsSummary
		}
		fmt.Fprintf(&b, "- %s (%s)%s | %s | %s | hw: %s%s%s%s | workspace: %s | id: %s\n",
			alias, d.Name, selfTag, state, sshInfo, deviceHardwareSummary(d), tagPart, resPart, toolsPart, ws, d.ID[:min(8, len(d.ID))])
	}
	if count == 0 {
		if tag != "" {
			return fmt.Sprintf("No matching machines found with tag %q.", tag), nil
		}
		if onlineOnly {
			return "No online machines found.", nil
		}
		return "No active machines found in this Hearth account.", nil
	}
	return b.String(), nil
}

// runOnMachine executes a command synchronously on a remote machine (or locally
// when machine is "local" or names this machine) and captures bounded output.
func runOnMachine(ctx context.Context, e *client.Engine, req mcpserver.RemoteExecRequest) (mcpserver.RemoteExecResult, error) {
	target := strings.TrimSpace(req.Machine)
	if target == "" {
		return mcpserver.RemoteExecResult{}, errors.New("machine is required (call list_machines first)")
	}
	if strings.TrimSpace(req.Command) == "" {
		return mcpserver.RemoteExecResult{}, errors.New("command is required")
	}
	timeoutSec := req.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultExecTimeoutSec
	}
	if timeoutSec > maxExecTimeoutSec {
		timeoutSec = maxExecTimeoutSec
	}
	maxBytes := req.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxOutputBytes
	}
	if maxBytes > maxAllowedOutputBytes {
		maxBytes = maxAllowedOutputBytes
	}

	execCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	// Local execution path if targeting "local" or this machine itself.
	if target == "local" || isThisMachine(e, target) {
		cwd := req.Cwd
		if cwd == "" {
			cwd = client.WorkspaceOf(e.Home)
		}
		script, err := buildRemoteCommand(req.Command, cwd, req.Env, "")
		if err != nil {
			return mcpserver.RemoteExecResult{}, err
		}
		start := time.Now()
		cmd := exec.CommandContext(execCtx, "sh", "-c", script)
		stdout, stderr := newLimitedBuffer(maxBytes), newLimitedBuffer(maxBytes)
		cmd.Stdout, cmd.Stderr = stdout, stderr
		err = cmd.Run()
		res := mcpserver.RemoteExecResult{
			Machine:         thisAlias(e),
			Route:           "local",
			Cwd:             cwd,
			DurationMs:      time.Since(start).Milliseconds(),
			Stdout:          stdout.String(),
			Stderr:          stderr.String(),
			StdoutTruncated: stdout.truncated,
			StderrTruncated: stderr.truncated,
		}
		if execCtx.Err() == context.DeadlineExceeded {
			res.TimedOut = true
			res.ExitCode = 124
			return res, nil
		}
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				res.ExitCode = ee.ExitCode()
			} else {
				return res, err
			}
		}
		return res, nil
	}

	if _, err := e.PublishDeviceKey(); err != nil {
		return mcpserver.RemoteExecResult{}, fmt.Errorf("publish device SSH key: %w", err)
	}
	eps, err := e.SSHEndpoints()
	if err != nil {
		return mcpserver.RemoteExecResult{}, err
	}
	if err := e.WriteKnownHosts(eps); err != nil {
		return mcpserver.RemoteExecResult{}, err
	}
	ep, err := findSSHTarget(e, eps, target)
	if err != nil {
		return mcpserver.RemoteExecResult{}, err
	}
	bin, err := exec.LookPath("ssh")
	if err != nil {
		return mcpserver.RemoteExecResult{}, errors.New("no ssh client on this machine")
	}

	// Default cwd to the remote device's reported workspace when not specified.
	cwd := req.Cwd
	label := ep.Name
	if ds, err := e.API.Devices(); err == nil {
		aliases := deviceAliases(e, ds)
		if a := aliases[ep.DeviceID]; a != "" && a != ep.Name {
			label = a + " (" + ep.Name + ")"
		}
		if cwd == "" {
			for _, d := range ds {
				if d.ID == ep.DeviceID {
					cwd = deviceWorkspace(d)
					break
				}
			}
		}
	}

	// If cwd was auto-filled from device workspace, fall back silently if that
	// directory does not exist on the remote host; if user explicitly passed
	// req.Cwd, fail if cd fails.
	remoteScript, err := buildRemoteCommand(req.Command, req.Cwd, req.Env, e.Cfg.Email)
	if err != nil {
		return mcpserver.RemoteExecResult{}, err
	}
	if req.Cwd == "" && cwd != "" {
		remoteScript = fmt.Sprintf("if [ -d %s ]; then cd %s; fi\n%s", shellQuote(cwd), shellQuote(cwd), remoteScript)
	}

	args := append([]string{}, sshArgs(e.Home, ep)...)
	args = append(args,
		"-T",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
	)
	addr, opts, ok, relayed := sshRoute(e, ep, 3*time.Second)
	route := "direct"
	if relayed {
		route = "relay"
		args = append(args, opts...)
	} else if !ok {
		route = "fallback"
	}
	args = append(args, ep.User+"@"+addr, "sh -c "+shellQuote(remoteScript))

	start := time.Now()
	cmd := exec.CommandContext(execCtx, bin, args...)
	stdout, stderr := newLimitedBuffer(maxBytes), newLimitedBuffer(maxBytes)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()

	res := mcpserver.RemoteExecResult{
		Machine:         label,
		Route:           route,
		Cwd:             cwd,
		DurationMs:      time.Since(start).Milliseconds(),
		Stdout:          stdout.String(),
		Stderr:          stderr.String(),
		StdoutTruncated: stdout.truncated,
		StderrTruncated: stderr.truncated,
	}
	if execCtx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = 124
		return res, nil
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.ExitCode = ee.ExitCode()
			return res, nil
		}
		return res, err
	}
	return res, nil
}

// buildJobScript produces the POSIX shell script executed on the remote host
// to implement start / status / logs / list / stop for detached jobs.
func buildJobScript(req mcpserver.RemoteJobRequest, defaultCwd, hearthUser string) (string, string, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	const rootExpr = `"${XDG_RUNTIME_DIR:-/tmp}/hearth-jobs-$(id -u)"`

	switch action {
	case "start":
		if strings.TrimSpace(req.Command) == "" {
			return "", "", errors.New("command is required for action=start")
		}
		jobID := strings.TrimSpace(req.JobID)
		if jobID == "" {
			jobID = generateJobID()
		} else if !validJobID(jobID) {
			return "", "", fmt.Errorf("invalid job_id %q (use letters, digits, ., _, -)", jobID)
		}
		cwd := req.Cwd
		inner, err := buildRemoteCommand(req.Command, cwd, req.Env, hearthUser)
		if err != nil {
			return "", "", err
		}
		if cwd == "" && defaultCwd != "" {
			inner = fmt.Sprintf("if [ -d %s ]; then cd %s; fi\n%s", shellQuote(defaultCwd), shellQuote(defaultCwd), inner)
		}
		script := fmt.Sprintf(`set -e
ROOT=%s
DIR="$ROOT/%s"
if [ -e "$DIR" ]; then
  echo "job_id already exists: %s" >&2
  exit 1
fi
mkdir -p "$DIR"
cat <<'__HEARTH_JOB_CMD__' > "$DIR/cmd.sh"
%s
__HEARTH_JOB_CMD__
chmod 700 "$DIR/cmd.sh"
printf '%%s\n' %s > "$DIR/command.txt"
date -u +%%Y-%%m-%%dT%%H:%%M:%%SZ > "$DIR/started_at"
cat <<'__HEARTH_JOB_WRAP__' > "$DIR/run.sh"
#!/bin/sh
DIR="$1"
sh "$DIR/cmd.sh"
rc=$?
printf '%%s\n' "$rc" > "$DIR/exit_code"
date -u +%%Y-%%m-%%dT%%H:%%M:%%SZ > "$DIR/finished_at"
exit "$rc"
__HEARTH_JOB_WRAP__
chmod 700 "$DIR/run.sh"
if command -v setsid >/dev/null 2>&1; then
  setsid sh "$DIR/run.sh" "$DIR" </dev/null >"$DIR/output.log" 2>&1 &
else
  nohup sh "$DIR/run.sh" "$DIR" </dev/null >"$DIR/output.log" 2>&1 &
fi
PID=$!
printf '%%s\n' "$PID" > "$DIR/pid"
printf 'job_id: %%s\npid: %%s\nlog: %%s\nstarted_at: %%s\n' %s "$PID" "$DIR/output.log" "$(cat "$DIR/started_at")"
`, rootExpr, jobID, jobID, inner, shellQuote(req.Command), shellQuote(jobID))
		return jobID, script, nil

	case "status":
		jobID := strings.TrimSpace(req.JobID)
		if !validJobID(jobID) {
			return "", "", fmt.Errorf("valid job_id is required for action=status (got %q)", jobID)
		}
		tailLines := req.TailLines
		if tailLines <= 0 {
			tailLines = 40
		}
		if tailLines > 1000 {
			tailLines = 1000
		}
		script := fmt.Sprintf(`ROOT=%s
DIR="$ROOT/%s"
if [ ! -d "$DIR" ]; then
  echo "no such job: %s" >&2
  exit 1
fi
PID=$(cat "$DIR/pid" 2>/dev/null || true)
STARTED=$(cat "$DIR/started_at" 2>/dev/null || true)
FINISHED=$(cat "$DIR/finished_at" 2>/dev/null || true)
CMD=$(cat "$DIR/command.txt" 2>/dev/null || true)
STATE="unknown"
EXIT_CODE=""
if [ -f "$DIR/exit_code" ]; then
  EXIT_CODE=$(cat "$DIR/exit_code")
  STATE="exited"
elif [ -n "$PID" ] && kill -0 "$PID" 2>/dev/null; then
  STATE="running"
else
  STATE="stopped"
fi
LOG_BYTES=0
if [ -f "$DIR/output.log" ]; then
  LOG_BYTES=$(wc -c < "$DIR/output.log" | tr -d ' ')
fi
printf 'job_id: %%s\nstate: %%s\npid: %%s\n' %s "$STATE" "$PID"
[ -n "$EXIT_CODE" ] && printf 'exit_code: %%s\n' "$EXIT_CODE"
[ -n "$STARTED" ] && printf 'started_at: %%s\n' "$STARTED"
[ -n "$FINISHED" ] && printf 'finished_at: %%s\n' "$FINISHED"
printf 'log_bytes: %%s\ncommand: %%s\n' "$LOG_BYTES" "$CMD"
if [ -f "$DIR/output.log" ] && [ "$LOG_BYTES" -gt 0 ]; then
  printf '\n--- tail (%d lines) ---\n'
  tail -n %d "$DIR/output.log"
fi
`, rootExpr, jobID, jobID, shellQuote(jobID), tailLines, tailLines)
		return jobID, script, nil

	case "logs":
		jobID := strings.TrimSpace(req.JobID)
		if !validJobID(jobID) {
			return "", "", fmt.Errorf("valid job_id is required for action=logs (got %q)", jobID)
		}
		tailLines := req.TailLines
		if tailLines <= 0 {
			tailLines = 100
		}
		if tailLines > 1000 {
			tailLines = 1000
		}
		if req.OffsetBytes > 0 {
			script := fmt.Sprintf(`ROOT=%s
DIR="$ROOT/%s"
if [ ! -f "$DIR/output.log" ]; then
  echo "no log for job: %s" >&2
  exit 1
fi
LOG_BYTES=$(wc -c < "$DIR/output.log" | tr -d ' ')
printf 'job_id: %%s\noffset_bytes: %d\nnext_offset_bytes: %%s\n\n' %s "$LOG_BYTES"
if [ "$LOG_BYTES" -gt %d ]; then
  tail -c +%d "$DIR/output.log"
fi
`, rootExpr, jobID, jobID, req.OffsetBytes, shellQuote(jobID), req.OffsetBytes, req.OffsetBytes+1)
			return jobID, script, nil
		}
		script := fmt.Sprintf(`ROOT=%s
DIR="$ROOT/%s"
if [ ! -f "$DIR/output.log" ]; then
  echo "no log for job: %s" >&2
  exit 1
fi
LOG_BYTES=$(wc -c < "$DIR/output.log" | tr -d ' ')
printf 'job_id: %%s\nlog_bytes: %%s\n\n' %s "$LOG_BYTES"
tail -n %d "$DIR/output.log"
`, rootExpr, jobID, jobID, shellQuote(jobID), tailLines)
		return jobID, script, nil

	case "list":
		script := fmt.Sprintf(`ROOT=%s
if [ ! -d "$ROOT" ]; then
  echo "no remote jobs"
  exit 0
fi
FOUND=0
for DIR in "$ROOT"/*; do
  [ -d "$DIR" ] || continue
  FOUND=1
  ID=$(basename "$DIR")
  PID=$(cat "$DIR/pid" 2>/dev/null || true)
  STARTED=$(cat "$DIR/started_at" 2>/dev/null || true)
  CMD=$(head -n 1 "$DIR/command.txt" 2>/dev/null | cut -c1-80)
  if [ -f "$DIR/exit_code" ]; then
    STATE="exited($(cat "$DIR/exit_code"))"
  elif [ -n "$PID" ] && kill -0 "$PID" 2>/dev/null; then
    STATE="running"
  else
    STATE="stopped"
  fi
  printf '%%-24s  %%-12s  pid=%%-8s  %%-20s  %%s\n' "$ID" "$STATE" "$PID" "$STARTED" "$CMD"
done
if [ "$FOUND" -eq 0 ]; then
  echo "no remote jobs"
fi
`, rootExpr)
		return "", script, nil

	case "stop":
		jobID := strings.TrimSpace(req.JobID)
		if !validJobID(jobID) {
			return "", "", fmt.Errorf("valid job_id is required for action=stop (got %q)", jobID)
		}
		forceFlag := "0"
		if req.Force {
			forceFlag = "1"
		}
		script := fmt.Sprintf(`ROOT=%s
DIR="$ROOT/%s"
if [ ! -d "$DIR" ]; then
  echo "no such job: %s" >&2
  exit 1
fi
PID=$(cat "$DIR/pid" 2>/dev/null || true)
if [ -z "$PID" ]; then
  echo "job has no pid recorded" >&2
  exit 1
fi
if ! kill -0 "$PID" 2>/dev/null; then
  echo "job %s is already not running (pid $PID)"
  exit 0
fi
kill -TERM -- -"$PID" 2>/dev/null || kill -TERM "$PID" 2>/dev/null || true
sleep 1
if kill -0 "$PID" 2>/dev/null && [ "%s" = "1" ]; then
  kill -KILL -- -"$PID" 2>/dev/null || kill -KILL "$PID" 2>/dev/null || true
  sleep 1
fi
if kill -0 "$PID" 2>/dev/null; then
  echo "sent SIGTERM to job %s (pid $PID), still shutting down (pass force=true for SIGKILL)"
else
  echo "stopped job %s (pid $PID)"
fi
`, rootExpr, jobID, jobID, jobID, forceFlag, jobID, jobID)
		return jobID, script, nil

	default:
		return "", "", fmt.Errorf("unknown action %q (use start, status, logs, list, or stop)", req.Action)
	}
}

// manageRemoteJob executes a remote job control action via runOnMachine.
func manageRemoteJob(ctx context.Context, e *client.Engine, req mcpserver.RemoteJobRequest) (string, error) {
	if strings.TrimSpace(req.Machine) == "" {
		return "", errors.New("machine is required")
	}
	defaultCwd := ""
	if strings.EqualFold(strings.TrimSpace(req.Action), "start") && req.Cwd == "" {
		if req.Machine == "local" || isThisMachine(e, req.Machine) {
			defaultCwd = client.WorkspaceOf(e.Home)
		} else if eps, err := e.SSHEndpoints(); err == nil {
			if ep, err := findSSHTarget(e, eps, req.Machine); err == nil {
				if ds, err := e.API.Devices(); err == nil {
					for _, d := range ds {
						if d.ID == ep.DeviceID {
							defaultCwd = deviceWorkspace(d)
							break
						}
					}
				}
			}
		}
	}
	_, script, err := buildJobScript(req, defaultCwd, e.Cfg.Email)
	if err != nil {
		return "", err
	}
	res, err := runOnMachine(ctx, e, mcpserver.RemoteExecRequest{
		Machine:        req.Machine,
		Command:        script,
		TimeoutSec:     30,
		MaxOutputBytes: 64 * 1024,
	})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", res.ExitCode)
		}
		return "", fmt.Errorf("%s: %s", res.Machine, msg)
	}
	out := strings.TrimSpace(res.Stdout)
	if res.StdoutTruncated {
		out += "\n[output truncated]"
	}
	return fmt.Sprintf("machine: %s (route: %s)\n%s", res.Machine, res.Route, out), nil
}

// copyBetweenMachines delegates to `hearth cp --quiet` so MCP uses the same
// parallel resumable transfer engine as the CLI.
func copyBetweenMachines(ctx context.Context, e *client.Engine, req mcpserver.CopyRequest) (string, error) {
	if strings.TrimSpace(req.Source) == "" || strings.TrimSpace(req.Target) == "" {
		return "", errors.New("source and target are required")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	args := []string{"cp", "--quiet"}
	if req.NoClobber {
		args = append(args, "--no-clobber")
	}
	if req.Force {
		args = append(args, "--force")
	}
	args = append(args, req.Source, req.Target)

	copyCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(copyCtx, exe, args...)
	cmd.Env = append(os.Environ(), "HEARTH_HOME="+e.Home)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return "", fmt.Errorf("hearth cp failed: %s (%w)", text, err)
		}
		return "", fmt.Errorf("hearth cp failed: %w", err)
	}
	if text == "" {
		return fmt.Sprintf("copied %s -> %s", req.Source, req.Target), nil
	}
	return text, nil
}

// sshExecCmd provides non-interactive remote command execution on one machine
// or concurrently across multiple machines (--all / --machines / --tag):
// `hearth exec <machine> -- <command...>`
// `hearth exec --all -- <command...>`
// `hearth exec --machines a,b -- <command...>`
// `hearth exec --tag gpu -- <command...>`
// Also mounted under `hearth ssh exec`.
func sshExecCmd(use string) *cobra.Command {
	var cwd, tag string
	var timeoutSec, maxBytes, concurrency int
	var envPairs, machines []string
	var asJSON, allMachines bool
	c := &cobra.Command{
		Use:   use + " [machine] -- <command...>",
		Short: "Run a non-interactive command on one machine or concurrently across many (--all / --machines / --tag)",
		Long: "Executes a command on one or more Hearth machines over managed SSH (direct or relay automatically),\n" +
			"with optional working directory, timeout, environment variables, and bounded concurrency.\n\n" +
			"  hearth exec gpu-a -- nvidia-smi\n" +
			"  hearth exec gpu-a --cwd /workspace/app --timeout 120 -- pytest -q\n" +
			"  hearth exec --all -- uptime\n" +
			"  hearth exec --machines gpu-a,gpu-b -- nvidia-smi --query-gpu=utilization.gpu --format=csv,noheader\n" +
			"  hearth exec --tag gpu --concurrency 4 -- df -h\n" +
			"  hearth ssh exec gpu-a --json -- uname -a",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			envMap := map[string]string{}
			for _, kv := range envPairs {
				k, v, ok := strings.Cut(kv, "=")
				if !ok || !validEnvKey(k) {
					return fmt.Errorf("invalid --env %q (expected KEY=VALUE)", kv)
				}
				envMap[k] = v
			}

			batchMode := allMachines || len(machines) > 0 || strings.TrimSpace(tag) != ""
			if batchMode {
				command := strings.Join(args, " ")
				res, err := runOnMachines(cmd.Context(), e, mcpserver.BatchExecRequest{
					Machines:       machines,
					Tag:            tag,
					All:            allMachines,
					Command:        command,
					Cwd:            cwd,
					TimeoutSec:     timeoutSec,
					Env:            envMap,
					Concurrency:    concurrency,
					MaxOutputBytes: maxBytes,
				})
				if err != nil {
					return err
				}
				if asJSON {
					b, _ := json.MarshalIndent(res, "", "  ")
					fmt.Println(string(b))
				} else {
					os.Stdout.WriteString(formatBatchCLI(res))
				}
				if res.Failed > 0 {
					os.Exit(1)
				}
				return nil
			}

			if len(args) < 2 {
				return fmt.Errorf("expected <machine> and <command...>, or pass --all / --machines / --tag")
			}
			// Join command args: single arg is passed as a shell command string,
			// multiple args are joined with spaces so `hearth exec host -- ls -la` works naturally.
			command := strings.Join(args[1:], " ")
			res, err := runOnMachine(cmd.Context(), e, mcpserver.RemoteExecRequest{
				Machine:        args[0],
				Command:        command,
				Cwd:            cwd,
				TimeoutSec:     timeoutSec,
				Env:            envMap,
				MaxOutputBytes: maxBytes,
			})
			if err != nil {
				return err
			}
			if asJSON {
				b, _ := json.MarshalIndent(res, "", "  ")
				fmt.Println(string(b))
			} else {
				if res.Stdout != "" {
					os.Stdout.WriteString(res.Stdout)
					if !strings.HasSuffix(res.Stdout, "\n") {
						os.Stdout.WriteString("\n")
					}
				}
				if res.Stderr != "" {
					os.Stderr.WriteString(res.Stderr)
					if !strings.HasSuffix(res.Stderr, "\n") {
						os.Stderr.WriteString("\n")
					}
				}
				if res.TimedOut {
					fmt.Fprintf(os.Stderr, "hearth: command timed out after %ds on %s\n", timeoutSec, res.Machine)
				}
			}
			if res.ExitCode != 0 {
				os.Exit(res.ExitCode)
			}
			return nil
		},
	}
	c.Flags().StringVar(&cwd, "cwd", "", "working directory on the target machine(s)")
	c.Flags().IntVar(&timeoutSec, "timeout", defaultExecTimeoutSec, "per-machine timeout in seconds (max 600)")
	c.Flags().IntVar(&maxBytes, "max-bytes", defaultMaxOutputBytes, "max stdout/stderr bytes to capture per machine")
	c.Flags().StringArrayVarP(&envPairs, "env", "e", nil, "environment variable KEY=VALUE (repeatable)")
	c.Flags().BoolVar(&asJSON, "json", false, "output structured JSON")
	c.Flags().BoolVar(&allMachines, "all", false, "run concurrently on all online machines in this account")
	c.Flags().StringSliceVar(&machines, "machines", nil, "comma-separated list of target machines for concurrent batch execution")
	c.Flags().StringVar(&tag, "tag", "", "run concurrently on all online machines carrying this tag")
	c.Flags().IntVar(&concurrency, "concurrency", defaultBatchConcurrency, "max parallel executions in batch mode (max 20)")
	return c
}

// sshJobCmd manages detached background jobs on remote machines:
// `hearth ssh job start|status|logs|list|stop ...`
func sshJobCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "job",
		Short: "Start and monitor detached background jobs on remote machines",
	}

	var cwd, jobID string
	var envPairs []string
	startCmd := &cobra.Command{
		Use:   "start <machine> -- <command...>",
		Short: "Start a detached background job on a remote machine",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			envMap := map[string]string{}
			for _, kv := range envPairs {
				k, v, ok := strings.Cut(kv, "=")
				if !ok || !validEnvKey(k) {
					return fmt.Errorf("invalid --env %q (expected KEY=VALUE)", kv)
				}
				envMap[k] = v
			}
			out, err := manageRemoteJob(cmd.Context(), e, mcpserver.RemoteJobRequest{
				Machine: args[0],
				Action:  "start",
				JobID:   jobID,
				Command: strings.Join(args[1:], " "),
				Cwd:     cwd,
				Env:     envMap,
			})
			if err != nil {
				return err
			}
			fmt.Println(out)
			return nil
		},
	}
	startCmd.Flags().StringVar(&cwd, "cwd", "", "working directory on the target machine")
	startCmd.Flags().StringVar(&jobID, "id", "", "optional custom job id")
	startCmd.Flags().StringArrayVarP(&envPairs, "env", "e", nil, "environment variable KEY=VALUE (repeatable)")

	var tailLines int
	statusCmd := &cobra.Command{
		Use:   "status <machine> <job-id>",
		Short: "Show whether a remote job is running and tail its output",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			out, err := manageRemoteJob(cmd.Context(), e, mcpserver.RemoteJobRequest{
				Machine:   args[0],
				Action:    "status",
				JobID:     args[1],
				TailLines: tailLines,
			})
			if err != nil {
				return err
			}
			fmt.Println(out)
			return nil
		},
	}
	statusCmd.Flags().IntVar(&tailLines, "tail", 40, "trailing log lines to show")

	var logTail int
	var offsetBytes int64
	logsCmd := &cobra.Command{
		Use:   "logs <machine> <job-id>",
		Short: "Read output logs from a remote job",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			out, err := manageRemoteJob(cmd.Context(), e, mcpserver.RemoteJobRequest{
				Machine:     args[0],
				Action:      "logs",
				JobID:       args[1],
				TailLines:   logTail,
				OffsetBytes: offsetBytes,
			})
			if err != nil {
				return err
			}
			fmt.Println(out)
			return nil
		},
	}
	logsCmd.Flags().IntVar(&logTail, "tail", 100, "trailing log lines to show")
	logsCmd.Flags().Int64Var(&offsetBytes, "offset", 0, "byte offset for incremental log reads")

	listCmd := &cobra.Command{
		Use:   "list <machine>",
		Short: "List remote background jobs on a machine",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			out, err := manageRemoteJob(cmd.Context(), e, mcpserver.RemoteJobRequest{
				Machine: args[0],
				Action:  "list",
			})
			if err != nil {
				return err
			}
			fmt.Println(out)
			return nil
		},
	}

	var forceStop bool
	stopCmd := &cobra.Command{
		Use:   "stop <machine> <job-id>",
		Short: "Stop a running remote job",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			out, err := manageRemoteJob(cmd.Context(), e, mcpserver.RemoteJobRequest{
				Machine: args[0],
				Action:  "stop",
				JobID:   args[1],
				Force:   forceStop,
			})
			if err != nil {
				return err
			}
			fmt.Println(out)
			return nil
		},
	}
	stopCmd.Flags().BoolVar(&forceStop, "force", false, "escalate to SIGKILL if still running")

	c.AddCommand(startCmd, statusCmd, logsCmd, listCmd, stopCmd)
	return c
}
