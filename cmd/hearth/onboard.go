package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hearth-project/hearth-cli/internal/api"
	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/internal/paths"
	"github.com/hearth-project/hearth-cli/skills"
)

// The onboard commands let an agent (the hearth skill) drive the
// setup of a machine: one JSON status with the recommended next steps, and
// the installation of the skill itself.

type agentState struct {
	Installed     bool   `json:"installed"`
	Enabled       bool   `json:"enabled"`
	MCPRegistered bool   `json:"mcp_registered"`
	SkillPath     string `json:"skill_path,omitempty"` // the hearth skill installed here
}

type nextStep struct {
	ID           string `json:"id"`
	Why          string `json:"why"`
	Command      string `json:"command,omitempty"`
	UserTerminal bool   `json:"user_terminal,omitempty"` // needs the master password: the user runs it
	AskUser      string `json:"ask_user,omitempty"`      // what to ask the user first
}

type setupProgress struct {
	Incomplete         bool   `json:"incomplete"`
	LastCompletedStage string `json:"last_completed_stage,omitempty"`
	FailedStage        string `json:"failed_stage,omitempty"`
	ResumeStage        string `json:"resume_stage,omitempty"`
	LastError          string `json:"last_error,omitempty"`
	ResumeCommand      string `json:"resume_command,omitempty"`
	UpdatedAt          int64  `json:"updated_at,omitempty"`
}

type onboardStatus struct {
	Version         string                `json:"version"`
	Binary          string                `json:"binary"`
	Home            string                `json:"home"`
	Workspace       string                `json:"workspace,omitempty"`
	WorkspaceSource string                `json:"workspace_source"` // init, profile, env, none
	SharedHome      bool                  `json:"shared_home_hint,omitempty"`
	LoggedIn        bool                  `json:"logged_in"`
	Server          string                `json:"server,omitempty"`
	ServerReachable *bool                 `json:"server_reachable,omitempty"`
	Registration    string                `json:"registration,omitempty"` // invite, open, closed: how new accounts sign up
	Email           string                `json:"email,omitempty"`
	HomeLogin       string                `json:"home_login,omitempty"`       // ~/.hearth's account while this workspace has no login
	WorkspaceLogins []string              `json:"workspace_logins,omitempty"` // verified workspace logins found on this host when ~/.hearth is unlogged
	IdentityChoices []string              `json:"identity_choices,omitempty"` // accounts known here when none is certain
	Device          string                `json:"device,omitempty"`
	Machine         string                `json:"machine"`
	Profiles        []string              `json:"profiles"`
	Agents          map[string]agentState `json:"agents"`
	DaemonRunning   bool                  `json:"daemon_running"`
	Teams           []api.Team            `json:"teams,omitempty"` // teams the user is in or can read
	Setup           *setupProgress        `json:"setup,omitempty"`
	Next            []nextStep            `json:"next"`
}

// skillTargets are the skill directories of the agents on this machine:
// every agent with a skills directory in the library targets whose home
// exists (or whose CLI is installed).
func skillTargets() map[string]string {
	return skillTargetsWithCLI(client.LookAgentCLI)
}

func skillTargetsWithCLI(lookAgentCLI func(string) (string, error)) map[string]string {
	out := map[string]string{}
	for _, t := range library.DefaultTargets() {
		if _, err := os.Stat(t.Root); err != nil {
			if _, err := lookAgentCLI(t.Name); err != nil {
				continue // agent not on this machine
			}
		}
		out[t.Name] = filepath.Join(t.Root, "skills")
	}
	return out
}

func mcpRegistered(agent string) bool {
	if agent == "agy" {
		b, err := os.ReadFile(filepath.Join(library.AGYRoot(), "mcp_config.json"))
		if err != nil {
			return false
		}
		var doc struct {
			MCPServers map[string]any `json:"mcpServers"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			return false
		}
		_, ok := doc.MCPServers["hearth"]
		return ok
	}
	bin, err := client.LookAgentCLI(agent)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, bin, "mcp", "get", "hearth").Run() == nil
}

func collectOnboard() (st onboardStatus) {
	home := client.Home()
	defer func() { attachSetupProgress(&st, home) }()
	exe, _ := os.Executable()
	st = onboardStatus{Version: version, Binary: exe, Home: home, Agents: map[string]agentState{}, Next: []nextStep{}}
	switch {
	case client.WorkspaceOf(home) != "":
		st.Workspace, st.WorkspaceSource = client.WorkspaceOf(home), "init"
	case os.Getenv("HEARTH_WORKSPACE_FROM_PROFILE") != "":
		st.Workspace, st.WorkspaceSource = paths.Workspace(), "profile"
	case paths.Workspace() != "":
		st.Workspace, st.WorkspaceSource = paths.Workspace(), "env"
	default:
		st.WorkspaceSource = "none"
	}
	hasOtherUserLogin := func(h string) bool {
		emails := map[string]bool{}
		if defCfg, err := client.LoadConfig(client.DefaultHome()); err == nil && strings.TrimSpace(defCfg.Email) != "" {
			emails[strings.ToLower(strings.TrimSpace(defCfg.Email))] = true
		}
		for _, l := range client.LocalWorkspaceLogins() {
			if l.Config != nil && strings.TrimSpace(l.Config.Email) != "" {
				emails[strings.ToLower(strings.TrimSpace(l.Config.Email))] = true
			}
		}
		if len(emails) > 1 {
			return true
		}
		if id, ok := client.DetectLocalIdentity(h); ok && strings.TrimSpace(id.Email) != "" {
			me := strings.ToLower(strings.TrimSpace(id.Email))
			for e := range emails {
				if e != me {
					return true
				}
			}
		}
		return false
	}
	if client.IsSharedWorkspace(home) || len(client.IdentityChoices(home)) > 1 || hasOtherUserLogin(home) {
		st.SharedHome = true
	} else if h, _ := os.UserHomeDir(); h == "/root" && st.Workspace == "" && !detectInContainer() {
		st.SharedHome = true // bare-metal GPU machines often share root between people
	}
	m, _ := client.Machine(home)
	st.Machine, st.Profiles = m.Facts.Summary(), m.Names()
	if st.Profiles == nil {
		st.Profiles = []string{}
	}
	enabled := map[string]bool{}
	for _, a := range client.EnabledAgents(home) {
		enabled[a] = true
	}
	targets := skillTargets()
	for _, a := range client.SupportedAgents {
		s := agentState{Enabled: enabled[a]}
		if client.AgentInstalledHere(a) {
			s.Installed = true
			if a != "comate" {
				s.MCPRegistered = mcpRegistered(a)
			}
		}
		if dir, ok := targets[a]; ok {
			if p := filepath.Join(dir, "hearth", "SKILL.md"); fileExists(p) {
				s.SkillPath = p
			}
		}
		st.Agents[a] = s
	}
	st.DaemonRunning = client.DaemonPID(home) != 0

	add := func(n nextStep) { st.Next = append(st.Next, n) }
	if st.WorkspaceSource == "none" && st.SharedHome {
		add(nextStep{ID: "workspace", Why: "this account's home may be shared by several people; keep this person's state in their own directory",
			AskUser: "Where do you keep your work on this machine?", Command: "mkdir -p <dir> && hearth init <dir> && cd <dir>"})
	}
	cfg, err := client.LoadConfig(home)
	if err != nil {
		if filepath.Clean(home) == filepath.Clean(client.DefaultHome()) {
			if wsLogins := client.LocalWorkspaceLogins(); len(wsLogins) > 0 {
				st.Next = []nextStep{}
				for _, l := range wsLogins {
					st.WorkspaceLogins = append(st.WorkspaceLogins, fmt.Sprintf("%s (%s)", l.Workspace, l.Config.Email))
				}
				if len(wsLogins) == 1 {
					l := wsLogins[0]
					add(nextStep{
						ID:      "workspace-login",
						Why:     fmt.Sprintf("checked %s (HEARTH_HOME is unset and current directory is outside %s), where %s is already logged in", home, l.Workspace, l.Config.Email),
						Command: fmt.Sprintf("cd %s && hearth status   # or: hearth --workspace %s status", l.Workspace, l.Workspace),
					})
				} else {
					add(nextStep{
						ID:      "workspace-login",
						Why:     fmt.Sprintf("checked %s (HEARTH_HOME is unset and current directory is outside any workspace), but this host already has workspace logins: %s", home, strings.Join(st.WorkspaceLogins, ", ")),
						Command: "hearth --workspace <dir> status   # or cd into your workspace / set HEARTH_HOME",
					})
				}
				return st
			}
		}
		if n, ok := moveLoginStep(home, st.Workspace); ok {
			st.HomeLogin = n.login
			add(n.step)
			if n.mine {
				// Logging in again here would make a second device on this
				// machine whose sync competes with the first one.
				return st
			}
		}
		server := client.DefaultServer(home)
		if server == "" {
			server = "<url>"
		} else {
			st.Server, st.Registration = server, client.Registration(home, server)
			if ok, err := probeServer(home, server); !ok {
				if n, isCert := certStep(server, err); isCert {
					add(n)
				}
			}
		}
		cmd := wsPrefix(st.Workspace) + "hearth setup"
		ask := ""
		if server == "<url>" {
			cmd += " --server <url>"
			ask = "the server URL (from the install command)"
		}
		if id, ok := client.DetectIdentity(home); ok && id.Email != "" {
			st.Email = id.Email // the account setup will use
		} else {
			cmd += " --email <email>"
			what := " and the account email"
			if cs := client.IdentityChoices(home); len(cs) > 0 {
				// Several people known here: let the user pick one.
				for _, c := range cs {
					st.IdentityChoices = append(st.IdentityChoices, choiceName(c))
				}
				what += " (people known on this machine: " + choiceList(cs) + "; or another)"
			}
			ask = strings.TrimPrefix(ask+what, " and ")
		}
		switch st.Registration {
		case "invite":
			cmd += "   # new account: add --invite <code>"
			ask = strings.TrimPrefix(ask+" and, for a new account, the invite code from the admin", " and ")
		case "closed":
			cmd += "   # this server does not accept new accounts"
		}
		add(nextStep{ID: "login", UserTerminal: true,
			Why:     "log in and sync skills, SSH keys and machine configuration (a new account is created if the server allows it); the master password must be typed by the user",
			AskUser: ask,
			Command: cmd})
		return st
	}
	st.LoggedIn, st.Server, st.Email, st.Device = true, cfg.Server, cfg.Email, cfg.DeviceName
	reach, perr := probeServer(home, cfg.Server)
	st.ServerReachable = &reach
	if n, isCert := certStep(cfg.Server, perr); isCert {
		add(n)
		return st
	}
	e, err := engine()
	if err != nil {
		add(nextStep{ID: "login", UserTerminal: true, Why: "local login state is incomplete: " + err.Error(),
			Command: wsPrefix(st.Workspace) + "hearth setup --server " + cfg.Server + " --email " + cfg.Email})
		return st
	}
	if reach {
		if teams, err := e.API.Teams(); err == nil {
			st.Teams = teams
		}
		if _, err := e.API.Devices(); client.StatusOf(err) == 401 {
			add(nextStep{ID: "login", UserTerminal: true, Why: "the login expired or this device was revoked",
				Command: wsPrefix(st.Workspace) + "hearth setup --server " + cfg.Server + " --email " + cfg.Email})
			return st
		}
	}
	for _, a := range []string{"codex", "ducx", "claude", "agy"} {
		if s := st.Agents[a]; s.Installed && s.Enabled && !s.MCPRegistered {
			add(nextStep{ID: "mcp", Why: "let Codex, DuCX, Claude Code (ducc) and AGY search skills and control remote machines via MCP", Command: "hearth lib mcp-install"})
			break
		}
	}
	for _, a := range []string{"codex", "ducx", "claude", "agy"} {
		if s := st.Agents[a]; s.Installed && s.Enabled && s.SkillPath == "" {
			add(nextStep{ID: "skill", Why: "install the hearth skill so the user can just ask their agent", Command: "hearth onboard install-skill"})
			break
		}
	}
	if !st.DaemonRunning {
		add(nextStep{ID: "daemon", Why: "background sync is not running", Command: "hearth daemon start"})
	}
	if ss := client.SSHServerStatus(home); ss.On && !ss.Running {
		why := "inbound SSH is enabled on this machine but sshd is not running"
		if ss.Err != "" {
			why += ": " + ss.Err
		}
		add(nextStep{ID: "ssh", Why: why, Command: "hearth ssh status"})
	}
	// Machines this one can SSH to but that the user's apps do not list.
	if missing := sshConfigMissing(e); len(missing) > 0 {
		add(nextStep{ID: "ssh-config", Why: fmt.Sprintf("%d of your machines are not in ~/.ssh/config for ssh / VS Code / Cursor (%s)", len(missing), joinMax(missing, 3)),
			Command: "hearth ssh config"})
	}
	return st
}

func wsPrefix(ws string) string {
	if ws == "" {
		return ""
	}
	return "cd " + ws + " && "
}

func attachSetupProgress(st *onboardStatus, home string) {
	ss := client.LoadSetupState(home)
	if ss == nil || !ss.Incomplete() {
		return
	}
	if st.LoggedIn {
		if !ss.Matches(st.Server, st.Email) {
			return
		}
		cfg, err := client.LoadConfig(home)
		if err != nil || cfg == nil {
			return
		}
		if ss.DeviceID != "" && ss.DeviceID != cfg.DeviceID {
			return
		}
	} else if ss.DeviceID != "" || ss.Done(client.SetupStageLogin) {
		return
	}
	srv := orDefault(st.Server, orDefault(ss.Server, client.DefaultServer(home)))
	ws := orDefault(st.Workspace, ss.Workspace)
	resumeCmd := setupResumeCommandForHome(home, ws, srv, orDefault(st.Email, ss.Email))
	st.Setup = &setupProgress{
		Incomplete:         true,
		LastCompletedStage: ss.LastCompletedStage(),
		FailedStage:        ss.FailedStage,
		ResumeStage:        ss.ResumeStage(),
		LastError:          ss.LastError,
		ResumeCommand:      resumeCmd,
		UpdatedAt:          ss.UpdatedAt,
	}
	if !st.LoggedIn {
		return
	}
	for _, n := range st.Next {
		if n.ID == "login" || n.ID == "ca" {
			return
		}
	}
	why := "previous hearth setup did not finish"
	if st.Setup.FailedStage != "" {
		why = fmt.Sprintf("previous hearth setup failed at stage %s", st.Setup.FailedStage)
		if st.Setup.LastCompletedStage != "" {
			why += fmt.Sprintf(" (last completed: %s)", st.Setup.LastCompletedStage)
		}
	} else if st.Setup.LastCompletedStage != "" {
		why = fmt.Sprintf("previous hearth setup stopped after stage %s", st.Setup.LastCompletedStage)
	}
	st.Next = append([]nextStep{{
		ID:      "setup-resume",
		Why:     why,
		Command: resumeCmd,
	}}, st.Next...)
}

func formatSetupProgressLine(p *setupProgress) string {
	if p == nil || !p.Incomplete {
		return ""
	}
	var details []string
	if p.FailedStage != "" {
		details = append(details, "failed at "+p.FailedStage)
	} else if p.ResumeStage != "" {
		details = append(details, "next stage: "+p.ResumeStage)
	}
	if p.LastCompletedStage != "" {
		details = append(details, "last completed: "+p.LastCompletedStage)
	}
	line := "incomplete"
	if len(details) > 0 {
		line += " (" + strings.Join(details, ", ") + ")"
	}
	if p.ResumeCommand != "" {
		line += "; resume: " + p.ResumeCommand
	}
	return line
}

type moveLogin struct {
	step  nextStep
	login string // ~/.hearth's account
	mine  bool   // that account is this workspace's local identity
}

// moveLoginStep handles a workspace made after logging in without one: the
// login is in ~/.hearth, so commands inside the workspace see none. When
// ~/.hearth's account is the identity this workspace detects, the login
// should be moved here rather than made again; otherwise (a shared Unix
// account) it may be another person's, so the user is asked.
func moveLoginStep(home, ws string) (moveLogin, bool) {
	cfg, ok := client.MovableLogin(home)
	if !ok || ws == "" {
		return moveLogin{}, false
	}
	user, _, _ := strings.Cut(cfg.Email, "@")
	id, found := client.DetectLocalIdentity(home)
	if found && !strings.EqualFold(id.Username, user) {
		return moveLogin{}, false // another person's login: log in here as this one
	}
	cmd := "hearth init --move-login " + ws
	if found {
		return moveLogin{login: cfg.Email, mine: true, step: nextStep{ID: "move-login",
			Why: "this workspace has no login yet, but ~/.hearth is logged in as " + cfg.Email + " (this workspace's identity, " + id.Source +
				"): move that login here instead of logging in again (no password; restart background sync afterwards)",
			AskUser: "move the hearth login of ~/.hearth (" + cfg.Email + ") into " + ws + "?",
			Command: cmd + " && cd " + ws + " && hearth daemon start"}}, true
	}
	return moveLogin{login: cfg.Email, step: nextStep{ID: "move-login",
		Why: "this workspace has no login yet; ~/.hearth is logged in as " + cfg.Email +
			", and nothing here says whose workspace this is (it may be another person on this shared account): move it here only if it is this user's, else log in below",
		AskUser: "is " + cfg.Email + " your hearth account?",
		Command: cmd + " && cd " + ws + " && hearth daemon start"}}, true
}

func serverReachable(home, server string) bool { ok, _ := probeServer(home, server); return ok }

// probeServer checks /healthz; the error explains a failure (e.g. an
// untrusted self-signed certificate).
func probeServer(home, server string) (bool, error) {
	hc, err := client.HTTPClient(home)
	if err != nil {
		return false, err
	}
	hc.Timeout = 5 * time.Second
	resp, err := hc.Get(strings.TrimRight(server, "/") + "/healthz")
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

// certStep explains how to trust a self-signed server when TLS fails.
func certStep(server string, err error) (nextStep, bool) {
	if err == nil || !strings.Contains(err.Error(), "x509") {
		return nextStep{}, false
	}
	return nextStep{ID: "ca", Why: "this machine does not trust the server's certificate (" + err.Error() + ")",
		AskUser: "the install command from the server admin (it pins the server key)",
		Command: "setup=$(curl -fsSL --connect-timeout 10 -m 60 -k --pinnedpubkey '<pin>' " + strings.TrimRight(server, "/") + "/install.sh) && sh -c \"${setup:?empty Hearth installer}\" sh --install-only   # stores the CA; or: hearth login --ca-cert <file>"}, true
}

func onboardCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{Use: "onboard", Short: "Machine setup status and next steps (used by the hearth agent skill)"}
	status := &cobra.Command{Use: "status", Short: "What is set up on this machine and what to do next",
		RunE: func(cmd *cobra.Command, _ []string) error {
			st := collectOnboard()
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetEscapeHTML(false)
				enc.SetIndent("", "  ")
				return enc.Encode(st)
			}
			writeOnboardStatusText(out, st)
			return nil
		}}
	status.Flags().BoolVar(&asJSON, "json", false, "JSON for agents")
	install := &cobra.Command{Use: "install-skill", Short: "Install the hearth skill into every agent on this machine (--print shows it)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if p, _ := cmd.Flags().GetBool("print"); p {
				fmt.Print(skills.Hearth)
				return nil
			}
			if quiet, _ := cmd.Flags().GetBool("quiet"); quiet {
				_, err := installSetupSkillTo(false, false)
				return err
			}
			return installSetupSkill(true)
		}}
	install.Flags().Bool("print", false, "print the skill instead of installing it")
	install.Flags().Bool("quiet", false, "print nothing (setup tells the user about the skill)")
	c.AddCommand(status, install)
	return c
}

func writeOnboardStatusText(out io.Writer, st onboardStatus) {
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	fmt.Fprintf(out, "hearth %s (%s)\n", st.Version, st.Binary)
	ws := st.Workspace
	if ws == "" {
		ws = "(none)"
	}
	fmt.Fprintf(out, "workspace: %s [%s]\nmachine:   %s; profiles %v\n", ws, st.WorkspaceSource, st.Machine, st.Profiles)
	if st.LoggedIn {
		fmt.Fprintf(out, "account:   %s on %s (device %s), server reachable: %s\n", st.Email, st.Server, st.Device, yes(st.ServerReachable != nil && *st.ServerReachable))
	} else {
		fmt.Fprintln(out, "account:   not logged in")
	}
	for _, a := range []string{"codex", "ducx", "claude", "agy"} {
		s := st.Agents[a]
		fmt.Fprintf(out, "%-10s installed %s, enabled %s, mcp %s, setup skill %s\n", a+":", yes(s.Installed), yes(s.Enabled), yes(s.MCPRegistered), yes(s.SkillPath != ""))
	}
	fmt.Fprintf(out, "sync:      daemon %s\n", yes(st.DaemonRunning))
	if line := formatSetupProgressLine(st.Setup); line != "" {
		fmt.Fprintf(out, "setup:     %s\n", line)
	}
	if len(st.Next) == 0 {
		fmt.Fprintln(out, "\nall set")
	}
	for i, n := range st.Next {
		who := ""
		if n.UserTerminal {
			who = " (run it yourself in a terminal: it asks for your master password)"
		}
		fmt.Fprintf(out, "\n%d. %s%s\n   %s\n", i+1, n.Why, who, n.Command)
	}
}

const skillMarker = skills.Marker

// installSetupSkill installs every bundled skill into every agent found on
// this machine and tells the user how to use them. Disable with
// HEARTH_NO_SKILLS=1.
func installSetupSkill(verbose bool) error {
	_, err := installSetupSkillTo(verbose, true)
	return err
}

// installSetupSkillTo installs the hearth skill; with hint it prints where
// and how to use it. Returns the agents that have it.
func installSetupSkillTo(verbose, hint bool) ([]string, error) {
	return installSetupSkillToTargets(verbose, hint, skillTargets())
}

func installSetupSkillToTargets(verbose, hint bool, targets map[string]string) ([]string, error) {
	if os.Getenv("HEARTH_NO_SKILLS") == "1" {
		return nil, nil
	}
	var agents []string
	for a := range targets {
		agents = append(agents, a)
	}
	sort.Strings(agents)
	installed := map[string]bool{}
	for _, agent := range agents {
		for _, sk := range skills.All() {
			p := filepath.Join(targets[agent], sk.Name, "SKILL.md")
			content := sk.Content + "\n" + skillMarker + "\n"
			if fi, err := os.Lstat(filepath.Dir(p)); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				fmt.Printf("%-6s %s is a symlink managed elsewhere; left alone\n", agent, filepath.Dir(p))
				continue
			}
			if cur, err := os.ReadFile(p); err == nil {
				if string(cur) == content {
					installed[agent] = true
					continue
				}
				// Copies from before the marker existed are recognised by
				// their heading.
				if !strings.Contains(string(cur), skillMarker) {
					fmt.Printf("%-6s %s exists and was not installed by hearth; left alone\n", agent, p)
					continue
				}
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return nil, err
			}
			if err := writeFileAtomicCLI(p, []byte(content)); err != nil {
				return nil, err
			}
			installed[agent] = true
			if verbose {
				fmt.Printf("%-6s %s\n", agent, p)
			}
		}
	}
	// Bundled skills that ended up in the user's library (an earlier
	// `hearth learn` imported them) would be rendered as stale copies.
	if home := client.Home(); home != "" {
		dir := library.Library{Root: client.LibraryDir(home)}.SkillsDir()
		entries, _ := os.ReadDir(dir)
		for _, en := range entries {
			if en.Type()&os.ModeSymlink != 0 || !en.IsDir() {
				continue
			}
			if md, err := os.ReadFile(filepath.Join(dir, en.Name(), "SKILL.md")); err == nil && skills.Bundled(md) {
				if err := os.RemoveAll(filepath.Join(dir, en.Name())); err == nil {
					fmt.Printf("removed bundled skill %s from your library (it ships with hearth)\n", en.Name())
				}
			}
		}
	}
	// Skills earlier versions installed (now merged into "hearth").
	for _, agent := range agents {
		for _, name := range skills.Retired {
			dir := filepath.Join(targets[agent], name)
			// A symlinked skill points at a copy the user manages elsewhere
			// (e.g. a git repo): never delete through it.
			if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
				continue
			}
			p := filepath.Join(dir, "SKILL.md")
			if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
				continue
			}
			cur, err := os.ReadFile(p)
			if err != nil || !skills.Bundled(cur) {
				continue
			}
			if err := os.Remove(p); err == nil {
				os.Remove(dir) // only if now empty
				if verbose {
					fmt.Printf("%-6s removed old %s (merged into hearth)\n", agent, dir)
				}
			}
		}
	}
	if len(installed) == 0 {
		fmt.Println("skills: no coding agent found on this machine (codex, ducx, claude/ducc, agy, comate); run `hearth onboard install-skill` after installing one")
		return nil, nil
	}
	var names []string
	for a := range installed {
		names = append(names, agentLabel(a))
	}
	sort.Strings(names)
	if !hint {
		return names, nil
	}
	fmt.Printf("skill: hearth installed for %s.\n", strings.Join(names, ", "))
	fmt.Println("  Ask your agent \"用 hearth\": it can sync skills across machines or run commands on any of your machines.")
	fmt.Println("  Restart the agent if it was already open.")
	return names, nil
}

func agentLabel(a string) string {
	switch a {
	case "codex":
		return "Codex"
	case "ducx":
		return "DuCX"
	case "claude":
		return "Claude Code"
	case "agy":
		return "AGY"
	case "comate":
		return "Comate"
	}
	return a
}

func writeFileAtomicCLI(p string, b []byte) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// sshConfigMissing lists the aliases of the user's SSH machines missing
// from ~/.ssh/config (nothing on machines that do not keep it: a Linux box
// that never ran hearth ssh config).
func sshConfigMissing(e *client.Engine) []string {
	h, _ := os.UserHomeDir()
	cur, _ := os.ReadFile(filepath.Join(h, ".ssh", "config"))
	if !client.SSHClientConfigOn(e.Home) && !strings.Contains(string(cur), sshBlockBegin) {
		return nil
	}
	eps, err := e.SSHEndpoints()
	if err != nil {
		return nil
	}
	var out []string
	for i, a := range sshAliases(e, eps) {
		if eps[i].DeviceID != e.Cfg.DeviceID && !strings.Contains(string(cur), "Host "+a+"\n") {
			out = append(out, a)
		}
	}
	return out
}
