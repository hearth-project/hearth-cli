package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"strings"

	"github.com/hearth-project/hearth-cli/internal/client"
	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/internal/mcpserver"
	"github.com/hearth-project/hearth-cli/internal/search"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "0.1.0-dev"

// skillSources: project skills (cwd) first, then extra dirs, then the
// personal library, so the most local definition wins.
func skillSources(extra []string) []mcpserver.Source {
	var out []mcpserver.Source
	if wd, err := os.Getwd(); err == nil {
		for _, d := range []string{".agents/skills", ".agent/skills", ".codex/skills", ".claude/skills"} {
			out = append(out, mcpserver.Source{Name: "project", Dir: filepath.Join(wd, d)})
		}
	}
	for _, d := range extra {
		out = append(out, mcpserver.Source{Name: "extra", Dir: d})
	}
	return append(out, mcpserver.Source{Name: "library", Dir: library.Library{Root: client.LibraryDir(client.Home())}.SkillsDir()})
}

func usageLog() string { return filepath.Join(client.Home(), "usage.jsonl") }

func mcpCmd() *cobra.Command {
	var extra []string
	c := &cobra.Command{
		Use:   "mcp",
		Short: "Serve centralized skill search and multi-machine remote control over MCP on stdio",
		RunE: func(cmd *cobra.Command, _ []string) error {
			home := client.Home()
			if !client.ExplicitHomeEnv() {
				if wd, err := os.Getwd(); err == nil && client.FoundHome(home) {
					// Registered in an agent config dir that several people may
					// share: answer for the workspace this session runs in.
					home = client.HomeFor(wd)
					os.Setenv("HEARTH_HOME", home)
				}
			}
			os.MkdirAll(home, 0o700)
			svc := &mcpserver.Service{Sources: skillSources(extra), UsageLog: usageLog(),
				PrepareCredentials: func(names []string) (string, error) {
					e, err := client.NewEngine(home)
					if err != nil {
						return "", err
					}
					if len(names) != 1 {
						return "", fmt.Errorf("provide one skill name")
					}
					us, _, err := e.PrepareSkill(names[0], 12*time.Hour)
					var b strings.Builder
					for _, u := range us {
						switch u.Action {
						case "env":
							fmt.Fprintf(&b, "%s: %s is an environment variable; run the command as: hearth secret exec --for %s -- <command>\n", u.For, u.Name, u.For)
						default:
							fmt.Fprintf(&b, "%s: %s %s\n", u.For, u.Path, u.Action)
						}
					}
					if b.Len() == 0 && err == nil {
						b.WriteString("nothing stored for that\n")
					}
					return b.String(), err
				}}
			if e, err := engine(); err == nil {
				// Logged in: also search linked and trusted shared skills,
				// and enable multi-machine remote control.
				svc.Remote, svc.Fetch = e.SearchableSkills, e.FetchSkill
				svc.RemoteSearch = func(q string, limit int) []search.Result { return e.SearchTeams(q, limit, 1500*time.Millisecond) }
				svc.TeamList = func() []search.Skill { return e.TeamSkills(2 * time.Second) }
				svc.ListMachines = func(ctx context.Context, onlineOnly bool, tag string) (string, error) {
					return listMachinesSummary(ctx, e, onlineOnly, tag)
				}
				svc.RunOnMachine = func(ctx context.Context, req mcpserver.RemoteExecRequest) (mcpserver.RemoteExecResult, error) {
					return runOnMachine(ctx, e, req)
				}
				svc.RunOnMachines = func(ctx context.Context, req mcpserver.BatchExecRequest) (mcpserver.BatchExecResult, error) {
					return runOnMachines(ctx, e, req)
				}
				svc.RemoteJob = func(ctx context.Context, req mcpserver.RemoteJobRequest) (string, error) {
					return manageRemoteJob(ctx, e, req)
				}
				svc.ReadRemoteFile = func(ctx context.Context, req mcpserver.ReadRemoteFileRequest) (string, error) {
					return readRemoteFile(ctx, e, req)
				}
				svc.ListRemoteDir = func(ctx context.Context, req mcpserver.ListRemoteDirRequest) (string, error) {
					return listRemoteDir(ctx, e, req)
				}
				svc.CopyBetweenMachines = func(ctx context.Context, req mcpserver.CopyRequest) (string, error) {
					return copyBetweenMachines(ctx, e, req)
				}
			}
			return svc.New(version).Run(cmd.Context(), &mcp.StdioTransport{})
		},
	}
	c.Flags().StringSliceVar(&extra, "skills-dir", nil, "additional skill directories to index (repeatable)")
	return c
}

func libSearchCmd() *cobra.Command {
	var limit int
	var extra []string
	c := &cobra.Command{
		Use:   "search <query>",
		Short: "Search skills the way the MCP tool does",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			svc := &mcpserver.Service{Sources: skillSources(extra)}
			ix, err := svc.Index()
			if err != nil {
				return err
			}
			q := args[0]
			for _, a := range args[1:] {
				q += " " + a
			}
			n := 0
			for _, r := range ix.Search(q, limit) {
				n++
				fmt.Printf("%d. %-28s %6.2f  %-8s %s\n", n, r.Name, r.Score, r.Source, trunc(r.Description, 70))
			}
			fmt.Printf("(%d skills indexed here)\n", ix.Len())
			// Teams the user is in or can read: searched on the server.
			if e, err := engine(); err == nil {
				for _, r := range e.SearchTeams(q, limit, 3*time.Second) {
					n++
					fmt.Printf("%d. %-28s %6.2f  %s  %s\n", n, r.Name, r.Score, r.Source, trunc(r.Description, 70))
				}
			}
			return nil
		},
	}
	c.Flags().IntVar(&limit, "limit", 5, "results")
	c.Flags().StringSliceVar(&extra, "skills-dir", nil, "additional skill directories to index")
	return c
}

func libStatsCmd() *cobra.Command {
	var server bool
	var days int
	c := &cobra.Command{
		Use:   "stats",
		Short: "Most used skills, last 30 days (MCP get_skill)",
		RunE: func(*cobra.Command, []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			if server {
				ranks, err := e.ServerUsage(days, 20)
				if err != nil {
					return err
				}
				if len(ranks) == 0 {
					fmt.Println("no usage on the server yet")
					return nil
				}
				for _, r := range ranks {
					fmt.Printf("%5d  %s\n", r.Count, r.Name)
				}
				if ag, err := e.API.UserUsageOf("agent", days, 20); err == nil && len(ag) > 0 {
					fmt.Println("agents:")
					for _, r := range ag {
						fmt.Printf("%5d  %s\n", r.Count, r.Name)
					}
				}
				return nil
			}
			u, err := e.LocalUsage(time.Now().AddDate(0, 0, -days))
			if err != nil {
				return err
			}
			counts := map[string]int64{}
			for _, m := range u {
				for k, n := range m {
					counts[k] += n
				}
			}
			if len(counts) == 0 {
				fmt.Println("no usage recorded yet")
				return nil
			}
			names := make([]string, 0, len(counts))
			for n := range counts {
				names = append(names, n)
			}
			sort.Slice(names, func(i, j int) bool { return counts[names[i]] > counts[names[j]] })
			for _, n := range names {
				fmt.Printf("%5d  %s\n", counts[n], n)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&server, "server", false, "rank across all machines of this account (usage is uploaded first)")
	c.Flags().IntVar(&days, "days", 30, "window in days")
	return c
}

// libResidentCmd sets [skills] resident from the account-wide usage ranking.
func libResidentCmd() *cobra.Command {
	top := 5
	days := 30
	c := &cobra.Command{
		Use:   "resident",
		Short: "Make the most used skills resident (server ranking across your machines)",
		RunE: func(*cobra.Command, []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			ranks, err := e.ServerUsage(days, top+20)
			if err != nil {
				return err
			}
			lib := library.Library{Root: client.LibraryDir(e.Home)}
			have := map[string]bool{}
			if c, err := lib.Load(); err == nil {
				for _, s := range c.Skills {
					have[s.Name] = true
				}
			}
			var pick []string
			for _, r := range ranks {
				if have[r.Name] && len(pick) < top {
					pick = append(pick, r.Name)
				}
			}
			if len(pick) == 0 {
				return fmt.Errorf("no skill usage on the server yet; use the skills (or run with hearth mcp registered), then retry")
			}
			cfg, err := client.UserConfig(e.Home)
			if err != nil {
				return err
			}
			if cfg.Skills == nil {
				cfg.Skills = &library.SkillsConfig{}
			}
			cfg.Skills.Resident = pick
			if err := client.SaveUserConfig(e.Home, cfg); err != nil {
				return err
			}
			fmt.Printf("resident (%d): %s\n", len(pick), strings.Join(pick, ", "))
			acts, err := e.Render(false)
			printActions(acts)
			return err
		},
	}
	c.Flags().IntVar(&top, "top", 5, "how many skills to keep resident")
	c.Flags().IntVar(&days, "days", 30, "usage window in days")
	return c
}

// libMCPInstallCmd registers `hearth mcp` with each agent through the
// agent's own CLI rather than editing its config files.
func libMCPInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp-install",
		Short: "Register the Hearth MCP server (skills + multi-machine control) with Codex, Claude Code and AGY",
		RunE: func(cmd *cobra.Command, _ []string) error {
			done, err := installSkillMCP(false)
			if err != nil {
				return err
			}
			if len(done) == 0 {
				fmt.Println("no Codex, DuCX, Claude Code (ducc), or AGY installation found; nothing to register")
			}
			return nil
		},
	}
}

// installSkillMCP registers `hearth mcp` with Codex, Claude Code, and AGY.
// Idempotent: an existing "hearth" server is refreshed so the command points
// at the current binary and HEARTH_HOME.
func installSkillMCP(quiet bool) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// No HEARTH_HOME for ~/.hearth and workspaces: `hearth mcp` finds the
	// home of the session's directory, so an agent config dir shared by
	// several people serves each of them their own skills and machines.
	codexAdd := []string{"mcp", "add", "hearth", "--", exe, "mcp"}
	if home := client.Home(); !client.FoundHome(home) {
		codexAdd = []string{"mcp", "add", "--env", "HEARTH_HOME=" + home, "hearth", "--", exe, "mcp"}
	}
	type ag struct {
		name    string
		add     []string
		refresh []string
	}
	agents := []ag{
		{"codex", codexAdd, []string{"mcp", "remove", "hearth"}},
		{"ducx", codexAdd, []string{"mcp", "remove", "hearth"}},
		// add-json: claude's -e takes several values and swallowed the
		// server name after it ("Invalid environment variable format: hearth").
		{"claude", []string{"mcp", "add-json", "--scope", "user", "hearth", claudeMCPJSON(exe)}, []string{"mcp", "remove", "hearth", "--scope", "user"}},
	}
	var done []string
	for _, a := range agents {
		bin, err := client.LookAgentCLI(a.name)
		if err != nil {
			if !quiet {
				fmt.Printf("%-6s not installed, skipped\n", a.name)
			}
			continue
		}
		listed, _ := exec.CommandContext(context.Background(), bin, "mcp", "list").CombinedOutput()
		registered := strings.Contains(string(listed), "hearth")
		if registered {
			// Re-add so the command points at this binary and HEARTH_HOME.
			exec.CommandContext(context.Background(), bin, a.refresh...).Run()
		}
		out, err := exec.CommandContext(context.Background(), bin, a.add...).CombinedOutput()
		if err != nil {
			if !quiet {
				fmt.Printf("%-6s failed: %v\n%s  by hand: %s %s\n", a.name, err, out, a.name, shellJoin(a.add))
			}
			continue
		}
		done = append(done, a.name)
		if !quiet {
			fmt.Printf("%-6s registered MCP server \"hearth\"\n", a.name)
		}
	}
	if ok, err := installAGYMCP(exe, quiet); err != nil {
		if !quiet {
			fmt.Printf("%-6s failed: %v\n", "agy", err)
		}
	} else if ok {
		done = append(done, "agy")
	}
	return done, nil
}

// installAGYMCP registers "hearth" in AGY's mcp_config.json when AGY's config
// directory exists on this machine (or AGY_HOME / ANTIGRAVITY_HOME is set).
func installAGYMCP(exe string, quiet bool) (bool, error) {
	agyRoot := library.AGYRoot()
	if agyRoot == "" {
		return false, nil
	}
	if _, err := os.Stat(agyRoot); err != nil {
		if os.Getenv("AGY_HOME") == "" && os.Getenv("ANTIGRAVITY_HOME") == "" {
			if !quiet {
				fmt.Printf("%-6s not installed (%s absent), skipped\n", "agy", agyRoot)
			}
			return false, nil
		}
		if err := os.MkdirAll(agyRoot, 0o755); err != nil {
			return false, err
		}
	}
	path := filepath.Join(agyRoot, "mcp_config.json")
	doc := map[string]any{}
	if b, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		if err := json.Unmarshal(b, &doc); err != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
	}
	servers, _ := doc["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	entry := map[string]any{
		"command": exe,
		"args":    []string{"mcp"},
	}
	if home := client.Home(); !client.FoundHome(home) {
		entry["env"] = map[string]string{"HEARTH_HOME": home}
	}
	servers["hearth"] = entry
	doc["mcpServers"] = servers
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return false, err
	}
	if !quiet {
		fmt.Printf("%-6s registered MCP server \"hearth\" (%s)\n", "agy", path)
	}
	return true, nil
}

// libUsageCmd manages the account's skill usage counts on the server.
func libUsageCmd() *cobra.Command {
	c := &cobra.Command{Use: "usage", Short: "Skill usage counts on the server (ranking: hearth lib stats --server)"}
	var yes, dry bool
	prune := &cobra.Command{
		Use:   "prune [skill ...]",
		Short: "Delete the usage counts of deleted, renamed or test skills (default: every skill that no longer exists here)",
		Long: "Without names, lists the skills with usage counts on the server that are not in the library, not linked and\n" +
			"not installed in any agent on this machine, and deletes their counts after a yes. With names, deletes those.\n" +
			"Machines no longer upload counts of skills they do not have, so pruned names do not come back.",
		RunE: func(_ *cobra.Command, args []string) error {
			e, err := engine()
			if err != nil {
				return err
			}
			var names []string
			if len(args) > 0 {
				names = args
			} else {
				stale, err := e.StaleUsage()
				if err != nil {
					return err
				}
				if len(stale) == 0 {
					fmt.Println("nothing to prune: every skill with usage counts still exists")
					return nil
				}
				t := &table{}
				t.add("COUNT", "SKILL")
				for _, r := range stale {
					t.add(strconv.FormatInt(r.Count, 10), r.Name)
					names = append(names, r.Name)
				}
				fmt.Printf("%d skill(s) with usage counts that no longer exist here (last 365 days):\n", len(stale))
				t.print()
			}
			if dry {
				return nil
			}
			if !yes {
				if !isTTY() {
					return fmt.Errorf("re-run with --yes to delete the counts of %d skill(s)", len(names))
				}
				a, ok := askLine(fmt.Sprintf("Delete the usage counts of these %d skill(s)? [y/N] ", len(names)))
				if !ok || !strings.EqualFold(a, "y") && !strings.EqualFold(a, "yes") {
					fmt.Println("nothing deleted")
					return nil
				}
			}
			n, err := e.API.PruneUserUsage(names)
			if err != nil {
				return err
			}
			fmt.Printf("deleted %d daily count(s) of %d skill(s)\n", n, len(names))
			return nil
		},
	}
	prune.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	prune.Flags().BoolVar(&dry, "dry-run", false, "only list what would be deleted")
	c.AddCommand(prune)
	return c
}

func claudeMCPJSON(exe string) string {
	m := map[string]any{"type": "stdio", "command": exe, "args": []string{"mcp"}}
	if home := client.Home(); !client.FoundHome(home) {
		m["env"] = map[string]string{"HEARTH_HOME": home}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// shellJoin quotes args for a command the user can paste.
func shellJoin(args []string) string {
	var out []string
	for _, a := range args {
		if a != "" && !strings.ContainsAny(a, " '\"{}$\\*?;&|<>()") {
			out = append(out, a)
			continue
		}
		out = append(out, "'"+strings.ReplaceAll(a, "'", `'"'"'`)+"'")
	}
	return strings.Join(out, " ")
}
