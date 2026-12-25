package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
)

// setupCmd is the one-shot "new machine" flow run by install.sh:
// log in (if needed), sync skills/library and machine setup, and start the background daemon.
func setupCmd() *cobra.Command {
	var server, email, device, caCert, invite, team string
	var installToken string
	var aigate bool
	var insecure, noDaemon, yes, create, switchLogin, noRegister, noImport, noApp, full, newLogin, shared bool
	var alias string
	var continued *takenOver
	// Activate (in the root pre-run) sets HEARTH_HOME even for an implicit
	// default. Remember whether the user actually selected a home.
	implicitHome := os.Getenv("HEARTH_HOME") == "" && os.Getenv("HEARTH_WORKSPACE") == ""
	c := &cobra.Command{
		Use:   "setup",
		Short: "Log in, enable SSH, and start background sync (new machine; --full also syncs skills and credentials)",
		RunE: func(cmd *cobra.Command, _ []string) (setupErr error) {
			home := client.HomeWithFallback(false)
			if shared && client.WorkspaceOf(home) == "" && !isTTY() {
				return errors.New("--shared requires --workspace <your directory> (or run from inside a workspace) in non-interactive mode")
			}
			out := newSetupOut()
			defer func() { out.close(setupErr) }()
			out.line("version", version)
			if server == "" {
				if server = strings.TrimSpace(client.DefaultServer(home)); server == "" {
					if prev := client.LoadSetupState(home); prev != nil && prev.Server != "" {
						server = prev.Server
					}
				}
				if server == "" {
					return errors.New("which server? pass --server <url> (the address your admin gave you, as in the install command)")
				}
			}
			cfg, err := client.LoadConfig(home)
			if installToken == "" {
				installToken = os.Getenv("HEARTH_INSTALL_TOKEN")
			}
			// A copied one-time command names its account. Never guess it from the
			// shared directory if that part of the command is missing.
			if !cmd.Flags().Changed("aigate") && (invite != "" || installToken != "") {
				aigate = false // Explicit invite registration and one-time provisioning have their own bootstrap flows.
			}
			// On servers with EAC/Ruliu OAuth2 enabled, default `hearth setup`
			// (including `--new`, when no --token, no --invite, no HEARTH_PASSWORD,
			// and no matching saved login) to passwordless AIGate QR login unless
			// the user explicitly passed --aigate=false.
			var serverInfo client.ServerInfo
			var serverInfoLoaded bool
			hasMatchingSavedLogin := err == nil && !switchLogin && sameServer(cfg.Server, server) &&
				(email == "" || strings.EqualFold(cfg.Email, email))
			otherLockedLogin := err == nil && !switchLogin && !sameServer(cfg.Server, server) &&
				!(implicitHome && home == client.DefaultHome())
			if !aigate && !cmd.Flags().Changed("aigate") && installToken == "" && invite == "" &&
				os.Getenv("HEARTH_PASSWORD") == "" && !hasMatchingSavedLogin && !otherLockedLogin {
				if prepErr := prepareServer(server, caCert, insecure); prepErr != nil {
					return prepErr
				}
				if info, infoErr := client.FetchServerInfo(home, server); infoErr == nil {
					serverInfo, serverInfoLoaded = info, true
					if info.AIGateOAuth && (!info.AIGateLoopback || client.CanOpenBrowser()) {
						aigate = true
					}
				}
			}
			var scan *client.AIGateScan
			if aigate {
				if invite != "" {
					return errors.New("--invite cannot be combined with --aigate; AIGate auto-creates accounts on scan (pass --aigate=false to register with an invite code and master password)")
				}
				if prepErr := prepareServer(server, caCert, insecure); prepErr != nil {
					return prepErr
				}
				scanned, scanErr := client.ScanAIGateForServer(cmd.Context(), home, server, email)
				if scanErr != nil {
					return scanErr
				}
				scan, email = scanned, scanned.Email
			}
			if installToken != "" && (create || invite != "") {
				return errors.New("a one-time install cannot be combined with --new or --invite; copy a fresh install command")
			}
			if installToken != "" && strings.TrimSpace(email) == "" {
				return errors.New("a one-time install requires --email; copy the complete install command")
			}
			if email == "" && err == nil && !switchLogin && !create && invite == "" && sameServer(cfg.Server, server) {
				if prev := client.LoadSetupState(home); setupStateResumable(prev, cfg, err, server, cfg.Email, switchLogin) {
					email = cfg.Email
				} else {
					if !isTTY() || yes {
						return errors.New("a Hearth login already exists; pass --email <your email> to choose the account")
					}
					picked, pickErr := chooseSetupAccount(cfg.Email, orDefault(client.WorkspaceOf(home), home), askLine)
					if pickErr != nil {
						return pickErr
					}
					if picked == "" {
						out.printLine("Next", "In your Hearth app, copy your own one-time install command from Machines. Paste and run it at the shell prompt in this directory. The existing login is unchanged.")
						return nil
					}
					email = picked
				}
			}
			if email == "" && !switchLogin {
				if prev := client.LoadSetupState(home); prev != nil && prev.Email != "" && setupStateResumable(prev, cfg, err, server, prev.Email, switchLogin) {
					email = prev.Email
				}
			}
			if email == "" {
				// Same as login: the account comes from this machine's local
				// identity (existing login, $HEARTH_IDENTITY, git user.email).
				if prepErr := prepareServer(server, caCert, insecure); prepErr != nil {
					return prepErr
				}
				detect := client.DetectIdentity
				if switchLogin {
					detect = client.DetectLocalIdentity
				}
				if id, ok := detect(home); ok && id.Email != "" {
					email = id.Email
					out.line("account", id.Email+" (from "+id.Source+")")
				} else {
					// Nothing says which of the people known here is asking.
					picked, perr := pickIdentity(home)
					if perr != nil {
						return perr
					}
					email = picked
					out.line("account", email)
				}
			}
			// A workspace directory another person uses too (a shared Unix
			// account): their login there is left alone, this person gets a
			// home of their own in it (<ws>/.hearth/users/<email>).
			// The first login's shell startup file may have exported HEARTH_HOME
			// before this workspace was shared. Stay within the same workspace.
			ws := client.WorkspaceOf(home)
			sharedShell := ws != "" && os.Getenv("HEARTH_USER") == "" && client.FindWorkspace(".") == ws && filepath.Clean(home) == filepath.Clean(client.WorkspaceHome(ws))
			if ws != "" && (implicitHome || sharedShell) && !switchLogin && err == nil && !strings.EqualFold(cfg.Email, email) {
				if own := client.WorkspaceHomeFor(ws, email); filepath.Clean(own) != filepath.Clean(home) {
					other := cfg.Email
					if own, err = client.InitWorkspaceHome(ws, own); err != nil {
						return err
					}
					client.LeaveHome(home)
					os.Setenv("HEARTH_HOME", own)
					os.Setenv("HEARTH_WORKSPACE", ws)
					os.Unsetenv("HEARTH_WORKSPACE_FROM_PROFILE")
					home = client.Activate()
					cfg, err = client.LoadConfig(home)
					out.fact("workspace", fmt.Sprintf("%s is also used by %s; your state is kept apart in %s", ws, other, home))
				}
			}
			// Don't redirect an explicit home, a different account, or an intentional new login.
			sameLogin := err == nil && sameServer(cfg.Server, server) && strings.EqualFold(cfg.Email, email)
			// A Unix account several people share: ~/.hearth may hold another
			// person's login. It is left alone; this person's login goes into
			// a workspace of their own (an existing one, or one they choose).
			occupiedBy := ""
			if implicitHome && home == client.DefaultHome() && err == nil && !sameLogin && !switchLogin {
				occupiedBy = cfg.Email + " on " + cfg.Server
			}
			if implicitHome && home == client.DefaultHome() && !cmd.Flags().Changed("workspace") &&
				!create && !switchLogin && invite == "" && device == "" && (errors.Is(err, client.ErrNotLoggedIn) || sameLogin || occupiedBy != "") {
				var pick func([]string) (string, bool)
				if isTTY() && installToken != "" {
					pick = func(choices []string) (string, bool) {
						return out.ask("Which existing login should this installation use?",
							[]string{"Type its number. No logins will be merged or removed."}, choices, "number")
					}
				}
				m, findErr := existingSetupWorkspace(server, email, sameLogin, installToken != "", pick)
				if findErr != nil {
					return findErr
				}
				if m != nil && m.Home != home {
					if err := prepareServer(server, caCert, insecure); err != nil {
						return err
					}
					if !aigate {
						if err := verifySetupReuse(home, m.Home, m.Config, installToken); err != nil {
							return err
						}
						installToken = "" // consumed against the existing device
					}
					client.LeaveHome(home)
					os.Setenv("HEARTH_HOME", m.Home)
					os.Setenv("HEARTH_WORKSPACE", m.Workspace)
					os.Unsetenv("HEARTH_WORKSPACE_FROM_PROFILE")
					home, cfg, err = client.Activate(), m.Config, nil
					out.line("workspace", "reusing "+m.Workspace+" (existing device; no new login)")
					occupiedBy = ""
				}
			}
			staging := ""
			if occupiedBy != "" {
				if !isTTY() {
					return fmt.Errorf("~/.hearth is logged in as %s (another login on this account) and is left alone; "+
						"run setup again with --workspace <your directory> to keep your login there; no device was added", occupiedBy)
				}
				if staging, err = client.NewSetupHome(); err != nil {
					return err
				}
				defer func() {
					// Still here: setup stopped before the login moved into a
					// workspace. Nothing in it is used again.
					if staging != "" {
						_ = os.RemoveAll(staging)
					}
				}()
				client.LeaveHome(home)
				os.Setenv("HEARTH_HOME", staging)
				home = staging
				cfg, err = client.LoadConfig(home)
				out.fact("login", fmt.Sprintf("~/.hearth is logged in as %s; that login is left alone, yours goes into your own directory", occupiedBy))
			}
			if def, ok := client.MovableLogin(home); ok && sameServer(def.Server, server) && strings.EqualFold(def.Email, email) {
				// A second login of the same account on this machine is a
				// second device: both daemons would scan the same sessions.
				ws := client.WorkspaceOf(home)
				return fmt.Errorf("~/.hearth is already logged in as %s on this machine; move that login into this workspace instead:\n"+
					"  hearth init --move-login %s && cd %s && hearth daemon start", def.Email, ws, ws)
			}

			prevState := client.LoadSetupState(home)
			resuming := setupStateResumable(prevState, cfg, err, server, email, switchLogin)
			var state *client.SetupState
			if resuming {
				state = prevState
				msg := fmt.Sprintf("resuming from %s", state.ResumeStage())
				if lastDone := state.LastCompletedStage(); lastDone != "" {
					msg += fmt.Sprintf(" (last completed: %s)", lastDone)
				}
				out.fact("resume", msg)
			} else {
				state = &client.SetupState{
					Server:    strings.TrimRight(server, "/"),
					Email:     email,
					Home:      home,
					Workspace: client.WorkspaceOf(home),
				}
			}
			syncStateMeta := func() {
				state.Server = strings.TrimRight(server, "/")
				state.Email = email
				state.Home = home
				state.Workspace = client.WorkspaceOf(home)
				if cfg != nil && cfg.DeviceID != "" {
					state.DeviceID = cfg.DeviceID
				}
			}
			markDone := func(stage, note string) {
				syncStateMeta()
				_ = state.MarkDone(home, stage, note)
			}
			markDoneIfPending := func(stage, note string) {
				if state.Done(stage) {
					return
				}
				markDone(stage, note)
			}
			failStage := func(stage string, err error) error {
				if err == nil {
					return nil
				}
				if staging == "" {
					syncStateMeta()
					_ = state.MarkFailed(home, stage, err)
				}
				out.fact("stopped", fmt.Sprintf("stage %s failed; resume with: %s", stage, setupResumeCommandForHome(home, client.WorkspaceOf(home), server, email)))
				return err
			}

			switch {
			case scan != nil && err == nil && sameServer(cfg.Server, server) && strings.EqualFold(cfg.Email, email):
				name := orDefault(device, cfg.DeviceName)
				cfg, err = scan.Login(home, server, name, installToken, aigateVaultPasswordPromptWithIO(email, cmd.InOrStdin(), cmd.ErrOrStderr()))
				if err != nil {
					return failStage(client.SetupStageLogin, err)
				}
				out.line("login", "verified "+email+" with AIGate")
				markDoneIfPending(client.SetupStageLogin, "verified with AIGate")
			case err == nil && sameServer(cfg.Server, server) && strings.EqualFold(cfg.Email, email):
				if installToken != "" {
					if err := prepareServer(server, caCert, insecure); err != nil {
						if prevState == nil || prevState.IsComplete() {
							return err
						}
						return failStage(client.SetupStageLogin, err)
					}
					if err := verifySetupReuse(home, home, cfg, installToken); err != nil {
						if prevState == nil || prevState.IsComplete() {
							return err
						}
						return failStage(client.SetupStageLogin, err)
					}
				}
				out.line("login", "using saved login for "+cfg.Email)
				markDoneIfPending(client.SetupStageLogin, "using saved login")
			case err == nil && !switchLogin:
				return client.CheckSwitch(home, server, email)
			case err == nil || errors.Is(err, client.ErrNotLoggedIn):
				// Fresh login creates a new device identity: never carry over
				// post-login resume state from an earlier device.
				resuming = false
				state = &client.SetupState{
					Server:    strings.TrimRight(server, "/"),
					Email:     email,
					Home:      home,
					Workspace: client.WorkspaceOf(home),
				}
				if err := prepareServer(server, caCert, insecure); err != nil {
					return failStage(client.SetupStageLogin, err)
				}
				if device == "" {
					device, _ = os.Hostname()
				}
				if scan == nil && (create || invite != "") {
					switch mode := client.Registration(home, server); {
					case mode == "closed":
						return failStage(client.SetupStageLogin, fmt.Errorf("%s does not accept new accounts; ask its admin", server))
					case mode == "invite" && invite == "":
						return failStage(client.SetupStageLogin, fmt.Errorf("%s needs an invite code for new accounts (ask its admin: hearth server invite); pass --invite", server))
					}
				}
				via := ""
				if scan != nil {
					cfg, err = scan.Login(home, server, device, installToken, aigateVaultPasswordPromptWithIO(email, cmd.InOrStdin(), cmd.ErrOrStderr()))
					if err != nil {
						return failStage(client.SetupStageLogin, err)
					}
					via = " with AIGate"
				} else if installToken != "" {
					// A one-time install never falls back to a password prompt.
					cfg, err = client.LoginWithInstallToken(home, server, email, installToken, device)
					if err != nil {
						return failStage(client.SetupStageLogin, err)
					}
					via = " with the one-time install command (no password needed)"
				} else {
					pw, err := readPassword("Hearth password for "+email+": ", create || invite != "")
					if err != nil {
						return failStage(client.SetupStageLogin, err)
					}
					if create || invite != "" {
						// First machine of a new account: register, then log in.
						rk, err := client.Register(home, server, email, pw, invite)
						switch {
						case err == nil:
							printRecoveryKey(email, rk)
						case client.StatusOf(err) == 409:
							out.line("account", "exists already; invite not used")
						default:
							return failStage(client.SetupStageLogin, err)
						}
					}
					cfg, err = client.Login(home, server, email, pw, device)
					if errors.Is(err, client.ErrBadLogin) {
						if !serverInfoLoaded {
							if info, infoErr := client.FetchServerInfo(home, server); infoErr == nil {
								serverInfo, serverInfoLoaded = info, true
							}
						}
						if !create && invite == "" && !noRegister &&
							(serverInfo.Registration == "open" || serverInfo.Registration == "approval") {
							// No account with this password: on an open server that
							// usually means a new user. Register them right here.
							if cfg, err = registerOnSetup(home, server, email, pw, device, serverInfo.AIGateOAuth); err != nil {
								return failStage(client.SetupStageLogin, err)
							}
						} else if serverInfo.AIGateOAuth {
							err = fmt.Errorf("%w (use `hearth setup --aigate` for Ruliu/EAC QR login, or copy a passwordless one-time command via Hearth app (+ 复制接入命令) / `hearth machine install-command`)", err)
						}
					}
					if err != nil {
						return failStage(client.SetupStageLogin, err)
					}
				}
				out.line("login", "signed in"+via)
				markDone(client.SetupStageLogin, "signed in"+via)
				// Record the restore policy before prompting. If naming fails or is
				// interrupted, retrying setup must not restore credentials by default.
				if err := client.SetOnDemand(home, !full); err != nil {
					return failStage(client.SetupStageLogin, err)
				}
				// Its name first: a new machine with an offline machine's
				// name (or this one before its disk was reset) continues
				// that machine, workspace included.
				continued, err = nameNewMachine(out, home, alias)
				if err != nil {
					return failStage(client.SetupStageNamed, err)
				}
				markDone(client.SetupStageNamed, alias)
				// Where this person works on this machine: keep ~/.hearth for
				// single-user installs (preserving surviving PVC workspace state
				// on takeover), and isolate into a workspace when ~/.hearth is
				// occupied or --shared is requested.
				home, err = chooseSetupWorkspace(out, home, cfg, continued, staging != "" || shared)
				if err != nil {
					return failStage(client.SetupStageWorkspace, err)
				}
				staging = ""
				if continued != nil {
					// A surviving workspace may have kept its old restore policy.
					if err := client.SetOnDemand(home, !full); err != nil {
						return failStage(client.SetupStageWorkspace, err)
					}
				}
				markDone(client.SetupStageWorkspace, client.WorkspaceOf(home))
				newLogin = true
			default:
				return failStage(client.SetupStageLogin, err)
			}

			namedNow := newLogin
			if !newLogin && resuming && !state.Done(client.SetupStageNamed) {
				continued, err = nameNewMachine(out, home, alias)
				if err != nil {
					return failStage(client.SetupStageNamed, err)
				}
				markDone(client.SetupStageNamed, alias)
				namedNow = true
			}
			if !newLogin && resuming && !state.Done(client.SetupStageWorkspace) {
				home, err = chooseSetupWorkspace(out, home, cfg, continued, shared)
				if err != nil {
					return failStage(client.SetupStageWorkspace, err)
				}
				if continued != nil {
					// A surviving workspace may have kept its old restore policy.
					if err := client.SetOnDemand(home, !full); err != nil {
						return failStage(client.SetupStageWorkspace, err)
					}
				}
				markDone(client.SetupStageWorkspace, client.WorkspaceOf(home))
			}

			if shared && client.WorkspaceOf(home) != "" {
				if err := client.SetWorkspaceShared(home, true); err != nil {
					return failStage(client.SetupStageWorkspace, err)
				}
			}
			rememberServerURL(home, cfg.Server)
			client.RememberSetupWorkspace(home, cfg)
			// A login reused from an earlier setup already has its home in
			// place; record that login and workspace are complete so a retry
			// after a later failure resumes cleanly from the stopped stage.
			markDoneIfPending(client.SetupStageLogin, "using saved login")
			markDoneIfPending(client.SetupStageWorkspace, client.WorkspaceOf(home))

			e, err := engine()
			if err != nil {
				return failStage(client.SetupStageLogin, err)
			}
			// A new name for a machine that was logged in already.
			if !namedNow && alias != "" {
				if _, err := chooseSetupAlias(out, e, alias); err != nil {
					return failStage(client.SetupStageNamed, err)
				}
				markDone(client.SetupStageNamed, alias)
			} else {
				markDoneIfPending(client.SetupStageNamed, "already named")
			}

			skipLibrary := resuming && state.Done(client.SetupStageLibrary) && !full && team == ""
			if skipLibrary {
				out.line("library", "already completed (skipped on resume)")
			} else {
				var libErr error
				// Default setup is intentionally lightweight: log in, assign the default
				// machine name, enable SSH/relay, and start background sync without
				// pulling credentials, auto-importing local files, or rendering agents
				// until requested (`hearth agents pull <agent>` or `hearth setup --full`).
				onDemand := client.OnDemand(home)
				agentsNow := !onDemand || client.HasMachineAgents(home)
				out.quiet(func() {
					if !agentsNow {
						// Record an explicit empty agent selection so skills/MCP stay
						// on demand until the user pulls an agent or runs --full.
						if err := client.SetMachineAgents(home, nil); err != nil {
							fmt.Println("agents:", err)
						}
						return
					}
					if libErr = pullAndRenderThen(e, false, func() { chooseMachineAgents(e) }); libErr != nil {
						chooseMachineAgents(e)
					}
					if _, err := client.EnsureUserConfig(home); err != nil {
						fmt.Println("config:", err)
					}
				})
				libNote := "synced"
				if libErr != nil {
					out.warn("library", libErr)
					libNote = "warning: " + libErr.Error()
				} else if !agentsNow {
					libNote = "on demand"
				}
				if !onDemand || team != "" {
					out.quiet(func() {
						setupTeam(out, e, team)
					})
				}
				out.quiet(func() {
					if onDemand {
						return // managed credentials are only written on demand or with --full
					}
					rs, err := e.RestoreSecretFiles(false)
					for _, r := range rs {
						fmt.Printf("secret %-24s %s %s\n", r.Name, r.Action, r.Path)
					}
					if err != nil {
						out.warn("secrets", err)
					}
				})
				// Only scan and upload local skills during an explicit --full setup;
				// lightweight new-machine onboarding avoids pushing files automatically.
				if !onDemand && !noImport {
					out.quiet(func() { autoRecord(e, func(f string, a ...any) { fmt.Printf(f+"\n", a...) }) })
				}
				markDone(client.SetupStageLibrary, libNote)
			}

			if resuming && state.Done(client.SetupStageMCP) && !full {
				out.line("mcp", "already completed (skipped on resume)")
			} else {
				mcpNote := "skipped"
				out.quiet(func() {
					if len(client.MachineAgents(home)) == 0 {
						return // no agent set up here yet
					}
					if done, err := installSkillMCP(true); err != nil {
						out.warn("mcp", err)
						mcpNote = "warning: " + err.Error()
					} else if len(done) > 0 {
						fmt.Println("hearth MCP: registered with " + strings.Join(done, ", "))
						mcpNote = "registered with " + strings.Join(done, ", ")
					} else {
						mcpNote = "already registered"
					}
				})
				markDone(client.SetupStageMCP, mcpNote)
			}

			// What this machine has now, one line per kind.
			if ma := client.MachineAgents(home); len(ma) > 0 {
				skills, agents := libraryCounts(home)
				out.line("library", fmt.Sprintf("%s and %s, linked into %s", plural(skills, "skill", "skills"), plural(agents, "agent", "agents"), strings.Join(ma, ", ")))
			} else {
				out.line("library", "on demand (pull skills anytime: hearth agents pull <agent> or hearth setup --full)")
			}

			if noDaemon {
				out.line("sync", "off (--no-daemon)")
				markDone(client.SetupStageDaemon, "off (--no-daemon)")
			} else if resuming && state.Done(client.SetupStageDaemon) && client.DaemonPID(home) != 0 {
				out.line("sync", "on, in the background (already running)")
			} else {
				var derr error
				out.quiet(func() { derr = startSetupDaemon() })
				if derr != nil {
					return failStage(client.SetupStageDaemon, derr)
				}
				out.line("sync", "on, in the background")
				markDone(client.SetupStageDaemon, "running")
			}

			var sshAddress string
			sshAlreadyDone := resuming && state.Done(client.SetupStageSSH)
			if sshAlreadyDone {
				if ss := client.SSHServerStatus(home); ss.Running {
					sshAddress = fmt.Sprintf("%s:%d", ss.Address, ss.Port)
					out.line("ssh", sshAddress+" (already configured)")
				} else if !client.SSHOn(home) {
					out.line("ssh", "already completed (skipped on resume)")
				} else {
					sshAlreadyDone = false
				}
			}
			if !sshAlreadyDone {
				// SSH from the user's other devices (Linux machines, on by default).
				out.quiet(func() {
					if _, err := e.PublishDeviceKey(); err != nil {
						fmt.Println("ssh key:", err)
					}
				})
				sshNote := "configured"
				if client.SSHOn(home) {
					var ss client.SSHStatus
					var serr error
					out.quiet(func() {
						if _, err := client.EnsureIdentityRC(e.Home, e.Cfg.Email); err != nil {
							fmt.Println("identity block:", err)
						}
						ss, serr = e.EnsureSSHD()
					})
					if serr != nil {
						out.warn("ssh", fmt.Errorf("%v (hearth ssh status)", serr))
						sshNote = "warning: " + serr.Error()
					} else if ss.Running {
						sshAddress = fmt.Sprintf("%s:%d", ss.Address, ss.Port)
						out.line("ssh", sshAddress)
						sshNote = sshAddress
					}
				}
				// The user's apps on this machine (a Mac) list the other machines.
				if n, path, err := writeSSHConfig(e, false); err == nil && n > 0 {
					out.line("ssh config", fmt.Sprintf("%s in %s (ssh, VS Code, Cursor)", plural(n, "machine", "machines"), path))
				}
				markDone(client.SetupStageSSH, sshNote)
			}

			if resuming && state.Done(client.SetupStageApp) {
				out.line("app", "already completed (skipped on resume)")
			} else {
				// On a Mac the menu bar app comes with the command line: one setup,
				// both installed. A server that has no app to hand out is not an error.
				appNote := "skipped"
				_, statErr := os.Stat(appDir())
				if wantMenuBarApp(runtime.GOOS, noApp, os.Getenv("HEARTH_NO_APP"), statErr == nil) {
					switch _, err := installMenuBar(e); {
					case err == nil:
						out.line("app", "Hearth.app in ~/Applications, the flame in the menu bar")
						appNote = "installed"
					case errors.Is(err, errAppNotServed):
						appNote = "not served"
					default:
						out.warn("app", fmt.Errorf("%v (retry: hearth app install)", err))
						appNote = "warning: " + err.Error()
					}
				}
				markDone(client.SetupStageApp, appNote)
			}

			if resuming && state.Done(client.SetupStageSkills) {
				out.line("skills", "already completed (skipped on resume)")
			} else {
				skillsNote := "installed"
				out.quiet(func() {
					if _, err := installSetupSkillTo(false, false); err != nil {
						out.warn("skills", err)
						skillsNote = "warning: " + err.Error()
					}
				})
				markDone(client.SetupStageSkills, skillsNote)
			}

			workspace := orDefault(client.WorkspaceOf(home), os.Getenv("HEARTH_WORKSPACE"))
			if workspace == "" {
				workspace, _ = os.UserHomeDir()
			}
			readyNote := "ready"
			if len(out.warnings) > 0 {
				readyNote = "finished with warnings"
			}
			syncStateMeta()
			_ = state.MarkReady(home, readyNote)
			printSetupSummary(out, e.Cfg.Email, thisAlias(e), workspace, sshAddress, noDaemon)
			if ws := client.WorkspaceOf(home); ws != "" && len(client.WorkspacePeople(ws)) > 1 {
				out.printLine("This shell", "export HEARTH_USER="+shellWord(e.Cfg.Email)+" HEARTH_HOME="+shellWord(home))
			}
			return nil
		},
	}
	c.Flags().BoolVar(&aigate, "aigate", os.Getenv("HEARTH_AIGATE_PATH") != "", "sign in with Ruliu/EAC (auto-enabled on EAC servers when no --token is given; pass --aigate=false for master password)")
	c.Flags().StringVar(&server, "server", "", "server URL (default: this login's, $HEARTH_SERVER, or the server hearth was installed from)")
	c.Flags().StringVar(&email, "email", "", "account email (default: this machine's local identity, as hearth login)")
	c.Flags().StringVar(&device, "device", "", "device name (default: hostname)")
	c.Flags().StringVar(&caCert, "ca-cert", "", "PEM certificate to trust for a self-signed server")
	c.Flags().BoolVar(&create, "new", false, "create the account first (first machine only; on EAC/Ruliu servers bare setup auto-creates accounts on QR scan; password-only servers in invite mode also need --invite)")
	c.Flags().BoolVar(&switchLogin, "switch", false, "replace an existing login to another account or server")
	c.Flags().StringVar(&invite, "invite", "", "invite code: create the account first (first machine only)")
	c.Flags().StringVar(&installToken, "token", "", "one-time install token from an install command (the Hearth app, hearth machine install-command): log in without the password (works once, 30 minutes) [$HEARTH_INSTALL_TOKEN]")
	c.Flags().BoolVar(&insecure, "insecure", false, "allow plain HTTP to a non-loopback server")
	c.Flags().BoolVar(&noDaemon, "no-daemon", false, "do not start background sync")
	c.Flags().StringVar(&alias, "alias", "", "optional name for this machine (default: auto-generated; rename later with hearth device rename or the Hearth app)")
	c.Flags().BoolVar(&full, "full", false, "sync library, skills, team sources and managed credentials now instead of lightweight on-demand setup")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "non-interactive (kept for compatibility)")
	_ = c.Flags().MarkHidden("yes")
	c.Flags().BoolVar(&noApp, "no-app", false, "on a Mac, do not install the menu bar app [$HEARTH_NO_APP=1]")
	c.Flags().BoolVar(&noImport, "no-import", false, "with --full, do not auto-import this machine's skills and agents into the library")
	c.Flags().BoolVar(&noRegister, "no-register", false, "never create the account; fail when the login does not exist")
	c.Flags().StringVar(&team, "team", "", "join a team with this invite code, or create a team of this name")
	c.Flags().BoolVar(&shared, "shared", false, "mark the workspace as shared by multiple people on one Unix account (disables implicit $HOME fallback)")
	return c
}

// registerOnSetup creates the account after a failed login on an open
// server. The password is typed again first: a typo would otherwise create
// a second, unreachable account instead of reporting a wrong password, and
// an existing account (wrong password) is reported as such.
func registerOnSetup(home, server, email string, pw []byte, device string, aigateOAuth bool) (*client.Config, error) {
	hint := "Already have an account? Press Ctrl-C and copy a passwordless one-time command from Hearth app (+ 复制接入命令) or `hearth machine install-command`, or run setup again (forgotten: hearth recover)."
	if aigateOAuth {
		hint = "Already have an account? Press Ctrl-C and run `hearth setup --aigate` (Ruliu/EAC QR), or copy a passwordless one-time command from Hearth app (+ 复制接入命令) / `hearth machine install-command` (forgotten password: hearth recover)."
	}
	fmt.Printf("  login        wrong master password, or no account %s yet.\n"+
		"               %s\n", email, hint)
	again, err := readPasswordVar("HEARTH_PASSWORD", "  New here? Type the password again to create the account: ", false)
	if err != nil {
		return nil, err
	}
	if string(again) != string(pw) {
		return nil, errors.New("passwords differ; nothing created. Run setup again")
	}
	rk, err := client.Register(home, server, email, pw, "")
	if client.StatusOf(err) == 409 {
		if aigateOAuth {
			return nil, fmt.Errorf("%s already has an account and the master password is wrong; run `hearth setup --aigate` or copy a passwordless one-time command from Hearth app (+ 复制接入命令) / `hearth machine install-command` (forgotten: hearth recover)", email)
		}
		return nil, fmt.Errorf("%s already has an account and the master password is wrong; copy a passwordless one-time command from Hearth app (+ 复制接入命令) / `hearth machine install-command`, or run setup again (forgotten: hearth recover)", email)
	}
	if err != nil {
		return nil, err
	}
	printRecoveryKey(email, rk)
	cfg, err := client.Login(home, server, email, pw, device)
	if client.StatusOf(err) == 403 && client.Registration(home, server) == "approval" {
		return nil, errors.New("the account waits for the server admin's approval; run the same hearth setup again once it is approved")
	}
	return cfg, err
}

// Never guess between two homes, including a duplicate in ~/.hearth from an
// older install. Without an install proof, don't unlock a discovered login
// just because the supplied email matches; let the user select its workspace.
func existingSetupWorkspace(server, email string, defaultLoggedIn, hasToken bool, pick func([]string) (string, bool)) (*client.WorkspaceLogin, error) {
	matches := client.SetupWorkspaces(server, email)
	if len(matches) == 0 {
		return nil, nil
	}
	if defaultLoggedIn {
		matches = append(matches, client.WorkspaceLogin{Home: client.DefaultHome()})
	}
	if len(matches) == 1 && hasToken {
		return &matches[0], nil
	}
	var dirs []string
	for i, m := range matches {
		label := shellQuote(m.Workspace)
		if m.Workspace == "" {
			label = "~/.hearth (current home)"
		}
		dirs = append(dirs, fmt.Sprintf("%d) %s", i+1, label))
	}
	if hasToken && pick != nil {
		answer, ok := pick(dirs)
		n, err := strconv.Atoi(strings.TrimSpace(answer))
		if ok && err == nil && n >= 1 && n <= len(matches) {
			return &matches[n-1], nil
		}
	}
	return nil, fmt.Errorf("existing login for %s: %s. Run setup from the intended workspace (or pass --workspace <dir>); no device was added", email, strings.Join(dirs, ", "))
}

// Validate the local vault before consuming a one-time credential. Use the
// installer's trust settings, not CA or proxy hints supplied by a discovered home.
func verifySetupReuse(trustHome, home string, cfg *client.Config, token string) error {
	if _, err := client.LoadVault(home); err != nil {
		return fmt.Errorf("cannot reuse login in %s: %w; no device was added", home, err)
	}
	if err := client.ReuseInstallToken(trustHome, cfg, token); err != nil {
		if client.StatusOf(err) == 401 || client.IsDeviceRemoved(err) {
			return fmt.Errorf("the login in %s is expired or revoked: %w. The install command was not used; no device was added. Check this workspace before signing in again", home, err)
		}
		return fmt.Errorf("cannot reuse login in %s: %w; no device was added", home, err)
	}
	return nil
}

func sameServer(a, b string) bool { return strings.TrimRight(a, "/") == strings.TrimRight(b, "/") }

// chooseMachineAgents selects the agents this machine renders skills into:
// all enabled agents by default (codex, claude, agy).
func chooseMachineAgents(e *client.Engine) {
	home := e.Home
	if client.HasMachineAgents(home) {
		return
	}
	enabled := client.EnabledAgents(home)
	if err := client.SetMachineAgents(home, enabled); err != nil {
		fmt.Println("      agents:", err)
		return
	}
	fmt.Printf("      agents set up here: %s\n", strings.Join(enabled, ", "))
}

// setupTeam joins (invite code) or creates (name) a team when --team is given,
// and syncs existing team sources without interactive prompts.
func setupTeam(out *setupOut, e *client.Engine, team string) {
	teams, _, err := e.SyncTeamSources()
	if err != nil {
		if team != "" {
			out.warn("team", err)
		} else {
			out.line("team", err.Error())
		}
		return
	}
	if team == "" {
		if len(teams) > 0 {
			var names []string
			for _, t := range teams {
				names = append(names, t.Name+" ("+t.Role+")")
			}
			fmt.Println("      teams: " + strings.Join(names, ", "))
		}
		return
	}
	if strings.HasPrefix(team, "team-") {
		if err := joinTeam(e, team); err != nil {
			out.warn("team", err)
		}
		return
	}
	if err := e.API.CreateTeam(team); err != nil {
		if client.StatusOf(err) == 409 {
			err = fmt.Errorf("team %s already exists. Ask for an invite, then run hearth team join <code>", team)
		} else {
			err = fmt.Errorf("could not create team %s: %w", team, err)
		}
		out.warn("team", err)
		return
	}
	fmt.Printf("      created team %s (owner); invite colleagues: hearth team invite %s; share skills: hearth team share %s <skill> ...\n", team, team, team)
	syncTeams(e)
}

// factsMap is this machine's facts in the shape devices report them.
func factsMap() map[string]any {
	b, _ := json.Marshal(client.Facts())
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

// chooseSetupWorkspace honours an explicit directory or a continued device's
// surviving workspace. For single-user installs (mustMove == false) with a free
// ~/.hearth, state stays in ~/.hearth without prompting; only shared-account
// installs (mustMove == true) prompt for a dedicated workspace directory and
// mark it shared in workspace.json.
func chooseSetupWorkspace(out *setupOut, home string, cfg *client.Config, prev *takenOver, mustMove bool) (string, error) {
	if client.WorkspaceOf(home) != "" || (!mustMove && os.Getenv("HEARTH_WORKSPACE") != "" && os.Getenv("HEARTH_WORKSPACE_FROM_PROFILE") == "") {
		return home, nil
	}
	h, _ := os.UserHomeDir()
	replacedID := ""
	if prev != nil {
		replacedID = prev.old.ID
		if ws := client.WorkspaceOfDevice(prev.old); ws != "" && client.WorkspaceUsable(ws) && (!mustMove || filepath.Clean(ws) != filepath.Clean(h)) {
			// When ~/.hearth is free, only move into the continued device's
			// workspace if its .hearth directory actually survived on disk
			// (e.g., a persistent volume across a container rebuild).
			if mustMove || hasExistingDir(filepath.Join(ws, ".hearth")) {
				nh, err := moveSetupHome(out, home, h, ws, replacedID)
				if err == nil && mustMove && client.WorkspaceOf(nh) != "" {
					_ = client.SetWorkspaceShared(nh, true)
				}
				return nh, err
			}
		}
	}
	if !mustMove {
		return home, nil
	}
	if !isTTY() {
		return "", errors.New("~/.hearth holds another login: run setup again with --workspace <your directory>")
	}
	def := filepath.Join(h, setupUserName(cfg.Email))
	if e, err := client.NewEngine(home); err == nil {
		if ds, err := e.API.Devices(); err == nil {
			sug := client.SuggestWorkspace(ds, cfg.DeviceID, client.Facts(), client.WorkspaceUsable)
			if sug.Path != "" && filepath.Clean(sug.Path) != filepath.Clean(h) {
				def = sug.Path
			}
		}
	}
	for {
		ans, ok := askLine(fmt.Sprintf("\nWorkspace [%s]: ", def))
		if !ok {
			return "", errors.New("no directory chosen: run setup again (or pass --workspace <your directory>)")
		}
		choice := def
		if ans != "" {
			choice = client.ExpandUserDir(ans)
		}
		if filepath.Clean(choice) == filepath.Clean(h) {
			fmt.Fprintln(os.Stderr, "Choose your own directory. ~/.hearth already holds another login.")
			continue
		}
		nh, err := moveSetupHome(out, home, h, choice, replacedID)
		if err == nil && client.WorkspaceOf(nh) != "" {
			_ = client.SetWorkspaceShared(nh, true)
		}
		return nh, err
	}
}

func hasExistingDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// setupUserName is the directory name proposed for a person's own
// workspace on a shared account: the local part of their email.
func setupUserName(email string) string {
	name, _, _ := strings.Cut(email, "@")
	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, name)
	if name == "" || name == "." || name == ".." {
		return "hearth-workspace"
	}
	return name
}

// moveSetupHome moves the new login from home (~/.hearth) into workspace
// choice; a home the continued device (replacedID) left there is kept.
func moveSetupHome(out *setupOut, home, h, choice, replacedID string) (string, error) {
	if filepath.Clean(choice) == filepath.Clean(h) {
		out.line("workspace", "your home (state in ~/.hearth)")
		return home, nil
	}
	nh, kept, err := client.MoveHomeOver(home, choice, replacedID)
	if err != nil {
		// Do not launch a second daemon in ~/.hearth after failing to use
		// the selected workspace (for example a surviving, unindexed login).
		return "", fmt.Errorf("could not use workspace %s: %w; setup stopped before starting background sync. Check the existing workspace with hearth --workspace %s status", choice, err, shellQuote(choice))
	}
	os.Setenv("HEARTH_HOME", nh)
	os.Setenv("HEARTH_WORKSPACE", choice)
	os.Unsetenv("HEARTH_WORKSPACE_FROM_PROFILE")
	msg := choice
	if kept {
		msg += "\nthe old machine's Hearth home is still there (" + nh + "): kept, with its agent homes and state"
	} else if dev, other := client.OtherHostHome(choice); other {
		msg += fmt.Sprintf("\nshared disk (%s logged in there): this machine's state is in %s", shortHost(orDefault(dev, "another machine")), nh)
	}
	out.line("workspace", msg)
	return nh, nil
}

// takenOver is the offline machine this one continues, and the name this
// one got from it ("" = the generated one).
type takenOver struct {
	old   api.Device
	alias string
}

// nameNewMachine names a machine that just logged in, before its
// workspace is chosen. Continuing an offline machine reuses its workspace
// and Hearth home when they survived. The old entry leaves the list.
// This machine before its disk was reset (same
// host name, offline) is continued without asking; otherwise the name is
// --alias, or asked in a terminal with the generated name as default.
func nameNewMachine(out *setupOut, home, alias string) (*takenOver, error) {
	e, err := client.NewEngine(home)
	if err != nil {
		return nil, err
	}
	if alias == "" {
		if ds, err := e.API.Devices(); err == nil {
			if prev, ok := client.PreviousSelf(ds, e.Cfg.DeviceID, e.Cfg.DeviceName); ok {
				a, err := e.TakeOver(prev)
				if err == nil {
					t := &takenOver{old: prev, alias: a}
					out.line("name", continuedLine(e, t))
					return t, nil
				}
				out.warn("name", err)
			}
		}
	}
	return chooseSetupAlias(out, e, alias)
}

// continuedLine: "rtx4090-07 (host), continues the machine last seen ...".
func continuedLine(e *client.Engine, t *takenOver) string {
	name := client.LabelOf(orDefault(t.alias, client.MachineAlias(e.Cfg.DeviceName, factsMap())), e.Cfg.DeviceName)
	what := "the machine of that name"
	if strings.EqualFold(t.old.Name, e.Cfg.DeviceName) {
		what = "this machine as it was"
	}
	return fmt.Sprintf("%s, continues %s (last seen %s)", name, what, agoUnix(t.old.LastSeen))
}

// chooseSetupAlias names this machine automatically without prompting:
// explicit --alias takes precedence; otherwise the first unused generated
// default name is assigned and can be renamed anytime via CLI or Hearth.app.
func chooseSetupAlias(out *setupOut, e *client.Engine, alias string) (*takenOver, error) {
	var old *api.Device
	var err error
	if alias != "" {
		old, err = e.NameMachine(e.Cfg.DeviceID, alias)
	} else {
		alias, err = assignDefaultSetupAlias(e, client.MachineAlias(e.Cfg.DeviceName, factsMap()))
	}
	if err != nil {
		return nil, fmt.Errorf("could not name this machine: %w; finish setup with hearth setup --alias <unused-name>", err)
	}
	if old != nil {
		t := &takenOver{old: *old, alias: alias}
		out.line("name", continuedLine(e, t))
		return t, nil
	}
	out.line("name", client.LabelOf(alias, e.Cfg.DeviceName)+" (rename: hearth device rename or Hearth.app)")
	return nil, nil
}

// A suggested SSH name is for a new machine; only a name the user types
// should continue an unrelated offline machine. Try readable numeric suffixes
// on a collision and leave room for them within the server's 63-byte limit.
func setupAliasDefault(base string, ds []api.Device, self string, rejected map[string]bool) string {
	used := map[string]bool{}
	for _, d := range ds {
		if d.ID == self || (d.Status != "" && d.Status != "active") {
			continue
		}
		used[strings.ToLower(client.NameOf(d))] = true
		if d.Alias == "" {
			used[strings.ToLower(d.Name)] = true
		}
	}
	base = strings.Trim(base, "-") // MachineAlias generates ASCII letters, digits and '-'
	for n := 1; ; n++ {
		suffix := ""
		if n > 1 {
			suffix = fmt.Sprintf("-%d", n)
		}
		a := base[:min(len(base), 63-len(suffix))] + suffix
		if !used[a] && !rejected[a] {
			return a
		}
	}
}

// assignDefaultSetupAlias reserves the first unused generated name for this
// machine without prompting. Retries with numeric suffixes on 409 conflicts.
func assignDefaultSetupAlias(e *client.Engine, base string) (string, error) {
	rejected := map[string]bool{}
	for attempt := 0; attempt < 16; attempt++ {
		ds, err := e.API.Devices()
		if err != nil {
			return "", err
		}
		alias := setupAliasDefault(base, ds, e.Cfg.DeviceID, rejected)
		err = e.API.SetUnusedDeviceAlias(e.Cfg.DeviceID, alias)
		var he *client.HTTPError
		if errors.As(err, &he) && he.Status == 400 && he.Body.Error == "invalid JSON body" {
			// Servers before only_if_unused reject the field. The original
			// generated name also works without any server-side write there.
			if alias == base {
				return alias, nil
			}
			return "", errors.New("server cannot reserve the default name; update the server or pass an unused --alias explicitly")
		}
		if client.StatusOf(err) == 409 {
			rejected[strings.ToLower(alias)] = true
			continue
		}
		return alias, err
	}
	return "", errors.New("could not reserve a free default machine name; pass --alias explicitly")
}

// thisAlias is this machine's name: the one the user gave, else generated.
func thisAlias(e *client.Engine) string {
	if e.API != nil {
		if ds, err := e.API.Devices(); err == nil {
			for _, d := range ds {
				if d.ID == e.Cfg.DeviceID && d.Alias != "" {
					return d.Alias
				}
			}
		}
	}
	return client.MachineAlias(e.Cfg.DeviceName, factsMap())
}

// rememberServerURL persists the server URL in <home>/server-url so a later
// zero-argument `hearth login` after `hearth logout` can still locate the server.
func rememberServerURL(home, server string) {
	s := strings.TrimSpace(server)
	if home == "" || s == "" {
		return
	}
	_ = os.MkdirAll(home, 0o700)
	_ = os.WriteFile(filepath.Join(home, "server-url"), []byte(s+"\n"), 0o600)
}

// setupStateResumable reports whether prev is a valid incomplete setup receipt
// for the active home and login state (same device when logged in, or pre-login
// failure when not yet logged in).
func setupStateResumable(prev *client.SetupState, cfg *client.Config, cfgErr error, server, email string, switchLogin bool) bool {
	if prev == nil || !prev.Incomplete() || switchLogin || !prev.Matches(server, email) {
		return false
	}
	if cfgErr == nil && cfg != nil {
		return prev.DeviceID == "" || prev.DeviceID == cfg.DeviceID
	}
	return errors.Is(cfgErr, client.ErrNotLoggedIn) && !prev.Done(client.SetupStageLogin) && prev.DeviceID == ""
}

// isSharedWorkspaceHome reports whether home belongs to a multi-user shared
// workspace where resuming needs --email to select this person's home.
func isSharedWorkspaceHome(ws, home string) bool {
	if ws == "" || home == "" {
		return false
	}
	usersDir := filepath.Clean(filepath.Join(ws, ".hearth", "users"))
	cleanHome := filepath.Clean(home)
	if strings.HasPrefix(cleanHome, usersDir+string(filepath.Separator)) {
		return true
	}
	return len(client.WorkspacePeople(ws)) > 1
}

// setupResumeCommand returns the exact command to resume an incomplete setup.
// When email is non-empty (such as in a multi-user shared workspace), --email
// is included so the command targets that user's home.
func setupResumeCommand(ws, server, email string) string {
	cmd := "hearth setup"
	if s := strings.TrimRight(strings.TrimSpace(server), "/"); s != "" {
		cmd += " --server " + shellWord(s)
	}
	if e := strings.TrimSpace(email); e != "" {
		cmd += " --email " + shellWord(e)
	}
	if ws != "" {
		return "cd " + shellWord(ws) + " && " + cmd
	}
	return cmd
}

func setupResumeCommandForHome(home, ws, server, email string) string {
	targetEmail := ""
	if isSharedWorkspaceHome(ws, home) {
		targetEmail = email
	}
	return setupResumeCommand(ws, server, targetEmail)
}

// startSetupDaemon starts the background sync daemon during setup (overridden in unit tests).
var startSetupDaemon = startDaemon

// startDaemonForHome starts the background sync daemon for home without writing
// to stdout (overridden in unit tests).
var startDaemonForHome = func(home string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	_, err = client.StartDaemon(home, exe)
	if errors.Is(err, client.ErrDaemonRunning) {
		return nil
	}
	return err
}

// recoverAfterLogin best-effort restores machine connectivity right after a
// fresh login: publishes this device's SSH key, starts the background daemon,
// ensures local sshd (when enabled), and refreshes ~/.ssh/config. All warnings
// go to warn (stderr) and never block login success or pollute stdout.
func recoverAfterLogin(home string, warn io.Writer) {
	if warn == nil {
		warn = io.Discard
	}
	e, err := client.NewEngine(home)
	if err != nil {
		fmt.Fprintf(warn, "warning: post-login engine init: %v\n", err)
		return
	}
	if _, err := e.PublishDeviceKey(); err != nil {
		fmt.Fprintf(warn, "warning: post-login ssh key publish: %v\n", err)
	}
	if err := startDaemonForHome(home); err != nil {
		fmt.Fprintf(warn, "warning: post-login daemon start: %v\n", err)
	}
	if client.SSHOn(home) {
		if _, err := client.EnsureIdentityRC(e.Home, e.Cfg.Email); err != nil {
			fmt.Fprintf(warn, "warning: post-login identity block: %v\n", err)
		}
		if _, err := e.EnsureSSHD(); err != nil {
			fmt.Fprintf(warn, "warning: post-login sshd: %v\n", err)
		}
	}
	if _, _, err := writeSSHConfig(e, false); err != nil {
		fmt.Fprintf(warn, "warning: post-login ssh config: %v\n", err)
	}
}
