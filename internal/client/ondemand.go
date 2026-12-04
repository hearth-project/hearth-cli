package client

import (
	"os"
	"path/filepath"
)

// On-demand machines: a new machine set up with `hearth setup` gets the
// login, its working directory, SSH from the user's devices and background
// sync, nothing else. Credentials (file secrets and the credential files
// of skills) and agent setup are restored when the user or their agent asks
// for them. Most work on such a machine happens over SSH from another device,
// and on accounts several people share every credential written to disk is
// readable by all of them. Machines set up before keep restoring as they did
// (no marker); `hearth setup --full` restores everything as before.

type restoreMode struct {
	Mode string `json:"mode"` // "on-demand"
}

func restoreModePath(home string) string { return filepath.Join(home, "restore-mode.json") }

// OnDemand reports whether this machine restores credentials and agent
// state only when asked.
func OnDemand(home string) bool {
	var m restoreMode
	return loadJSON(restoreModePath(home), &m) == nil && m.Mode == "on-demand"
}

// SetOnDemand records the restore mode of this machine (not synced).
func SetOnDemand(home string, on bool) error {
	if !on {
		err := os.Remove(restoreModePath(home))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	b, err := jsonIndent(restoreMode{Mode: "on-demand"})
	if err != nil {
		return err
	}
	return writeFileAtomic(restoreModePath(home), b, 0o600)
}

// agentCLI names the CLI binary candidates each agent is run with.
// Claude Code also matches `ducc` (Baidu Claude Code distribution, which shares ~/.claude).
var agentCLI = map[string][]string{
	"codex":  {"codex"},
	"ducx":   {"ducx"},
	"claude": {"claude", "ducc"},
	"agy":    {"agy"},
	"comate": {"comate"},
}

// LookAgentCLI finds the installed CLI binary for agent (checking user bin dirs
// and aliases such as ducc for claude).
func LookAgentCLI(agent string) (string, error) {
	EnsureUserPath()
	bins, ok := agentCLI[agent]
	if !ok {
		return "", os.ErrNotExist
	}
	var lastErr error
	for _, cli := range bins {
		if p, err := LookTool(cli); err == nil {
			return p, nil
		} else {
			lastErr = err
		}
	}
	return "", lastErr
}

// AgentInstalledHere reports whether an agent's CLI is on this machine.
func AgentInstalledHere(agent string) bool {
	_, err := LookAgentCLI(agent)
	return err == nil
}
