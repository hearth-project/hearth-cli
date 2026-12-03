package client

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/internal/mcpcfg"
)

// HealthReport is the small, non-secret status a machine publishes with its
// heartbeat, so another logged-in machine (and the Hearth app) can see
// its readiness, SSH reachability, and dynamic resource snapshot. It holds
// versions, check results, and resource metrics only — never credentials,
// conversations, or file contents.
type HealthReport struct {
	Status    string                 `json:"status"` // ready, needs_setup
	Client    string                 `json:"client,omitempty"`
	Machine   map[string]any         `json:"machine,omitempty"`
	Workspace string                 `json:"workspace,omitempty"`
	Profiles  []string               `json:"profiles,omitempty"`
	Agents    map[string]AgentHealth `json:"agents,omitempty"`
	Tools     map[string]ToolHealth  `json:"tools,omitempty"`
	Issues    []string               `json:"issues,omitempty"`
	SSH       *SSHHealth             `json:"ssh,omitempty"`
	Resources *ResourceSnapshot      `json:"resources,omitempty"`
	CheckedAt int64                  `json:"checked_at"`
}

// SSHHealth: whether the user's devices can SSH into this machine, as far
// as the machine itself can tell (the server also tries to reach it).
type SSHHealth struct {
	On      bool   `json:"on"`
	Running bool   `json:"running"`
	Address string `json:"address,omitempty"`
	// Addresses: all it listens on, Address first (when more than one).
	Addresses []string `json:"addresses,omitempty"`
	Port      int      `json:"port,omitempty"`
	Answers   bool     `json:"answers"`          // an SSH server answers on the published address
	KeyOK     bool     `json:"key_ok"`           // with the host key the user's devices trust
	Keys      int      `json:"keys,omitempty"`   // device keys it accepts
	Detail    string   `json:"detail,omitempty"` // why not
}

// sshHealth checks this machine's sshd the way the user's devices reach it.
func sshHealth(home string) *SSHHealth {
	st := SSHServerStatus(home)
	h := &SSHHealth{On: st.On, Running: st.Running, Address: st.Address, Port: st.Port, Keys: st.Keys, Detail: st.Err}
	if a := loadSSHState(home).addrs(); len(a) > 1 {
		h.Addresses = a
	}
	if !st.On || st.Address == "" || st.Port == 0 {
		return h
	}
	got, err := probeHostKey(st.Address, st.Port)
	if err != nil {
		if h.Detail == "" {
			h.Detail = truncHealth(err.Error(), 160)
		}
		return h
	}
	h.Answers = true
	want := loadSSHState(home).HostKey
	h.KeyOK = want == "" || sameHostKey(got, want)
	if !h.KeyOK {
		h.Detail = "the sshd answering there has another host key than the one published (another sshd took the port?)"
	}
	return h
}

func sameHostKey(a, b string) bool {
	fa, fb := strings.Fields(a), strings.Fields(b)
	return len(fa) >= 2 && len(fb) >= 2 && fa[0] == fb[0] && fa[1] == fb[1]
}

type AgentHealth struct {
	Enabled bool `json:"enabled"`
	// Used: the user relies on this agent (HabitAgents: the agent of their
	// latest conversation, or HabitMin conversations within RecentWindow);
	// only those are expected to be installed, so a tool tried once is not
	// asked for on every machine.
	Used      bool   `json:"used"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	MCP       bool   `json:"mcp,omitempty"`
	Ready     bool   `json:"ready"`
}

// ToolHealth is one tool checked on this machine.
type ToolHealth struct {
	Expected  bool   `json:"expected"` // this machine's setup needs it
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"` // x.y.z
	Path      string `json:"path,omitempty"`    // where it was found
	OK        *bool  `json:"ok,omitempty"`      // its own check; nil = none
	Detail    string `json:"detail,omitempty"`  // why the check failed
}

var semverRE = regexp.MustCompile(`\d+\.\d+\.\d+`)

// healthTools are the tools checked on each machine: binary,
// and whether an agent being enabled makes it expected.
var healthTools = []struct{ name, bin, agent string }{
	{"node", "node", ""},
	{"codex", "codex", "codex"},
	{"claude", "claude", "claude"},
}

// MachineHealth runs the machine's readiness checks: installed tools and
// versions, agent Hearth MCP integration, and SSH reachability. It never reads
// secret files.
func (e *Engine) MachineHealth() HealthReport {
	EnsureUserPath() // tools installed after the daemon started
	r := HealthReport{Client: Version, Agents: map[string]AgentHealth{}, Tools: map[string]ToolHealth{}, CheckedAt: time.Now().Unix()}
	r.SSH = sshHealth(e.Home)
	r.Resources = SampleResources(e.Home)
	if m, err := Machine(e.Home); err == nil {
		b, _ := json.Marshal(m.Facts)
		_ = json.Unmarshal(b, &r.Machine)
		r.Profiles, r.Workspace = m.Names(), WorkspaceOf(e.Home)
		if r.Workspace == "" {
			r.Workspace = m.Workspace() // a profile's
		}
	}
	enabled := EnabledAgents(e.Home)
	used := enabled
	for _, name := range SupportedAgents {
		a := AgentHealth{Enabled: contains(enabled, name), Used: contains(used, name)}
		if name == "agy" {
			agyRoot := library.AGYRoot()
			if _, err := os.Stat(agyRoot); err == nil {
				a.Installed = true
			}
			if b, err := os.ReadFile(filepath.Join(agyRoot, "mcp_config.json")); err == nil && strings.Contains(string(b), `"hearth"`) {
				a.Installed = true
				a.MCP = true
				a.Ready = true
			}
		} else if bin, err := lookTool(name); err == nil {
			a.Installed = true
			a.Version = commandVersion(bin)
			a.MCP = name == "comate" || commandOK(bin, "mcp", "get", "hearth")
			a.Ready = a.MCP
		}
		r.Agents[name] = a
	}
	for _, t := range healthTools {
		th := ToolHealth{}
		if t.agent != "" {
			th.Expected = r.Agents[t.agent].Enabled && r.Agents[t.agent].Used
		}
		if bin, err := lookTool(t.bin); err == nil {
			th.Installed, th.Path = true, bin
			th.Version = semverRE.FindString(commandVersion(bin))
		}
		if t.name == "node" {
			th.Expected = r.Tools["codex"].Expected && !r.Tools["codex"].Installed
		}
		r.Tools[t.name] = th
	}
	for _, name := range SupportedAgents {
		a := r.Agents[name]
		if !a.Used {
			continue // not one of the user's agents (enabled, but not used lately)
		}
		if a.Enabled && !a.Installed {
			r.Issues = append(r.Issues, name+" is not installed")
		} else if a.Enabled && !a.Ready {
			r.Issues = append(r.Issues, name+" is installed but its hearth integration is not ready")
		}
	}
	if s := r.SSH; s != nil && s.On && !s.Answers {
		r.Issues = append(r.Issues, "ssh: your devices cannot connect: "+orStr(s.Detail, "sshd is not running"))
	}
	r.Status = "ready"
	if len(r.Issues) > 0 {
		r.Status = "needs_setup"
	}
	return r
}

// FreshChecks makes the next MachineHealth run slow checks again
// (hearth machine check) instead of reusing cached results.
var FreshChecks bool

// appTools: where desktop apps bundle a tool's command line (macOS),
// relative to an app; the apps named first are searched first, then any
// app whose name contains a hint (a few levels deep, nested apps too).
var appTools = map[string]struct {
	paths []string // "<App>.app/..." under /Applications or ~/Applications
	hints []string // app name parts
}{
	"codex": {paths: []string{
		"ChatGPT.app/Contents/Resources/codex-cli/bin/codex", // Codex ships with the ChatGPT app
		"ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex",
		"Codex.app/Contents/Resources/codex", "Codex.app/Contents/Resources/bin/codex", "Codex.app/Contents/MacOS/codex",
	}, hints: []string{"ChatGPT", "Codex"}},
	"claude": {paths: []string{"Claude.app/Contents/Resources/claude-code/bin/claude"}, hints: []string{"Claude"}},
}

// LookTool finds a tool the way the user reaches it: on PATH, else inside
// a desktop app (Codex in ChatGPT.app, Claude in Claude.app). The check and
// every command Hearth runs an agent CLI with use it, so they agree with each
// other.
func LookTool(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err == nil {
		return p, nil
	}
	if c := appBinary(name); c != "" {
		return c, nil
	}
	return "", err
}

func lookTool(name string) (string, error) { return LookTool(name) }

func init() { mcpcfg.Look = LookTool }

func appDirs() []string {
	h, _ := os.UserHomeDir()
	return []string{"/Applications", filepath.Join(h, "Applications")}
}

// appBinary looks in the known places first, then walks apps named like
// the tool's hints.
func appBinary(name string) string {
	t, ok := appTools[name]
	if !ok {
		return ""
	}
	for _, dir := range appDirs() {
		for _, rel := range t.paths {
			if p := filepath.Join(dir, rel); isExecFile(p) {
				return p
			}
		}
	}
	for _, hint := range t.hints {
		if c := appBundleBinary(hint, name); c != "" {
			return c
		}
	}
	return ""
}

func isExecFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0
}

// appBundleBinary looks for an executable called name in *<app>*.app
// bundles under /Applications and ~/Applications (a few levels deep).
func appBundleBinary(app, name string) string {
	for _, dir := range appDirs() {
		apps, _ := filepath.Glob(filepath.Join(dir, "*"+app+"*.app"))
		for _, a := range apps {
			root := filepath.Join(a, "Contents")
			found := ""
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil || found != "" {
					return filepath.SkipDir
				}
				if d.IsDir() {
					if strings.Count(strings.TrimPrefix(p, root), string(filepath.Separator)) > 6 || strings.HasSuffix(p, ".framework") || strings.HasSuffix(p, ".lproj") {
						return filepath.SkipDir
					}
					return nil
				}
				if d.Name() == name && isExecFile(p) {
					found = p
					return filepath.SkipAll
				}
				return nil
			})
			if found != "" {
				return found
			}
		}
	}
	return ""
}

func truncHealth(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func commandVersion(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, _ := exec.CommandContext(ctx, bin, "--version").CombinedOutput()
	for _, l := range strings.Split(string(b), "\n") {
		if semverRE.MatchString(l) {
			return strings.TrimSpace(l) // skip warnings printed before the version
		}
	}
	return strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
}

func commandOK(bin string, args ...string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, bin, args...).Run() == nil
}

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
