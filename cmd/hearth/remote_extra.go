package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/mcpserver"
)

const (
	defaultBatchConcurrency = 5
	maxBatchConcurrency     = 20
	defaultBatchMaxBytes    = 16 * 1024
	defaultReadFileLines    = 200
	maxReadFileLines        = 1000
	defaultListDirLimit     = 200
	maxListDirLimit         = 1000
)

// resolveBatchTargets turns explicit machine names, --tag, or --all into a
// deduplicated list of target machine references.
func resolveBatchTargets(e *client.Engine, machines []string, tag string, all bool) ([]string, error) {
	var targets []string
	seen := map[string]bool{}
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m != "" && !seen[m] {
			seen[m] = true
			targets = append(targets, m)
		}
	}
	for _, raw := range machines {
		for _, part := range strings.Split(raw, ",") {
			add(part)
		}
	}
	if all || strings.TrimSpace(tag) != "" {
		ds, err := e.API.Devices()
		if err != nil {
			return nil, err
		}
		aliases := deviceAliases(e, ds)
		online := e.OnlineDevices()
		for _, d := range ds {
			if d.Status != "" && d.Status != "active" {
				continue
			}
			isSelf := d.ID == e.Cfg.DeviceID
			_, isOnline := online[d.ID]
			if !isSelf && !isOnline {
				continue
			}
			if tag != "" && !client.HasTag(e.Home, d, tag) {
				continue
			}
			ref := aliases[d.ID]
			if ref == "" {
				ref = d.Name
			}
			add(ref)
		}
	}
	if len(targets) == 0 {
		if tag != "" {
			return nil, fmt.Errorf("no online machines matched tag %q", tag)
		}
		if all {
			return nil, errors.New("no online machines found in this Hearth account")
		}
		return nil, errors.New("specify machines, tag, or all=true")
	}
	return targets, nil
}

// runOnMachines executes one command concurrently across multiple machines with
// bounded concurrency and preserves target order in the result.
func runOnMachines(ctx context.Context, e *client.Engine, req mcpserver.BatchExecRequest) (mcpserver.BatchExecResult, error) {
	if strings.TrimSpace(req.Command) == "" {
		return mcpserver.BatchExecResult{}, errors.New("command is required")
	}
	targets, err := resolveBatchTargets(e, req.Machines, req.Tag, req.All)
	if err != nil {
		return mcpserver.BatchExecResult{}, err
	}
	conc := req.Concurrency
	if conc <= 0 {
		conc = defaultBatchConcurrency
	}
	if conc > maxBatchConcurrency {
		conc = maxBatchConcurrency
	}
	maxBytes := req.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = defaultBatchMaxBytes
	}

	// If any target is remote, publish device key and refresh known_hosts once
	// before fanning out so parallel SSH calls do not race on known_hosts.
	hasRemote := false
	for _, t := range targets {
		if t != "local" && !isThisMachine(e, t) {
			hasRemote = true
			break
		}
	}
	if hasRemote {
		if _, err := e.PublishDeviceKey(); err != nil {
			return mcpserver.BatchExecResult{}, fmt.Errorf("publish device SSH key: %w", err)
		}
		if eps, err := e.SSHEndpoints(); err == nil {
			_ = e.WriteKnownHosts(eps)
		}
	}

	start := time.Now()
	items := make([]mcpserver.BatchExecItem, len(targets))
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup

	for i, target := range targets {
		wg.Add(1)
		go func(idx int, mach string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			res, err := runOnMachine(ctx, e, mcpserver.RemoteExecRequest{
				Machine:        mach,
				Command:        req.Command,
				Cwd:            req.Cwd,
				TimeoutSec:     req.TimeoutSec,
				Env:            req.Env,
				MaxOutputBytes: maxBytes,
			})
			item := mcpserver.BatchExecItem{Target: mach, Result: res}
			if err != nil {
				item.Error = err.Error()
			}
			items[idx] = item
		}(i, target)
	}
	wg.Wait()

	out := mcpserver.BatchExecResult{
		Total:      len(items),
		DurationMs: time.Since(start).Milliseconds(),
		Results:    items,
	}
	for _, item := range items {
		if item.Error == "" && item.Result.ExitCode == 0 && !item.Result.TimedOut {
			out.Succeeded++
		} else {
			out.Failed++
		}
	}
	return out, nil
}

func formatBatchCLI(b mcpserver.BatchExecResult) string {
	var out strings.Builder
	fmt.Fprintf(&out, "batch: %d/%d succeeded, %d failed (%dms)\n", b.Succeeded, b.Total, b.Failed, b.DurationMs)
	for _, item := range b.Results {
		name := item.Result.Machine
		if name == "" {
			name = item.Target
		}
		if item.Error != "" {
			fmt.Fprintf(&out, "\n=== %s [error] ===\n%s\n", name, item.Error)
			continue
		}
		extra := ""
		if item.Result.TimedOut {
			extra = ", timed_out"
		}
		fmt.Fprintf(&out, "\n=== %s (route: %s, exit: %d, %dms%s) ===\n", name, orDefault(item.Result.Route, "-"), item.Result.ExitCode, item.Result.DurationMs, extra)
		if item.Result.Stdout != "" {
			out.WriteString(item.Result.Stdout)
			if !strings.HasSuffix(item.Result.Stdout, "\n") {
				out.WriteByte('\n')
			}
			if item.Result.StdoutTruncated {
				out.WriteString("[stdout truncated]\n")
			}
		}
		if item.Result.Stderr != "" {
			out.WriteString("--- stderr ---\n")
			out.WriteString(item.Result.Stderr)
			if !strings.HasSuffix(item.Result.Stderr, "\n") {
				out.WriteByte('\n')
			}
			if item.Result.StderrTruncated {
				out.WriteString("[stderr truncated]\n")
			}
		}
		if item.Result.Stdout == "" && item.Result.Stderr == "" {
			out.WriteString("(no output)\n")
		}
	}
	return out.String()
}

// buildReadFileScript creates a POSIX shell snippet (Linux & macOS compatible)
// that validates path, detects binary content, and prints numbered lines.
func buildReadFileScript(path string, startLine, limit int) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("path is required")
	}
	if startLine <= 0 {
		startLine = 1
	}
	if limit <= 0 {
		limit = defaultReadFileLines
	}
	if limit > maxReadFileLines {
		limit = maxReadFileLines
	}
	endLine := startLine + limit - 1
	return fmt.Sprintf(`P=%s
case "$P" in
  "~") P="$HOME" ;;
  "~/"*) P="$HOME/${P#~/}" ;;
esac
if [ ! -e "$P" ]; then
  echo "file not found: $P" >&2
  exit 1
fi
if [ -d "$P" ]; then
  echo "path is a directory (use list_remote_dir): $P" >&2
  exit 1
fi
if [ ! -r "$P" ]; then
  echo "permission denied: $P" >&2
  exit 1
fi
BYTES=$(wc -c < "$P" | tr -d ' ')
if [ "$BYTES" -gt 0 ]; then
  RAW_N=$(head -c 4096 "$P" | wc -c | tr -d ' ')
  STRIP_N=$(head -c 4096 "$P" | tr -d '\000' | wc -c | tr -d ' ')
  if [ "$RAW_N" != "$STRIP_N" ]; then
    printf 'path: %%s\nbytes: %%s\nbinary: true\n' "$P" "$BYTES"
    exit 0
  fi
fi
TOTAL=$(wc -l < "$P" | tr -d ' ')
if [ "$BYTES" -gt 0 ] && [ "$TOTAL" -eq 0 ]; then
  TOTAL=1
fi
printf 'path: %%s\nbytes: %%s\ntotal_lines: %%s\nrange: %d-%d\n\n' "$P" "$BYTES" "$TOTAL"
awk -v s=%d -v e=%d 'NR>=s && NR<=e { printf "%%d: %%s\n", NR, $0 } NR>e { exit }' "$P"
`, shellQuote(path), startLine, endLine, startLine, endLine), nil
}

// readRemoteFile reads a bounded range of lines from a file on a remote or local machine.
func readRemoteFile(ctx context.Context, e *client.Engine, req mcpserver.ReadRemoteFileRequest) (string, error) {
	if strings.TrimSpace(req.Machine) == "" {
		return "", errors.New("machine is required")
	}
	script, err := buildReadFileScript(req.Path, req.StartLine, req.Limit)
	if err != nil {
		return "", err
	}
	res, err := runOnMachine(ctx, e, mcpserver.RemoteExecRequest{
		Machine:        req.Machine,
		Command:        script,
		TimeoutSec:     30,
		MaxOutputBytes: 128 * 1024,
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
	out := strings.TrimRight(res.Stdout, "\n")
	if res.StdoutTruncated {
		out += "\n[output truncated; request a smaller limit or higher start_line]"
	}
	return fmt.Sprintf("machine: %s (route: %s)\n%s", res.Machine, res.Route, out), nil
}

// buildListDirScript produces a POSIX shell snippet (Linux & macOS compatible)
// that lists a directory's entries with type, size, and name up to limit.
func buildListDirScript(path string, limit int) string {
	path = strings.TrimSpace(path)
	if path == "" {
		path = "."
	}
	if limit <= 0 {
		limit = defaultListDirLimit
	}
	if limit > maxListDirLimit {
		limit = maxListDirLimit
	}
	return fmt.Sprintf(`P=%s
case "$P" in
  "~") P="$HOME" ;;
  "~/"*) P="$HOME/${P#~/}" ;;
esac
if [ ! -e "$P" ]; then
  echo "path not found: $P" >&2
  exit 1
fi
if [ ! -d "$P" ]; then
  echo "not a directory (use read_remote_file): $P" >&2
  exit 1
fi
ABS=$(cd "$P" 2>/dev/null && pwd || printf '%%s' "$P")
printf 'path: %%s\n' "$ABS"
TOTAL=0
SHOWN=0
for ENTRY in "$P"/.* "$P"/*; do
  NAME=$(basename "$ENTRY")
  [ "$NAME" = "." ] || [ "$NAME" = ".." ] && continue
  [ ! -e "$ENTRY" ] && [ ! -L "$ENTRY" ] && continue
  TOTAL=$((TOTAL + 1))
  if [ "$SHOWN" -ge %d ]; then
    continue
  fi
  SHOWN=$((SHOWN + 1))
  if [ -L "$ENTRY" ]; then
    KIND="l"
    SIZE="-"
  elif [ -d "$ENTRY" ]; then
    KIND="d"
    SIZE="-"
  else
    KIND="f"
    SIZE=$(wc -c < "$ENTRY" 2>/dev/null | tr -d ' ' || echo "-")
  fi
  printf '%%s  %%10s  %%s\n' "$KIND" "$SIZE" "$NAME"
done
printf 'total_entries: %%d (shown: %%d)\n' "$TOTAL" "$SHOWN"
`, shellQuote(path), limit)
}

// listRemoteDir lists entries in a directory on a remote or local machine.
func listRemoteDir(ctx context.Context, e *client.Engine, req mcpserver.ListRemoteDirRequest) (string, error) {
	if strings.TrimSpace(req.Machine) == "" {
		return "", errors.New("machine is required")
	}
	script := buildListDirScript(req.Path, req.Limit)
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
	out := strings.TrimRight(res.Stdout, "\n")
	if res.StdoutTruncated {
		out += "\n[output truncated]"
	}
	return fmt.Sprintf("machine: %s (route: %s)\n%s", res.Machine, res.Route, out), nil
}

// parseForwardSpec parses a port-forwarding spec into an OpenSSH -L/-R argument
// and a human-readable display string.
//
// Supported forms:
//   - "8000"                            -> <bind>:8000:127.0.0.1:8000
//   - "8000:8080"                       -> <bind>:8000:127.0.0.1:8080
//   - "8000:10.0.0.5:8080"              -> <bind>:8000:10.0.0.5:8080
//   - "0.0.0.0:8000:127.0.0.1:8080"     -> 0.0.0.0:8000:127.0.0.1:8080
func parseForwardSpec(spec, bind string, reverse bool) (sshArg, display string, err error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", "", errors.New("empty port forward spec")
	}
	if bind == "" {
		bind = "127.0.0.1"
	}
	validPort := func(s string) (int, error) {
		p, err := strconv.Atoi(s)
		if err != nil || p < 1 || p > 65535 {
			return 0, fmt.Errorf("invalid port %q (expected 1-65535)", s)
		}
		return p, nil
	}

	parts := strings.Split(spec, ":")
	var bindAddr, targetHost string
	var srcPort, dstPort int

	switch len(parts) {
	case 1:
		p, err := validPort(parts[0])
		if err != nil {
			return "", "", err
		}
		bindAddr, srcPort, targetHost, dstPort = bind, p, "127.0.0.1", p
	case 2:
		p1, err := validPort(parts[0])
		if err != nil {
			return "", "", err
		}
		p2, err := validPort(parts[1])
		if err != nil {
			return "", "", err
		}
		bindAddr, srcPort, targetHost, dstPort = bind, p1, "127.0.0.1", p2
	case 3:
		p1, err := validPort(parts[0])
		if err != nil {
			return "", "", err
		}
		p2, err := validPort(parts[2])
		if err != nil {
			return "", "", err
		}
		if strings.TrimSpace(parts[1]) == "" {
			return "", "", fmt.Errorf("empty target host in %q", spec)
		}
		bindAddr, srcPort, targetHost, dstPort = bind, p1, parts[1], p2
	case 4:
		p1, err := validPort(parts[1])
		if err != nil {
			return "", "", err
		}
		p2, err := validPort(parts[3])
		if err != nil {
			return "", "", err
		}
		if strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[2]) == "" {
			return "", "", fmt.Errorf("empty address in %q", spec)
		}
		bindAddr, srcPort, targetHost, dstPort = parts[0], p1, parts[2], p2
	default:
		return "", "", fmt.Errorf("invalid forward spec %q (use port, local:remote, local:host:remote, or bind:local:host:remote)", spec)
	}

	sshArg = fmt.Sprintf("%s:%d:%s:%d", bindAddr, srcPort, targetHost, dstPort)
	localEnd := net.JoinHostPort(bindAddr, strconv.Itoa(srcPort))
	remoteEnd := net.JoinHostPort(targetHost, strconv.Itoa(dstPort))
	if reverse {
		display = fmt.Sprintf("remote %s -> local %s", localEnd, remoteEnd)
	} else {
		display = fmt.Sprintf("local %s -> remote %s", localEnd, remoteEnd)
	}
	return sshArg, display, nil
}

// sshForwardCmd forwards TCP ports to/from a remote Hearth machine over managed
// SSH (automatically using direct SSH or the Hearth relay).
// Mounted both at top-level (`hearth forward`) and under `hearth ssh forward`.
func sshForwardCmd() *cobra.Command {
	var bind string
	var reverse bool
	c := &cobra.Command{
		Use:   "forward <machine> <port-spec...>",
		Short: "Forward TCP ports to/from another machine (direct SSH or Hearth relay automatically)",
		Long: "Forwards one or more TCP ports between this machine and another Hearth machine over\n" +
			"managed SSH (automatically falling back to the Hearth relay when direct SSH is blocked).\n\n" +
			"Port specs:\n" +
			"  8000                          localhost:8000 -> remote 127.0.0.1:8000\n" +
			"  8080:8000                     localhost:8080 -> remote 127.0.0.1:8000\n" +
			"  8080:10.0.0.5:8000            localhost:8080 -> remote 10.0.0.5:8000\n" +
			"  0.0.0.0:8080:127.0.0.1:8000   bind all interfaces on local port 8080\n\n" +
			"Examples:\n" +
			"  hearth forward gpu-a 8000:8000\n" +
			"  hearth forward gpu-a 6006 8888\n" +
			"  hearth forward -R gpu-a 9000:3000   expose local :3000 on gpu-a :9000",
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			var flagArgs []string
			var displays []string
			flag := "-L"
			if reverse {
				flag = "-R"
			}
			for _, spec := range args[1:] {
				sshSpec, disp, err := parseForwardSpec(spec, bind, reverse)
				if err != nil {
					return err
				}
				flagArgs = append(flagArgs, flag, sshSpec)
				displays = append(displays, disp)
			}
			if _, err := e.PublishDeviceKey(); err != nil {
				return fmt.Errorf("publish device SSH key: %w", err)
			}
			eps, err := e.SSHEndpoints()
			if err != nil {
				return err
			}
			if err := e.WriteKnownHosts(eps); err != nil {
				return err
			}
			ep, err := findSSHTarget(e, eps, args[0])
			if err != nil {
				return err
			}
			bin, err := exec.LookPath("ssh")
			if err != nil {
				return errors.New("no ssh client on this machine")
			}

			argv := append([]string{}, sshArgs(e.Home, ep)...)
			argv = append(argv,
				"-N",
				"-o", "BatchMode=yes",
				"-o", "ExitOnForwardFailure=yes",
				"-o", "ConnectTimeout=10",
				"-o", "ServerAliveInterval=15",
				"-o", "ServerAliveCountMax=3",
			)
			argv = append(argv, flagArgs...)
			addr, opts, ok, relayed := sshRoute(e, ep, 3*time.Second)
			route := "direct"
			switch {
			case relayed:
				route = "relay"
				argv = append(argv, opts...)
			case !ok:
				route = "fallback"
				fmt.Fprintln(os.Stderr, unreachableHint(e, ep))
			}
			argv = append(argv, ep.User+"@"+addr)

			fmt.Fprintf(os.Stderr, "hearth forward: %s (route: %s)\n", ep.Name, route)
			for _, d := range displays {
				fmt.Fprintf(os.Stderr, "  %s\n", d)
			}
			fmt.Fprintln(os.Stderr, "press Ctrl-C to stop")

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			proc := exec.CommandContext(ctx, bin, argv...)
			proc.Stdout = os.Stdout
			proc.Stderr = os.Stderr
			err = proc.Run()
			if ctx.Err() != nil {
				return nil
			}
			return err
		},
	}
	c.Flags().StringVar(&bind, "bind", "127.0.0.1", "local bind address (or remote bind address with -R)")
	c.Flags().BoolVarP(&reverse, "reverse", "R", false, "reverse forward (expose a local port on the remote machine)")
	return c
}
