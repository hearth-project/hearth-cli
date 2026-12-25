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

	"github.com/hearth-project/hearth-cli/internal/mcpcfg"
)

// ProbeTools are the local CLIs probed purely for informational display
// (installed status and version). Missing tools never raise warnings or errors.
var ProbeTools = []string{"ducc", "ducx", "agy"}

// ToolInfo is an informational probe of one locally installed CLI tool.
type ToolInfo struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	Path      string `json:"path,omitempty"`
}

// HealthReport is the small, non-secret status a machine publishes with its
// heartbeat, so another logged-in machine (and the Hearth app) can see
// its readiness, SSH reachability, installed CLI versions, and dynamic resource
// snapshot. It holds check results and resource metrics only — never
// credentials, conversations, or file contents.
type HealthReport struct {
	Status    string              `json:"status"` // ready, needs_setup
	Client    string              `json:"client,omitempty"`
	Machine   map[string]any      `json:"machine,omitempty"`
	Workspace string              `json:"workspace,omitempty"`
	Profiles  []string            `json:"profiles,omitempty"`
	Tools     map[string]ToolInfo `json:"tools,omitempty"`
	Issues    []string            `json:"issues,omitempty"`
	SSH       *SSHHealth          `json:"ssh,omitempty"`
	Resources *ResourceSnapshot   `json:"resources,omitempty"`
	CheckedAt int64               `json:"checked_at"`
}

// SSHHealth: whether the user's devices can SSH into this machine, as far
// as the machine itself can tell (the server also tries to reach it).
type SSHHealth struct {
	On      bool   `json:"on"`
	Running bool   `json:"running"`
	Builtin bool   `json:"builtin,omitempty"`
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
	h := &SSHHealth{On: st.On, Running: st.Running, Builtin: st.Builtin, Address: st.Address, Port: st.Port, Keys: st.Keys, Detail: st.Err}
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

var versionRE = regexp.MustCompile(`\d+\.\d+(?:\.\d+)*`)

// ProbeLocalTools detects whether each tool in ProbeTools is installed on this
// machine and reads its version. Missing tools are recorded with Installed=false
// and never treated as errors.
func ProbeLocalTools() map[string]ToolInfo {
	EnsureUserPath()
	out := make(map[string]ToolInfo, len(ProbeTools))
	for _, name := range ProbeTools {
		info := ToolInfo{}
		if bin, err := LookTool(name); err == nil {
			info.Installed = true
			info.Path = bin
			info.Version = extractVersion(commandVersion(bin))
		}
		out[name] = info
	}
	return out
}

// ExtractProbedTools extracts only ProbeTools entries from a raw health["tools"]
// map (ignoring any legacy entries such as codex/claude/node/codex-mixin).
func ExtractProbedTools(raw any) map[string]ToolInfo {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := map[string]ToolInfo{}
	for _, name := range ProbeTools {
		entry, ok := m[name].(map[string]any)
		if !ok {
			continue
		}
		inst, _ := entry["installed"].(bool)
		ver, _ := entry["version"].(string)
		path, _ := entry["path"].(string)
		out[name] = ToolInfo{Installed: inst, Version: ver, Path: path}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// FormatTools formats probed tools compactly (e.g. "ducc:2.1.322.3 ducx:10.172.0.2 agy:1.5.23").
func FormatTools(tools map[string]ToolInfo) string {
	if len(tools) == 0 {
		return ""
	}
	var parts []string
	for _, name := range ProbeTools {
		t, ok := tools[name]
		if !ok {
			continue
		}
		switch {
		case !t.Installed:
			parts = append(parts, name+":-")
		case t.Version != "":
			parts = append(parts, name+":"+t.Version)
		default:
			parts = append(parts, name+":yes")
		}
	}
	return strings.Join(parts, " ")
}

// FormatToolsMap renders a raw health["tools"] JSON map using FormatTools.
func FormatToolsMap(raw any) string { return FormatTools(ExtractProbedTools(raw)) }

func commandVersion(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, _ := exec.CommandContext(ctx, bin, "--version").CombinedOutput()
	for _, l := range strings.Split(string(b), "\n") {
		if versionRE.MatchString(l) {
			return strings.TrimSpace(l)
		}
	}
	return strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
}

func extractVersion(out string) string {
	if m := versionRE.FindString(out); m != "" {
		return m
	}
	return strings.TrimSpace(out)
}

// MachineHealth runs the machine's readiness checks: SSH reachability,
// machine facts, informational CLI probes, and live resource snapshot.
// It never reads secret files.
func (e *Engine) MachineHealth() HealthReport {
	r := HealthReport{Client: Version, Tools: ProbeLocalTools(), CheckedAt: time.Now().Unix()}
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
	if s := r.SSH; s != nil && s.On && !s.Answers {
		r.Issues = append(r.Issues, "ssh: your devices cannot connect: "+orStr(s.Detail, "sshd is not running"))
	}
	r.Status = "ready"
	if len(r.Issues) > 0 {
		r.Status = "needs_setup"
	}
	return r
}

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

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
