package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/internal/mcpserver"
)

func statusCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "status",
		Short: "Everything at a glance: login, background sync, storage, agents, library and what to do next",
		RunE: func(*cobra.Command, []string) error {
			if asJSON {
				st := collectOnboard()
				out := map[string]any{"onboard": st, "daemon": client.LoadDaemonStatus(client.Home())}
				b, _ := json.MarshalIndent(out, "", "  ")
				fmt.Println(string(b))
				return nil
			}
			return printStatus()
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "machine-readable (onboard status plus the daemon heartbeat)")
	return c
}

// printStatus is the one screen a user needs: is it working, what is
// stored, and the next steps (the same ones the hearth skill follows).
func printStatus() error {
	home := client.Home()
	st := collectOnboard()
	auto := "on"
	if !client.AutoUpdateEnabled(home) {
		auto = "off"
	}
	head := fmt.Sprintf("Hearth %s (auto-update %s)", version, auto)
	if cfg, err := client.LoadConfig(home); err == nil {
		if sv := client.ServerBuild(home, cfg.Server); sv != "" && sv != version && !strings.HasSuffix(version, "-dev") {
			head += fmt.Sprintf(" · server has %s: hearth self-update", sv)
		}
	}
	fmt.Println(head)
	t := &table{}
	if ws := st.Workspace; ws != "" {
		t.add("workspace", ws)
	}
	if !st.LoggedIn {
		if len(st.WorkspaceLogins) > 0 {
			t.add("account", fmt.Sprintf("not logged in in %s (HEARTH_HOME unset; found workspace login: %s)", home, strings.Join(st.WorkspaceLogins, ", ")))
		} else {
			t.add("account", "not logged in on this machine")
		}
		if line := formatSetupProgressLine(st.Setup); line != "" {
			t.add("setup", line)
		}
		t.print()
		printNext(st.Next)
		return nil
	}
	reach := "reachable"
	if st.ServerReachable == nil || !*st.ServerReachable {
		reach = "NOT reachable"
	}
	t.add("account", fmt.Sprintf("%s on %s (%s)", st.Email, st.Server, reach))
	if cfg, err := client.LoadConfig(home); err == nil {
		exp := time.Unix(cfg.ExpiresAt, 0)
		left := time.Until(exp)
		valid := fmt.Sprintf("login valid until %s", exp.Format("2006-01-02"))
		loginFailed := false
		for _, n := range st.Next {
			if n.ID == "login" {
				loginFailed = true
				break
			}
		}
		switch {
		case loginFailed:
			valid = "login EXPIRED (run: hearth setup)"
		case left < 0 && st.ServerReachable != nil && *st.ServerReachable:
			valid = "login active (renews automatically)"
		case left < 0:
			valid = "login EXPIRED (it renews itself while the server is reachable; else: hearth setup)"
		case left < 72*time.Hour:
			valid += " (" + humanize.Time(exp) + ")"
		}
		t.add("device", cfg.DeviceName+" · "+valid)
	}
	t.add("sync", syncLine(home))
	if line := formatSetupProgressLine(st.Setup); line != "" {
		t.add("setup", line)
	}
	if e, err := engine(); err == nil {
		if on := e.OnlineDevices(); len(on) > 0 {
			var names []string
			for _, n := range on {
				names = append(names, shortHost(n))
			}
			sort.Strings(names)
			t.add("online", fmt.Sprintf("%d other machine(s): %s (run commands: hearth exec <machine> -- <cmd>)", len(names), strings.Join(names, ", ")))
		} else {
			t.add("online", "no other machine online")
		}
	}
	if ss := client.SSHServerStatus(home); ss.On || ss.Running {
		line := "on, starting with the daemon (hearth ssh status)"
		switch {
		case ss.Running:
			line = fmt.Sprintf("this machine accepts your devices at %s:%d (%d key(s)); your machines: hearth ssh", ss.Address, ss.Port, ss.Keys)
		case ss.Err != "":
			line = "not running: " + truncW(ss.Err, termWidth()-30)
		}
		t.add("ssh", line)
	}
	if res := client.FormatResources(client.SampleResources(home)); res != "" {
		t.add("resources", res)
	}
	if tools := client.FormatTools(client.ProbeLocalTools()); tools != "" {
		t.add("tools", tools)
	}
	if hb := client.LoadDaemonStatus(home); hb.LastError != "" && st.DaemonRunning {
		t.add("", "last error "+agoUnix(hb.ErrorAt)+": "+truncW(hb.LastError, termWidth()-30))
	}
	e, err := engine()
	if err == nil {
		if u, err := e.API.Usage(); err == nil {
			pct := ""
			if u.Quota > 0 {
				pct = fmt.Sprintf(" (%.0f%%)", 100*float64(u.Used)/float64(u.Quota))
			}
			t.add("storage", fmt.Sprintf("%s of %s%s · library %s · secrets %s", bytesString(u.Used), quotaString(u.Quota), pct,
				bytesString(u.LibraryBytes), bytesString(u.SecretBytes)))
		}
		first := true
		for _, a := range client.SupportedAgents {
			s, ok := st.Agents[a]
			if !ok || !s.Installed {
				continue
			}
			label := "agents"
			if !first {
				label = ""
			}
			state := fmt.Sprintf("installed, not synced here (hearth agents pull %s)", a)
			if s.Enabled {
				state = "enabled"
			}
			line := fmt.Sprintf("%-7s %s", a, state)
			if s.MCPRegistered {
				line += " · mcp on"
			}
			first = false
			t.add(label, line)
		}
	}
	if e != nil {
		if teams, err := e.API.Teams(); err == nil {
			if len(teams) == 0 {
				t.add("teams", "none (create: hearth team create <name> · join: hearth team join <invite code>)")
			} else {
				var names []string
				for _, tm := range teams {
					n := tm.Name + " (" + tm.Role
					if tm.Via != "" {
						n += " via " + tm.Via
					}
					names = append(names, n+")")
				}
				t.add("teams", strings.Join(names, ", "))
			}
		}
	}
	if lc, err := (library.Library{Root: client.LibraryDir(home)}).Load(); err == nil {
		line := fmt.Sprintf("%d skills, %d agents", len(lc.Skills), len(lc.Agents))
		if lc.Resident != nil {
			line += fmt.Sprintf(" · resident: %s", truncW(strings.Join(lc.Resident, ", "), termWidth()-40))
		}
		t.add("library", line)
	}
	if line := recentUpdatesLine(home); line != "" {
		t.add("updates", line)
	}
	t.print()
	printNext(st.Next)
	return nil
}

// recentUpdatesLine lists the linked skills and agents that moved to a newer
// version in the last 7 days (newest first, three at most).
func recentUpdatesLine(home string) string {
	ups := client.RecentLinkUpdates(home, time.Now().Add(-7*24*time.Hour))
	type span struct {
		name     string
		from, to int64
		at       int64
	}
	var order []string
	byItem := map[string]*span{}
	for _, u := range ups { // newest first
		k := u.Type + "/" + u.Name
		if sp := byItem[k]; sp != nil {
			sp.from = u.From // an older step of the same item
			continue
		}
		byItem[k] = &span{name: u.Name, from: u.From, to: u.To, at: u.Time}
		order = append(order, k)
	}
	var parts []string
	for i, k := range order {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("+%d more (hearth lib links)", len(order)-3))
			break
		}
		sp := byItem[k]
		parts = append(parts, fmt.Sprintf("%s v%d → v%d (%s)", sp.name, sp.from, sp.to, agoUnix(sp.at)))
	}
	if len(parts) == 0 {
		return ""
	}
	return "updated in the last 7 days: " + strings.Join(parts, ", ")
}

// syncLine describes the background daemon from its heartbeat.
func syncLine(home string) string {
	pid := client.DaemonPID(home)
	if pid == 0 {
		return "background sync NOT running (start: hearth daemon start)"
	}
	hb := client.LoadDaemonStatus(home)
	line := "running"
	if pid > 0 {
		line += fmt.Sprintf(" (pid %d)", pid)
	}
	if hb.LastScan > 0 {
		line += " · checked " + agoUnix(hb.LastScan)
		if time.Since(time.Unix(hb.LastScan, 0)) > 10*time.Minute {
			line += " (stalled? see " + client.DaemonLog(home) + ")"
		}
	}
	if hb.LastUpload > 0 {
		line += fmt.Sprintf(" · last upload %s (%s)", agoUnix(hb.LastUpload), humanize.IBytes(uint64(hb.UploadBytes)))
	}
	if hb.Version != "" && hb.Version != version {
		line += " · runs " + hb.Version + " (restart: hearth daemon stop && hearth daemon start)"
	}
	return line
}

func printNext(next []nextStep) {
	if len(next) == 0 {
		fmt.Println("\nall set")
		return
	}
	fmt.Println("\nnext:")
	for i, n := range next {
		fmt.Printf("  %d. %s\n     %s\n", i+1, n.Why, n.Command)
	}
}

func daemonCmd() *cobra.Command {
	var interval, libInterval, updateInterval time.Duration
	c := &cobra.Command{
		Use:   "daemon",
		Short: "Continuously sync skills library, SSH connectivity, and machine heartbeat in the foreground",
		RunE: func(*cobra.Command, []string) error {
			os.Setenv("HEARTH_DAEMON", "1")
			client.EnsureUserPath() // tools the user installed after whatever started the daemon
			e, err := engine()
			if err != nil {
				return err
			}
			if client.WorkspaceOf(e.Home) == "" {
				os.Setenv("HEARTH_NO_WORKSPACE_DISCOVERY", "1")
				client.PinSafeDaemonCwd(e.Home)
			}
			lock, err := client.LockDaemon(e.Home)
			if err != nil {
				return err
			}
			defer lock.Close()
			confirmDaemonStartup()
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			if e.Cfg.IsWorker() {
				return runWorkerDaemon(ctx, e, lock, interval)
			}
			log.Printf("hearth daemon: syncing every %s to %s", interval, e.Cfg.Server)
			// Other machines of the user reach this one's sshd through the
			// server when they cannot connect to it directly ([ssh] relay).
			if client.RelayOn(e.Home) {
				go e.RunRelayAgent(ctx, nil, log.Printf)
			}
			var lastLib, lastUsage, lastSSHConfig, lastRepos, lastPrune time.Time
			var lastTeamRevision string
			var lastLibMsg, lastLocalOnly string
			// This device's SSH key, so the user's machines accept it.
			if _, err := e.PublishDeviceKey(); err != nil {
				log.Printf("ssh key: %v", err)
			}
			var lastSSH string
			skillTargetsSeen := fmt.Sprint(len(skillTargets()), skillTargets()) // setup installed it for these
			var lastHealth time.Time
			proxySaved := false
			var health client.HealthReport
			shareSeen := map[string]string{} // team/type/name -> last logged op
			hb := client.DaemonStatus{PID: os.Getpid(), Version: version, Started: time.Now().Unix(), Interval: interval.String()}
			// First update check a few minutes after start, then every
			// updateInterval (short-lived daemons still update).
			firstCheck := 5 * time.Minute
			if updateInterval < firstCheck {
				firstCheck = updateInterval
			}
			lastUpdate := time.Now().Add(firstCheck - updateInterval)
			// Resolved now: once the file is replaced, /proc/self/exe names
			// the deleted old build.
			exe, err := selfExe()
			if err != nil {
				log.Printf("self-update disabled: %v", err)
				exe = ""
			}
			var downloads <-chan client.UpdateResult
			var pending client.UpdateResult
			defer func() {
				stop()
				if pending.Staged != "" {
					os.Remove(pending.Staged)
				}
				if downloads != nil {
					r := <-downloads
					if r.Staged != "" {
						os.Remove(r.Staged)
					}
				}
			}()
			t := time.NewTicker(interval)
			defer t.Stop()
			runTick := func() (done bool, retErr error) {
				defer func() {
					if p := recover(); p != nil {
						log.Printf("daemon tick panic: %v\n%s", p, debug.Stack())
					}
				}()
				if ctx.Err() != nil {
					return true, nil
				}
				// Silently migrate existing password-logged-in devices to
				// passwordless AIGate identity vault unlock (one-shot cached).
				e.EnsureIdentityVaultEnrolled()
				if time.Since(lastUsage) >= time.Hour {
					lastUsage = time.Now()
					for _, team := range client.AutoShareTeams(e.Home) {
						if _, err := e.ShareUsage(team); err != nil {
							log.Printf("share usage with %s: %v", team, err)
						}
					}
					if _, err := e.UploadUsage(); err != nil {
						log.Printf("upload usage: %v", err)
					}
				}
				// Credential files written on demand whose time is up.
				if removed, rerr := client.RemoveTempCredentials(e.Home, false, nil); rerr == nil && len(removed) > 0 {
					log.Printf("removed %d credential file(s) written on demand", len(removed))
				}
				if ctx.Err() != nil {
					return true, nil
				}
				// sshd for the user's devices: running, current keys, endpoint published.
				{
					ss, serr := e.EnsureSSHD()
					msg := ""
					switch {
					case serr != nil:
						msg = "ssh: " + serr.Error()
					case ss.Running:
						msg = fmt.Sprintf("ssh: accepting %d key(s) at %s:%d", ss.Keys, ss.Address, ss.Port)
					}
					if msg != lastSSH && msg != "" {
						log.Print(msg)
					}
					lastSSH = msg
					// Workspace login: keep identity.sh current and upgrade
					// legacy rc headers in place without moving or re-adding
					// a block the user removed.
					if ch, err := client.RefreshIdentityRC(e.Home, e.Cfg.Email); err != nil {
						log.Printf("identity block: %v", err)
					} else if len(ch) > 0 {
						log.Printf("identity block updated in %s", strings.Join(ch, ", "))
					}
				}
				if ctx.Err() != nil {
					return true, nil
				}
				// Team repositories this machine syncs (every 2 min: a member's
				// "sync now" is picked up quickly; each binding syncs daily).
				if time.Since(lastRepos) >= 2*time.Minute {
					lastRepos = time.Now()
					teamRepoDaemon(e, log.Printf)
				}
				if time.Since(lastSSHConfig) >= sshConfigInterval {
					lastSSHConfig = time.Now()
					if _, _, err := writeSSHConfig(e, false); err != nil {
						log.Printf("ssh config: %v", err)
					}
				}
				if ctx.Err() != nil {
					return true, nil
				}
				// Publish this machine's architecture, CLI probes, and live resource snapshot.
				if time.Since(lastHealth) >= 5*time.Minute || lastHealth.IsZero() {
					health = e.MachineHealth()
					lastHealth = time.Now()
				} else {
					health.Resources = client.SampleResources(e.Home)
				}
				h := health
				if _, err := e.API.HeartbeatReport(map[string]any{"facts": h.Machine, "profiles": h.Profiles, "workspace": h.Workspace}, map[string]any{"status": h.Status, "client": h.Client, "tools": h.Tools, "issues": h.Issues, "ssh": h.SSH, "resources": h.Resources, "checked_at": h.CheckedAt}); err != nil {
					if client.IsDeviceRemoved(err) {
						return true, daemonDecommission(e, lock)
					}
					log.Printf("health heartbeat: %v", err)
				} else if !proxySaved {
					proxySaved = true
					client.RememberProxy(e.Home) // reached the server: commands from shells without the proxy reuse it
				}
				if ctx.Err() != nil {
					return true, nil
				}
				teamChanged := false
				if hbState, herr := e.API.HeartbeatState(); herr == nil {
					if hbState.TeamRevision != "" {
						if lastTeamRevision != "" && hbState.TeamRevision != lastTeamRevision {
							log.Printf("team packages changed; syncing team packages now")
							teamChanged = true
						}
						lastTeamRevision = hbState.TeamRevision
					}
					if hbState.Intents > 0 {
						// Changes asked for in the Hearth app.
						if lines, err := e.ApplyIntents(); err != nil {
							log.Printf("console changes: %v", err)
						} else {
							for _, l := range lines {
								log.Printf("console: %s", l)
							}
						}
					}
				}
				hb.LastScan = time.Now().Unix()
				runTeamSync := teamChanged
				runShareTop := teamChanged
				libOK := true
				if ctx.Err() == nil && time.Since(lastLib) >= libInterval {
					lastLib = time.Now()
					// An agent installed after setup gets the hearth skill too.
					if ts := skillTargets(); fmt.Sprint(len(ts), ts) != skillTargetsSeen {
						skillTargetsSeen = fmt.Sprint(len(ts), ts)
						if got, err := installSetupSkillTo(false, false); err != nil {
							log.Printf("hearth skill: %v", err)
						} else if len(got) > 0 {
							log.Printf("hearth skill installed for %s", strings.Join(got, ", "))
						}
					}
					// Teams joined or left elsewhere become (or stop being)
					// skill sources; the library push below carries it.
					_, _, _ = e.SyncTeamSources()
					// On-demand machines set up an agent only when its
					// environment is restored (hearth agents pull), not when its
					// CLI shows up.
					r, err := e.LibAuto()
					libOK = err == nil
					hb.LastLibrary, hb.LibraryOp = time.Now().Unix(), r.Op
					if err != nil {
						hb.Fail("library", err)
					} else if strings.HasPrefix(hb.LastError, "library: ") {
						hb.LastError, hb.ErrorAt = "", 0
					}
					if msg := fmt.Sprint(r.Op, err); err != nil && msg != lastLibMsg {
						log.Printf("library: %v", err)
						lastLibMsg = msg
					} else if err == nil && (r.Op == "pushed" || r.Op == "pulled") {
						log.Printf("library %s (version %d)", r.Op, r.Version)
						lastLibMsg = ""
					}
					if err == nil {
						if fs := client.LibLocalOnlyFiles(e.Home); strings.Join(fs, "\n") != lastLocalOnly {
							lastLocalOnly = strings.Join(fs, "\n")
							if len(fs) > 0 {
								log.Printf("library: %d private skill file(s) too large to store encrypted stay on this machine: %s", len(fs), strings.Join(fs, ", "))
							}
						}
					}
					// Secrets of machines and skills that are gone count toward
					// the account's limit; expire them a few times a day.
					if err == nil && time.Since(lastPrune) >= pruneEvery {
						lastPrune = time.Now()
						if n, perr := e.PruneSSHSecrets(); perr == nil && n > 0 {
							log.Printf("deleted the SSH keys of %d removed machine(s)", n)
						}
						if n, perr := e.PruneLibSecrets(); perr == nil && n > 0 {
							log.Printf("deleted %d credential file(s) of skills no longer in the library", n)
						}
					}
					if err == nil {
						runTeamSync = true
						// What a new machine needs, recorded without hearth learn.
						daemonRecord(e, shareSeen)
					}
					runShareTop = true
				}
				if ctx.Err() == nil && runTeamSync && libOK {
					logTeamTop(e, shareSeen)
					logFollow(e, shareSeen)
				}
				if ctx.Err() == nil && runShareTop {
					// The most used skills and agents follow to the user's teams.
					if res, err := e.ShareTop(false); err != nil {
						if msg := "share-top: " + err.Error(); shareSeen[""] != msg {
							log.Print(msg)
							shareSeen[""] = msg
						}
					} else {
						for _, r := range res {
							k := r.Team + "/" + r.Type + "/" + r.Name
							if r.Op != "unchanged" && shareSeen[k] != r.Op+r.Detail {
								log.Printf("team %s: %s %s %s v%d %s", r.Team, r.Op, r.Type, r.Name, r.Version, r.Detail)
							}
							shareSeen[k] = r.Op + r.Detail
						}
					}
				}
				_ = client.SaveDaemonStatus(e.Home, hb)
				if ctx.Err() != nil {
					return true, nil
				}
				select {
				case result := <-downloads:
					if pending.Staged != "" && pending.Staged != result.Staged {
						os.Remove(pending.Staged)
					}
					pending = result
					downloads = nil
				default:
				}
				if pending.Updated && downloads == nil {
					e.WhenRelayIdle(func() {
						if client.AutoUpdateEnabled(e.Home) {
							if err := activateDaemonUpdate(e.Home, exe, pending); err != nil {
								log.Printf("self-update: %v", err)
							}
						}
						if pending.Staged != "" {
							os.Remove(pending.Staged)
						}
						pending = client.UpdateResult{}
					})
				}
				if exe != "" && downloads == nil && updateInterval > 0 && time.Since(lastUpdate) >= updateInterval {
					lastUpdate = time.Now()
					downloads = downloadDaemonUpdate(ctx, e.Home, e.Cfg.Server, exe, pending)
				}
				return false, nil
			}
			for {
				if done, err := runTick(); done {
					if err != nil {
						return err
					}
					_ = e.API.SignOff()
					return nil
				}
				select {
				case <-ctx.Done():
					_ = e.API.SignOff()
					return nil
				case <-t.C:
				}
			}
		},
	}
	c.Flags().DurationVar(&interval, "interval", 60*time.Second, "heartbeat and SSH check interval")
	c.Flags().DurationVar(&libInterval, "lib-interval", 20*time.Minute, "library sync interval")
	c.Flags().DurationVar(&updateInterval, "update-interval", defaultUpdateInterval, "how often to install a new hearth build from the server (0 = never; hearth self-update --auto off)")
	var restartDelay, restartGrace time.Duration
	var restartDetached bool
	restartCmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart the background daemon (safe over relay SSH with --detached)",
		RunE: func(*cobra.Command, []string) error {
			home := client.Home()
			if _, err := client.LoadConfig(home); err != nil {
				return err
			}
			exe, err := selfExe()
			if err != nil {
				return err
			}
			if restartDetached {
				if restartDelay <= 0 {
					restartDelay = time.Second
				}
				if err := client.ScheduleDaemonRestart(home, exe, restartDelay); err != nil {
					return err
				}
				fmt.Println("daemon restart scheduled")
				return nil
			}
			pid, err := client.RestartDaemon(home, exe, restartDelay, restartGrace)
			if err != nil {
				return err
			}
			fmt.Printf("daemon restarted (pid %d), log %s\n", pid, client.DaemonLog(home))
			return nil
		},
	}
	restartCmd.Flags().DurationVar(&restartDelay, "delay", 0, "wait before stopping the running daemon")
	restartCmd.Flags().DurationVar(&restartGrace, "grace", 10*time.Second, "how long to wait for SIGTERM before SIGKILL")
	restartCmd.Flags().BoolVar(&restartDetached, "detached", false, "detach the restart into its own session so an SSH/relay caller can exit cleanly first")

	c.AddCommand(&cobra.Command{
		Use: "start", Short: "Start the daemon in the background",
		RunE: func(*cobra.Command, []string) error {
			if _, err := client.LoadConfig(client.Home()); err != nil {
				return err
			}
			return startDaemon()
		},
	}, &cobra.Command{
		Use: "stop", Short: "Stop the background daemon",
		RunE: func(*cobra.Command, []string) error {
			if err := client.StopDaemon(client.Home(), 30*time.Second); err != nil {
				return err
			}
			fmt.Println("daemon stopped")
			return nil
		},
	}, restartCmd, &cobra.Command{
		Use: "status", Short: "Show whether the daemon is running",
		RunE: func(*cobra.Command, []string) error {
			switch pid := client.DaemonPID(client.Home()); {
			case pid == 0:
				fmt.Println("daemon: not running")
			case pid < 0:
				fmt.Println("daemon: running (pid unknown)")
			default:
				fmt.Printf("daemon: running (pid %d), log %s\n", pid, client.DaemonLog(client.Home()))
			}
			return nil
		},
	}, &cobra.Command{
		Use:   "rc [on|off|status]",
		Short: "Enable, disable, or inspect managed ~/.bashrc and ~/.zshrc identity blocks",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home := client.Home()
			mode := "status"
			if len(args) == 1 {
				mode = strings.ToLower(strings.TrimSpace(args[0]))
			}
			switch mode {
			case "status":
				state := "on"
				if !client.IdentityRCEnabled(home) {
					state = "off"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "shell rc management: %s (home: %s)\n", state, home)
				return nil
			case "off":
				changed, err := client.SetIdentityRC(home, false)
				if err != nil {
					return err
				}
				if len(changed) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "shell rc management disabled; removed block from %s\n", strings.Join(changed, ", "))
				} else {
					fmt.Fprintln(cmd.OutOrStdout(), "shell rc management disabled")
				}
				return nil
			case "on":
				changed, err := client.SetIdentityRC(home, true)
				if err != nil {
					return err
				}
				if len(changed) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "shell rc management enabled; updated %s\n", strings.Join(changed, ", "))
				} else {
					fmt.Fprintln(cmd.OutOrStdout(), "shell rc management enabled")
				}
				return nil
			default:
				return fmt.Errorf("expected on, off, or status (got %q)", args[0])
			}
		},
	})
	return c
}

func startDaemon() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	pid, err := client.StartDaemon(client.Home(), exe)
	if errors.Is(err, client.ErrDaemonRunning) {
		fmt.Printf("daemon already running (pid %d)\n", pid)
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Printf("daemon started (pid %d), log %s\n", pid, client.DaemonLog(client.Home()))
	return nil
}

// pruneEvery is how often the daemon deletes secrets of removed machines
// and skills.
const pruneEvery = 6 * time.Hour

// sshConfigInterval is how often the daemon refreshes ~/.ssh/config with
// reachable machine routes.
const sshConfigInterval = 5 * time.Minute

func isSSHContext() bool {
	return os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_CLIENT") != "" || os.Getenv("SSH_TTY") != ""
}

func selfUpdateCmd() *cobra.Command {
	var server, auto, tag string
	var machines []string
	var all bool
	var concurrency int
	c := &cobra.Command{
		Use:   "self-update",
		Short: "Replace this binary (or online machines with --all/--tag/--machines) with the server's build",
		Long: "The background daemon also does this by itself every few hours (after the server publishes a new build).\n" +
			"Turn that off on this machine with --auto off; a server admin can turn it off for everyone with\n" +
			"`hearth server --no-client-auto-update`.\n\n" +
			"Pass --all, --tag, or --machines to trigger self-update concurrently across your online machines;\n" +
			"over SSH (including relay tunnels), daemon restarts are detached so the SSH session exits cleanly first.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if all || len(machines) > 0 || strings.TrimSpace(tag) != "" {
				if auto != "" {
					return errors.New("--auto applies to this machine only (omit --all/--tag/--machines)")
				}
				e, err := engine()
				if err != nil {
					return err
				}
				remoteCmd := `export PATH="$HOME/.local/bin:$PATH"; hearth self-update`
				if server != "" {
					remoteCmd += " --server " + shellQuote(server)
				}
				res, err := runOnMachines(cmd.Context(), e, mcpserver.BatchExecRequest{
					Machines:    machines,
					Tag:         tag,
					All:         all,
					Command:     remoteCmd,
					Concurrency: concurrency,
					TimeoutSec:  120,
				})
				if err != nil {
					return err
				}
				os.Stdout.WriteString(formatBatchCLI(res))
				if res.Failed > 0 {
					return fmt.Errorf("%d of %d machine(s) failed to update", res.Failed, res.Total)
				}
				return nil
			}
			home := client.Home()
			switch auto {
			case "":
			case "on", "off":
				if err := client.SetAutoUpdate(home, auto == "on"); err != nil {
					return err
				}
				fmt.Printf("automatic updates by the daemon: %s on this machine\n", auto)
				return nil
			case "status":
				state := "on"
				if !client.AutoUpdateEnabled(home) {
					state = "off"
				}
				fmt.Printf("version %s; automatic updates by the daemon: %s (every %s)\n", version, state, defaultUpdateInterval)
				if client.DevBuild(version) {
					fmt.Println("this is a development build: the daemon keeps it until you run hearth self-update")
				}
				return nil
			default:
				return fmt.Errorf("--auto takes on, off or status")
			}
			if server == "" {
				cfg, err := client.LoadConfig(home)
				if err != nil {
					return fmt.Errorf("%w (or pass --server)", err)
				}
				server = cfg.Server
			}
			exe, err := selfExe()
			if err != nil {
				return err
			}
			r, err := client.SelfUpdate(home, server, exe)
			if err != nil {
				return err
			}
			if !r.Updated {
				fmt.Printf("%s is up to date (%s)\n", r.Path, describeBuild(r))
				return nil
			}
			if why := client.AutoUpdateSkip(version, r.Version); why != "" {
				fmt.Printf("note: replaced %s; the daemon would have kept it: %s\n", version, why)
			}
			fmt.Printf("updated %s to %s (%s)\n", r.Path, client.PlatformBinary(), describeBuild(r))
			// Refresh bundled skills before restarting the daemon (which may close a relay SSH session).
			if out, err := refreshSkills(r.Path); err != nil {
				fmt.Printf("skills: %v\n%s", err, out)
			} else {
				fmt.Print(out)
			}
			if client.DaemonPID(home) != 0 {
				if isSSHContext() {
					if err := client.ScheduleDaemonRestart(home, r.Path, time.Second); err != nil {
						return fmt.Errorf("restart the daemon yourself: %w", err)
					}
					fmt.Println("daemon restart scheduled on the new binary")
				} else {
					pid, err := client.RestartDaemon(home, r.Path, 0, 10*time.Second)
					if err != nil {
						return fmt.Errorf("restart the daemon yourself: %w", err)
					}
					fmt.Printf("daemon restarted on the new binary (pid %d)\n", pid)
				}
			}
			return nil
		},
	}
	c.Flags().StringVar(&server, "server", "", "server URL (default: the one you are logged in to)")
	c.Flags().StringVar(&auto, "auto", "", "on | off | status: whether the daemon installs new builds by itself on this machine")
	c.Flags().BoolVar(&all, "all", false, "update all online machines concurrently")
	c.Flags().StringSliceVar(&machines, "machines", nil, "update these machines concurrently (comma-separated or repeated)")
	c.Flags().StringVar(&tag, "tag", "", "update all online machines with this tag")
	c.Flags().IntVar(&concurrency, "concurrency", defaultBatchConcurrency, "max concurrent updates with --all/--tag/--machines")
	return c
}

// defaultUpdateInterval is how often the daemon looks for a new build (a
// small manifest request; the binary is downloaded only when it changed).
const defaultUpdateInterval = 30 * time.Minute

// lastUpdateSkip: the daemon logs why it keeps this build once, not every check.
var lastUpdateSkip string

func describeBuild(r client.UpdateResult) string {
	if r.Version != "" {
		return r.Version + ", " + r.SHA256[:12]
	}
	return r.SHA256[:12]
}

// selfExe is the real path of the running binary (symlinks resolved).
func selfExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

func refreshSkills(exe string) (string, error) {
	out, err := exec.Command(exe, "onboard", "install-skill", "--quiet").CombinedOutput()
	return string(out), err
}

func sumCounts(m map[string]int) (n int) {
	for _, v := range m {
		n += v
	}
	return n
}

func joinCounts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		keys[i] = fmt.Sprintf("%s: %d", k, m[k])
	}
	return strings.Join(keys, ", ")
}

// logTeamTop runs SyncTeamTop from the daemon: renders and pushes when the
// automatic team links changed, and logs each change once.
func logTeamTop(e *client.Engine, seen map[string]string) {
	res, changed, err := e.SyncTeamTop(false)
	if err != nil {
		if msg := "team items: " + err.Error(); seen["use-top"] != msg {
			log.Print(msg)
			seen["use-top"] = msg
		}
		return
	}
	for _, r := range res {
		k := "use/" + r.Source + "/" + r.Type + "/" + r.Name
		if r.Op != "unchanged" && seen[k] != r.Op+r.Detail {
			log.Printf("team %s: %s %s %s v%d %s", r.Source, r.Op, r.Type, r.Name, r.Version, r.Detail)
		}
		seen[k] = r.Op + r.Detail
	}
	if !changed {
		return
	}
	if _, err := e.Render(false); err != nil {
		log.Printf("render: %v", err)
	}
	if _, err := e.LibPush(false); err != nil {
		log.Printf("library push: %v", err)
	}
}

// logFollow moves the links that follow a team's newest version, logs what
// changed, and renders and pushes when something did.
func logFollow(e *client.Engine, seen map[string]string) {
	ups, err := e.FollowUpdates()
	if err != nil {
		if msg := "skill updates: " + err.Error(); seen["follow"] != msg {
			log.Print(msg)
			seen["follow"] = msg
		}
	} else {
		delete(seen, "follow")
	}
	if len(ups) == 0 {
		return
	}
	for _, u := range ups {
		log.Printf("updated %s %s from %s: v%d -> v%d %s", u.Type, u.Name, u.Source, u.From, u.To, strings.Join(u.Changes, " "))
	}
	if _, err := e.Render(false); err != nil {
		log.Printf("render: %v", err)
	}
	if _, err := e.LibPush(false); err != nil {
		log.Printf("library push: %v", err)
	}
}

// daemonDecommission runs when the server says this machine was removed
// from the account: hearth undoes what it set up here, deletes its private
// data, and the daemon exits for good.
func daemonDecommission(e *client.Engine, lock *os.File) error {
	log.Printf("this machine was removed from the Hearth account; cleaning up hearth's files and stopping")
	lock.Close()
	done, err := client.Decommission(e.Home)
	for _, d := range done {
		log.Printf("removed: %s", d)
	}
	if err != nil {
		log.Printf("cleanup finished with errors: %v", err)
	}
	return nil
}

// runWorkerDaemon runs the lightweight daemon loop for scoped worker devices:
// only relay agent, managed sshd, and worker heartbeats (no vault, library,
// secrets, SSH config writes, rc-file edits, usage uploads, or self-update).
func runWorkerDaemon(ctx context.Context, e *client.Engine, lock *os.File, interval time.Duration) error {
	log.Printf("hearth worker daemon: heartbeating every %s to %s (device %s, ephemeral=%t)",
		interval, e.Cfg.Server, e.Cfg.DeviceID, e.Cfg.Ephemeral)
	if client.RelayOn(e.Home) {
		go e.RunRelayAgent(ctx, nil, log.Printf)
	}
	hb := client.DaemonStatus{
		PID:      os.Getpid(),
		Version:  version,
		Started:  time.Now().Unix(),
		Interval: interval.String(),
	}
	var lastSSH string
	t := time.NewTicker(interval)
	defer t.Stop()

	runTick := func() (done bool, removed bool) {
		defer func() {
			if p := recover(); p != nil {
				log.Printf("worker daemon tick panic: %v\n%s", p, debug.Stack())
			}
		}()
		if ctx.Err() != nil {
			return true, false
		}
		ss, serr := e.EnsureSSHD()
		msg := ""
		switch {
		case serr != nil:
			msg = "ssh: " + serr.Error()
		case ss.Running:
			msg = fmt.Sprintf("ssh: accepting %d key(s) at %s:%d", ss.Keys, ss.Address, ss.Port)
		}
		if msg != lastSSH && msg != "" {
			log.Print(msg)
		}
		lastSSH = msg
		if ctx.Err() != nil {
			return true, false
		}
		if err := e.WorkerHeartbeatReport(version); err != nil {
			if client.IsDeviceRemoved(err) || client.StatusOf(err) == 401 {
				log.Printf("worker device removed or unauthorized (%v); stopping sshd and cleaning up", err)
				_ = lock.Close()
				_ = client.StopSSHD(e.Home)
				if lerr := client.LeaveWorker(e.Home); lerr != nil {
					log.Printf("worker cleanup: %v", lerr)
				}
				return true, true
			}
			log.Printf("worker heartbeat: %v", err)
			hb.Fail("heartbeat", err)
		} else if strings.HasPrefix(hb.LastError, "heartbeat: ") {
			hb.LastError, hb.ErrorAt = "", 0
		}
		hb.LastScan = time.Now().Unix()
		_ = client.SaveDaemonStatus(e.Home, hb)
		return ctx.Err() != nil, false
	}

	for {
		done, removed := runTick()
		if done {
			if !removed {
				_ = e.API.SignOff()
			}
			return nil
		}
		select {
		case <-ctx.Done():
			_ = e.API.SignOff()
			return nil
		case <-t.C:
		}
	}
}
