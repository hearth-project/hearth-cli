package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/hearth-project/hearth-cli/internal/library"
	"github.com/hearth-project/hearth-cli/internal/mcpcfg"
)

// UserConfig is the one editable file, <library>/config.toml. Machine-local
// state (login, auto-update, which agents this machine restored) stays in
// the Hearth home and is deliberately not here.
func UserConfig(home string) (library.Config, error) {
	return library.Library{Root: LibraryDir(home)}.LoadConfig()
}

func SaveUserConfig(home string, c library.Config) error {
	return library.Library{Root: LibraryDir(home)}.SaveConfig(c)
}

// EnsureUserConfig creates config.toml (and folds in the per-feature files
// of older versions) when it is missing. Returns true when created.
func EnsureUserConfig(home string) (bool, error) {
	lib := library.Library{Root: LibraryDir(home)}
	if _, err := os.Stat(lib.ConfigPath()); err == nil {
		return false, MigrateUserConfig(home)
	}
	if err := os.MkdirAll(lib.Root, 0o755); err != nil {
		return false, err
	}
	// Fold any old per-feature files into an empty config first.
	c := library.Config{}
	changed, err := migrateLegacy(home, &c)
	if err != nil {
		return false, err
	}
	if !changed {
		return true, os.WriteFile(lib.ConfigPath(), []byte(library.Template), 0o644)
	}
	if err := lib.SaveConfig(c); err != nil {
		return false, err
	}
	return true, nil
}

// Section-present helpers: the starter template has empty [agents] etc.
// headings, so a non-nil pointer alone does not mean the user set it.
func agentsSet(c *library.Config) bool {
	return c.Agents != nil && (len(c.Agents.Enabled) > 0 || len(c.Agents.Homes) > 0)
}
func skillsSet(c *library.Config) bool {
	return c.Skills != nil && (strings.TrimSpace(c.Skills.Dir) != "" || len(c.Skills.Resident) > 0)
}
func mcpSet(c *library.Config) bool {
	return c.MCP != nil && len(c.MCP.Servers) > 0
}
func usageSet(c *library.Config) bool {
	return c.Usage != nil && len(c.Usage.ShareWith) > 0
}

// MigrateUserConfig folds the settings files older versions used
// (agents.json, backup.conf, tools.json, ...) into config.toml once and
// removes them, so there is a single file to edit. Missing sections keep
// their legacy file untouched (an old client may still write it).
func MigrateUserConfig(home string) error {
	lib := library.Library{Root: LibraryDir(home)}
	c, err := lib.LoadConfig()
	if err != nil {
		return err
	}
	changed, err := migrateLegacy(home, &c)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	return lib.SaveConfig(c)
}

func migrateLegacy(home string, c *library.Config) (bool, error) {
	changed := false
	libDir := LibraryDir(home)
	del := func(name string) {
		if err := os.Remove(filepath.Join(libDir, name)); err == nil {
			changed = true
		}
	}

	if !agentsSet(c) {
		var f agentsFile
		if loadJSON(filepath.Join(libDir, "agents.json"), &f) == nil && (len(f.Enabled) > 0 || len(f.Homes) > 0) {
			c.Agents = &library.AgentsConfig{Enabled: f.Enabled, Homes: f.Homes}
			changed = true
		}
		del("agents.json")
	}

	if !skillsSet(c) {
		if b, err := os.ReadFile(filepath.Join(libDir, "resident.txt")); err == nil {
			var names []string
			for _, l := range strings.Split(string(b), "\n") {
				if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
					names = append(names, l)
				}
			}
			if len(names) > 0 {
				if c.Skills == nil {
					c.Skills = &library.SkillsConfig{}
				}
				c.Skills.Resident = names
				changed = true
			}
			del("resident.txt")
		}
	}

	del("backup.conf")
	del("learn-ignore.json")
	del("tools.json")
	del("workspaces.json")

	if !usageSet(c) {
		if b, err := os.ReadFile(filepath.Join(libDir, "usage-sharing.json")); err == nil {
			var u struct {
				ShareWith []string `json:"share_usage_with"`
			}
			if json.Unmarshal(b, &u) == nil && len(u.ShareWith) > 0 {
				c.Usage = &library.UsageConfig{ShareWith: u.ShareWith}
				changed = true
			}
			del("usage-sharing.json")
		}
	}

	if !mcpSet(c) {
		if b, err := os.ReadFile(MCPConfigPath(home)); err == nil {
			var m mcpcfg.Config
			if toml.Unmarshal(b, &m) == nil && len(m.Servers) > 0 {
				c.MCP = &library.MCPConfig{Servers: map[string]library.MCPServer{}}
				for n, s := range m.Servers {
					c.MCP.Servers[n] = library.MCPServer{Command: s.Command, Args: s.Args, Env: s.Env, Agents: s.Agents}
				}
				changed = true
			}
			del("mcp.toml")
		}
	}
	return changed, nil
}

// AddResident keeps newly added skills in the agents' own skill lists: a
// skill the user just imported should show up there now, not only through
// skill search. With no resident list every skill is resident already.
// Returns the names added.
func AddResident(home string, names ...string) ([]string, error) {
	c, err := UserConfig(home)
	if err != nil || c.Skills == nil || len(c.Skills.Resident) == 0 || len(names) == 0 {
		return nil, err
	}
	have := map[string]bool{}
	for _, n := range c.Skills.Resident {
		have[n] = true
	}
	var added []string
	for _, n := range names {
		if n != "" && !have[n] {
			c.Skills.Resident, have[n] = append(c.Skills.Resident, n), true
			added = append(added, n)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	return added, SaveUserConfig(home, c)
}
