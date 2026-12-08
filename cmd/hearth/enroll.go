package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
)

// exitCodeError carries a process exit code back to main() without skipping defers.
type exitCodeError struct {
	code int
	err  error
}

func (e *exitCodeError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *exitCodeError) Unwrap() error { return e.err }

// isWorkerLifecycleCmd reports whether cmd is an ephemeral-worker lifecycle
// command that must never auto-activate a shared GPFS workspace or touch
// <workspace>/.hearth/hosts/<host>.
func isWorkerLifecycleCmd(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		switch c.Name() {
		case "join", "leave", "run":
			return true
		}
	}
	return false
}

// parseDurationWithDays parses a non-negative duration string, extending Go's
// time.ParseDuration with day units ("7d", "30d", "1d12h", "0.5d", where 1d = 24h).
func parseDurationWithDays(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("empty duration")
	}
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("invalid duration %q: must not be negative", raw)
	}
	if !strings.ContainsRune(s, 'd') {
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, err
		}
		if d < 0 {
			return 0, fmt.Errorf("invalid duration %q: must not be negative", raw)
		}
		return d, nil
	}
	idx := strings.IndexByte(s, 'd')
	dayPart := s[:idx]
	rest := s[idx+1:]
	if dayPart == "" || strings.ContainsRune(rest, 'd') {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}
	if dayPart[0] < '0' || dayPart[0] > '9' {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}
	for i := 0; i < len(dayPart); i++ {
		ch := dayPart[i]
		if (ch < '0' || ch > '9') && ch != '.' {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
	}
	days, err := strconv.ParseFloat(dayPart, 64)
	if err != nil || math.IsNaN(days) || math.IsInf(days, 0) || days < 0 {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}
	const maxDays = float64(math.MaxInt64) / float64(24*time.Hour)
	if days > maxDays {
		return 0, fmt.Errorf("duration %q overflows", raw)
	}
	total := time.Duration(days * float64(24*time.Hour))
	if rest != "" {
		if rest[0] < '0' || rest[0] > '9' {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		rem, err := time.ParseDuration(rest)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q: %w", raw, err)
		}
		if rem < 0 {
			return 0, fmt.Errorf("invalid duration %q: must not be negative", raw)
		}
		if total > time.Duration(math.MaxInt64)-rem {
			return 0, fmt.Errorf("duration %q overflows", raw)
		}
		total += rem
	}
	return total, nil
}

func cleanTags(raw []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range raw {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func setEnvKey(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			if !replaced {
				out = append(out, prefix+val)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}

func printJSONTo(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func enrollKeyStatus(k api.EnrollKey, now time.Time) string {
	if k.RevokedAt > 0 {
		return "revoked"
	}
	if k.ExpiresAt > 0 && k.ExpiresAt <= now.Unix() {
		return "expired"
	}
	if k.MaxUses > 0 && k.UsedCount >= k.MaxUses {
		return "exhausted"
	}
	return "active"
}

func enrollKeyCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "enroll-key",
		Short: "Create, list, and revoke enrollment keys for unattended worker onboarding",
		Long: "Enrollment keys let ephemeral containers and job pods join your Hearth account\n" +
			"without a master password or vault key (`hearth join` / `hearth run`).\n\n" +
			"  hearth machine enroll-key create --name k8s-pool --ttl 7d --tag gpu\n" +
			"  hearth machine enroll-key list\n" +
			"  hearth machine enroll-key revoke k8s-pool --revoke-devices",
	}

	var name, scope, ttlStr, idleTTLStr string
	var ephemeral, createJSON bool
	var maxUses int
	var tags []string
	createCmd := &cobra.Command{
		Use:   "create",
		Short: "Create a new machine enrollment key (raw key is shown once)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sc := strings.ToLower(strings.TrimSpace(scope))
			if sc == "" {
				sc = api.ScopeWorker
			}
			if sc != api.ScopeWorker && sc != api.ScopeFull {
				return fmt.Errorf("invalid --scope %q (must be %q or %q)", scope, api.ScopeWorker, api.ScopeFull)
			}
			eph := ephemeral
			if !cmd.Flags().Changed("ephemeral") {
				eph = sc == api.ScopeWorker
			}
			var ttl time.Duration
			if cmd.Flags().Changed("ttl") {
				var err error
				ttl, err = parseDurationWithDays(ttlStr)
				if err != nil {
					return fmt.Errorf("invalid --ttl: %w", err)
				}
				if ttl <= 0 {
					return errors.New("--ttl must be positive")
				}
			} else if sc == api.ScopeFull {
				ttl = 30 * time.Minute
			} else {
				ttl = 7 * 24 * time.Hour
			}
			var idleTTL time.Duration
			if cmd.Flags().Changed("idle-ttl") {
				var err error
				idleTTL, err = parseDurationWithDays(idleTTLStr)
				if err != nil {
					return fmt.Errorf("invalid --idle-ttl: %w", err)
				}
			} else {
				idleTTL = 5 * time.Minute
			}
			if maxUses < 0 {
				return errors.New("--uses must be >= 0 (0 = unlimited)")
			}
			e, err := engine()
			if err != nil {
				return err
			}
			issued, err := e.IssueEnrollKey(client.IssueEnrollKeyOptions{
				Name:      strings.TrimSpace(name),
				Scope:     sc,
				Ephemeral: eph,
				TTL:       ttl,
				IdleTTL:   idleTTL,
				MaxUses:   maxUses,
				Tags:      cleanTags(tags),
			})
			if err != nil {
				return err
			}
			if createJSON {
				return printJSONTo(cmd.OutOrStdout(), issued)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "Enrollment key created (shown once — store it securely):")
			fmt.Fprintf(out, "  key:     %s\n", issued.RawKey)
			fmt.Fprintf(out, "  id:      %s\n", issued.ID)
			if issued.Name != "" {
				fmt.Fprintf(out, "  name:    %s\n", issued.Name)
			}
			fmt.Fprintf(out, "  scope:   %s (ephemeral=%t)\n", orDefault(issued.Scope, sc), issued.Ephemeral)
			if issued.MaxUses > 0 {
				fmt.Fprintf(out, "  uses:    %d/%d\n", issued.UsedCount, issued.MaxUses)
			} else {
				fmt.Fprintf(out, "  uses:    unlimited\n")
			}
			if len(issued.Tags) > 0 {
				fmt.Fprintf(out, "  tags:    %s\n", strings.Join(issued.Tags, ", "))
			}
			if issued.ExpiresAt > 0 {
				exp := time.Unix(issued.ExpiresAt, 0)
				fmt.Fprintf(out, "  expires: %s (%s)\n", exp.Format("2006-01-02 15:04"), humanize.Time(exp))
			}
			fmt.Fprintf(out, "\nJoin a worker:\n  hearth join --server %s --key %s\n", shellWord(e.Cfg.Server), shellWord(issued.RawKey))
			return nil
		},
	}
	createCmd.Flags().StringVar(&name, "name", "", "human-friendly name for this enrollment key")
	createCmd.Flags().StringVar(&scope, "scope", api.ScopeWorker, "device scope: worker (vault-less, SSH/exec only) or full")
	createCmd.Flags().BoolVar(&ephemeral, "ephemeral", true, "mark enrolled devices as ephemeral (default: true for worker, false for full)")
	createCmd.Flags().StringVar(&ttlStr, "ttl", "7d", "key lifetime, e.g. 7d, 24h, 30m (default: 7d for worker, 30m for full)")
	createCmd.Flags().StringVar(&idleTTLStr, "idle-ttl", "5m", "idle timeout before offline ephemeral devices are GC'd (e.g. 5m, 15m)")
	createCmd.Flags().IntVar(&maxUses, "uses", 0, "maximum number of enrollments (0 = unlimited)")
	createCmd.Flags().StringSliceVar(&tags, "tag", nil, "default tag(s) applied to enrolled devices (repeatable)")
	createCmd.Flags().BoolVar(&createJSON, "json", false, "machine-readable JSON output")

	var listJSON bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List enrollment keys for your account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			keys, err := e.API.ListEnrollKeys()
			if err != nil {
				return err
			}
			if listJSON {
				if keys == nil {
					keys = []api.EnrollKey{}
				}
				return printJSONTo(cmd.OutOrStdout(), keys)
			}
			if len(keys) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no enrollment keys (create one: hearth machine enroll-key create)")
				return nil
			}
			now := time.Now()
			t := &table{}
			t.add("ID", "NAME", "SCOPE", "EPHEMERAL", "USES", "TAGS", "EXPIRES", "STATUS")
			for _, k := range keys {
				eph := "no"
				if k.Ephemeral {
					eph = "yes"
				}
				uses := fmt.Sprintf("%d/∞", k.UsedCount)
				if k.MaxUses > 0 {
					uses = fmt.Sprintf("%d/%d", k.UsedCount, k.MaxUses)
				}
				tagStr := "-"
				if len(k.Tags) > 0 {
					tagStr = strings.Join(k.Tags, ",")
				}
				exp := "never"
				if k.ExpiresAt > 0 {
					exp = time.Unix(k.ExpiresAt, 0).Format("2006-01-02 15:04")
				}
				t.add(k.ID, orDefault(k.Name, "-"), orDefault(k.Scope, api.ScopeWorker), eph, uses, tagStr, exp, enrollKeyStatus(k, now))
			}
			t.fit()
			t.write(cmd.OutOrStdout())
			return nil
		},
	}
	listCmd.Flags().BoolVar(&listJSON, "json", false, "machine-readable JSON output")

	var revokeDevices, revokeJSON bool
	revokeCmd := &cobra.Command{
		Use:   "revoke <id|name>",
		Short: "Revoke an enrollment key (and optionally all devices enrolled with it)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			resp, err := e.API.RevokeEnrollKey(args[0], revokeDevices)
			if err != nil {
				return err
			}
			if revokeJSON {
				return printJSONTo(cmd.OutOrStdout(), resp)
			}
			if resp.DevicesRevoked > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "revoked enrollment key %s (%d enrolled device(s) revoked)\n", resp.ID, resp.DevicesRevoked)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "revoked enrollment key %s\n", resp.ID)
			}
			return nil
		},
	}
	revokeCmd.Flags().BoolVar(&revokeDevices, "revoke-devices", false, "also revoke all devices enrolled using this key")
	revokeCmd.Flags().BoolVar(&revokeJSON, "json", false, "machine-readable JSON output")

	c.AddCommand(createCmd, listCmd, revokeCmd)
	return c
}

func waitSelectorDesc(tag, alias string) string {
	var parts []string
	if alias != "" {
		parts = append(parts, "alias="+alias)
	}
	if tag != "" {
		parts = append(parts, "tag="+tag)
	}
	return strings.Join(parts, ", ")
}

func machineWaitCmd() *cobra.Command {
	var tag, alias, timeoutStr string
	var asJSON bool
	c := &cobra.Command{
		Use:   "wait",
		Short: "Wait until a machine matching --tag or --alias comes online and is SSH-ready",
		Long: "Polls for a matching machine to become online and SSH-ready (direct or relay).\n" +
			"Exits 0 on match, or 124 on timeout.\n\n" +
			"  hearth machine wait --tag job-42 --timeout 6h --json\n" +
			"  hearth machine wait --alias worker-0 --timeout 10m",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			tag = strings.TrimSpace(tag)
			alias = strings.TrimSpace(alias)
			if tag == "" && alias == "" {
				return errors.New("pass at least one of --tag or --alias")
			}
			timeout, err := parseDurationWithDays(timeoutStr)
			if err != nil {
				return fmt.Errorf("invalid --timeout: %w", err)
			}
			if timeout <= 0 {
				return errors.New("--timeout must be positive")
			}
			e, err := engine()
			if err != nil {
				return err
			}
			baseCtx := cmd.Context()
			if baseCtx == nil {
				baseCtx = context.Background()
			}
			sigCtx, stop := signal.NotifyContext(baseCtx, syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			ctx, cancel := context.WithTimeout(sigCtx, timeout)
			defer cancel()

			res, err := e.WaitForMachine(ctx, tag, alias)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return &exitCodeError{
						code: 124,
						err:  fmt.Errorf("timed out after %s waiting for machine (%s)", timeoutStr, waitSelectorDesc(tag, alias)),
					}
				}
				return err
			}
			if asJSON {
				return printJSONTo(cmd.OutOrStdout(), res)
			}
			label := client.DeviceLabel(res.Device)
			if label == "" {
				label = orDefault(res.Alias, res.Device.Name)
			}
			var parts []string
			parts = append(parts, label)
			switch {
			case res.Address != "" && res.Port > 0:
				target := fmt.Sprintf("%s:%d", res.Address, res.Port)
				if res.User != "" {
					target = res.User + "@" + target
				}
				if res.Relayed {
					target += " (relay)"
				}
				parts = append(parts, target)
			case res.Relayed:
				parts = append(parts, "relay")
			}
			if len(res.Tags) > 0 {
				parts = append(parts, "tags="+strings.Join(res.Tags, ","))
			}
			fmt.Fprintln(cmd.OutOrStdout(), strings.Join(parts, "  "))
			return nil
		},
	}
	c.Flags().StringVar(&tag, "tag", "", "wait for a machine with this tag")
	c.Flags().StringVar(&alias, "alias", "", "wait for a machine with this alias")
	c.Flags().StringVar(&timeoutStr, "timeout", "1h", "maximum time to wait (e.g. 30s, 10m, 6h, 1d)")
	c.Flags().BoolVar(&asJSON, "json", false, "machine-readable JSON output")
	return c
}

type joinFlags struct {
	server         string
	caCert         string
	insecure       bool
	key            string
	keyFile        string
	name           string
	alias          string
	tags           []string
	stateDir       string
	idleTTL        string
	noDaemon       bool
	daemonInterval string
}

func (f *joinFlags) bind(cmd *cobra.Command, includeDaemonFlags bool) {
	cmd.Flags().StringVar(&f.server, "server", "", "server URL (fallback: $HEARTH_SERVER)")
	cmd.Flags().StringVar(&f.caCert, "ca-cert", "", "PEM certificate to trust for a self-signed server (fallback: $HEARTH_CA_CERT)")
	cmd.Flags().BoolVar(&f.insecure, "insecure", false, "allow plain HTTP to a non-loopback server")
	cmd.Flags().StringVar(&f.key, "key", "", "enrollment key (fallback: $HEARTH_ENROLL_KEY)")
	cmd.Flags().StringVar(&f.keyFile, "key-file", "", "read enrollment key from file")
	cmd.Flags().StringVar(&f.name, "name", "", "device name (default: hostname)")
	cmd.Flags().StringVar(&f.alias, "alias", "", "machine alias (shown as alias (name) and used as SSH host)")
	cmd.Flags().StringArrayVar(&f.tags, "tag", nil, "tag to attach to this worker device (repeatable)")
	cmd.Flags().StringVar(&f.stateDir, "state-dir", "", "local state directory (default: /tmp/hearth-<uid>-<job>)")
	cmd.Flags().StringVar(&f.idleTTL, "idle-ttl", "", "override idle GC timeout for this ephemeral device (e.g. 5m, 30m)")
	if includeDaemonFlags {
		cmd.Flags().BoolVar(&f.noDaemon, "no-daemon", false, "do not start the background worker daemon")
		cmd.Flags().StringVar(&f.daemonInterval, "daemon-interval", "30s", "worker daemon heartbeat interval (e.g. 30s, 1m)")
	}
}

func (f *joinFlags) toOptions() (client.JoinOptions, error) {
	server := strings.TrimSpace(f.server)
	if server == "" {
		server = strings.TrimSpace(os.Getenv("HEARTH_SERVER"))
	}
	if server == "" {
		return client.JoinOptions{}, errors.New("server URL required: pass --server <url> or set $HEARTH_SERVER")
	}
	caCert := strings.TrimSpace(f.caCert)
	if caCert == "" {
		caCert = strings.TrimSpace(os.Getenv("HEARTH_CA_CERT"))
	}
	key := strings.TrimSpace(f.key)
	keyFile := strings.TrimSpace(f.keyFile)
	if key != "" && keyFile != "" {
		return client.JoinOptions{}, errors.New("pass either --key or --key-file, not both")
	}
	rawKey := key
	if keyFile != "" {
		b, err := os.ReadFile(keyFile)
		if err != nil {
			return client.JoinOptions{}, fmt.Errorf("read --key-file %s: %w", keyFile, err)
		}
		rawKey = strings.TrimSpace(string(b))
	}
	if rawKey == "" {
		rawKey = strings.TrimSpace(os.Getenv("HEARTH_ENROLL_KEY"))
	}
	if rawKey == "" {
		return client.JoinOptions{}, errors.New("enrollment key required: pass --key, --key-file, or set $HEARTH_ENROLL_KEY")
	}
	var idleTTL time.Duration
	if strings.TrimSpace(f.idleTTL) != "" {
		var err error
		idleTTL, err = parseDurationWithDays(f.idleTTL)
		if err != nil {
			return client.JoinOptions{}, fmt.Errorf("invalid --idle-ttl: %w", err)
		}
	}
	var daemonExtra []string
	if strings.TrimSpace(f.daemonInterval) != "" {
		iv, err := parseDurationWithDays(f.daemonInterval)
		if err != nil {
			return client.JoinOptions{}, fmt.Errorf("invalid --daemon-interval: %w", err)
		}
		if iv <= 0 {
			return client.JoinOptions{}, errors.New("--daemon-interval must be positive")
		}
		daemonExtra = append(daemonExtra, "--interval", iv.String())
	}
	exe, _ := selfExe()
	return client.JoinOptions{
		Server:      server,
		CACert:      caCert,
		Insecure:    f.insecure,
		RawKey:      rawKey,
		DeviceName:  strings.TrimSpace(f.name),
		Alias:       strings.TrimSpace(f.alias),
		Tags:        cleanTags(f.tags),
		StateDir:    strings.TrimSpace(f.stateDir),
		IdleTTL:     idleTTL,
		Exe:         exe,
		NoDaemon:    f.noDaemon,
		DaemonExtra: daemonExtra,
	}, nil
}

func joinCmd() *cobra.Command {
	var jf joinFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "join",
		Short: "Join this machine or container as a scoped worker using an enrollment key",
		Long: "Enrolls this machine/container into your Hearth account using an enrollment key,\n" +
			"keeping all state in an isolated local directory (never touching shared GPFS workspaces),\n" +
			"starts managed sshd, and launches the lightweight worker daemon.\n\n" +
			"  hearth join --server https://hearth.example.com --key hek_... --alias job-0 --tag gpu",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts, err := jf.toOptions()
			if err != nil {
				return err
			}
			res, err := client.JoinWorker(opts)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSONTo(cmd.OutOrStdout(), res)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Joined as %s (%s, scope=%s, ephemeral=%t)\n", res.DeviceName, res.DeviceID, res.Scope, res.Ephemeral)
			if res.Alias != "" {
				fmt.Fprintf(out, "  alias:      %s\n", res.Alias)
			}
			if len(res.Tags) > 0 {
				fmt.Fprintf(out, "  tags:       %s\n", strings.Join(res.Tags, ", "))
			}
			if res.SSHAddress != "" && res.SSHPort > 0 {
				fmt.Fprintf(out, "  ssh:        %s:%d\n", res.SSHAddress, res.SSHPort)
			}
			fmt.Fprintf(out, "  state_dir:  %s\n", res.StateDir)
			if res.DaemonPID > 0 {
				fmt.Fprintf(out, "  daemon_pid: %d\n", res.DaemonPID)
			}
			return nil
		},
	}
	jf.bind(c, true)
	c.Flags().BoolVar(&asJSON, "json", false, "machine-readable JSON output")
	return c
}

func leaveCmd() *cobra.Command {
	var stateDir string
	c := &cobra.Command{
		Use:   "leave",
		Short: "Sign off this ephemeral worker device and remove its local state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, _ := client.ResolveWorkerStateDir(stateDir)
			if err := client.LeaveWorker(stateDir); err != nil {
				return err
			}
			if resolved != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "left worker state %s\n", resolved)
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "worker left")
			}
			return nil
		},
	}
	c.Flags().StringVar(&stateDir, "state-dir", "", "worker state directory (default: $HEARTH_HOME or latest joined worker)")
	return c
}

func runCmd() *cobra.Command {
	jf := joinFlags{daemonInterval: "30s"}
	c := &cobra.Command{
		Use:   "run [flags] -- <command> [args...]",
		Short: "Join as an ephemeral worker, run a command, and leave cleanly on exit",
		Long: "Wraps a container or batch job command in a traceless ephemeral worker lifecycle:\n" +
			"joins Hearth, runs <command> in its own process group (forwarding SIGTERM/SIGINT/SIGHUP),\n" +
			"leaves cleanly on exit or signal, and exits with the child's exact exit code.\n\n" +
			"  hearth run --server https://hearth.example.com --key-file /run/secrets/hearth.key --tag train -- python train.py",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := jf.toOptions()
			if err != nil {
				return err
			}
			res, err := client.JoinWorker(opts)
			if err != nil {
				return err
			}
			var leaveOnce sync.Once
			leave := func() {
				leaveOnce.Do(func() {
					if lerr := client.LeaveWorker(res.StateDir); lerr != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "hearth run: leave warning: %v\n", lerr)
					}
				})
			}
			defer leave()

			child := exec.Command(args[0], args[1:]...)
			child.Stdin = os.Stdin
			child.Stdout = cmd.OutOrStdout()
			child.Stderr = cmd.ErrOrStderr()
			child.Env = setEnvKey(os.Environ(), "HEARTH_HOME", res.StateDir)
			child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

			sigCh := make(chan os.Signal, 4)
			signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			defer signal.Stop(sigCh)

			if err := child.Start(); err != nil {
				return fmt.Errorf("start %s: %w", args[0], err)
			}
			childPid := child.Process.Pid
			waitDone := make(chan error, 1)
			go func() {
				waitDone <- child.Wait()
			}()

			var lastSig syscall.Signal
			var waitErr error
		waitLoop:
			for {
				select {
				case sig := <-sigCh:
					if s, ok := sig.(syscall.Signal); ok {
						lastSig = s
						_ = syscall.Kill(-childPid, s)
					}
				case waitErr = <-waitDone:
					break waitLoop
				}
			}

			leave()
			if waitErr == nil {
				return nil
			}
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
					if ws.Exited() {
						return &exitCodeError{code: ws.ExitStatus()}
					}
					if ws.Signaled() {
						return &exitCodeError{code: 128 + int(ws.Signal())}
					}
				}
				return &exitCodeError{code: ee.ExitCode()}
			}
			if lastSig != 0 {
				return &exitCodeError{code: 128 + int(lastSig)}
			}
			return waitErr
		},
	}
	c.Flags().SetInterspersed(false)
	jf.bind(c, true)
	return c
}
