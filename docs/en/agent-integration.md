# Agent integration

[中文](../zh/agent-integration.md) · [Back to README](../../README.en.md)

How Hearth integrates with coding agents. Goal: **one centralized skills/agents library and one `hearth mcp` server powering every agent, with each agent's directory layout and MCP config format isolated in a small target layer.**

| Layer | Path | Responsibility |
|---|---|---|
| agent registry | `internal/client/agents.go` | `SupportedAgents`, defaults (`codex, claude, agy`), home overrides, install detection |
| library rendering | `internal/library/library.go` | root resolution (e.g. `AGYRoot()`), skill symlink targets, agent/instruction rendering |
| MCP config sync | `internal/mcpcfg/mcpcfg.go`, `cmd/hearth/mcp.go` | registering `hearth` MCP and syncing shared MCP servers per agent |
| skill install & onboarding | `cmd/hearth/onboard.go`, `cmd/hearth/agents.go` | installing bundled `hearth` skill, checking MCP registration, `hearth agents pull` |

## 1. Minimal changes to add a new agent

1. **`internal/library/library.go`**:
   - Add root directory resolution with environment variable overrides (e.g. `AGY_HOME` > `ANTIGRAVITY_HOME` > `~/.gemini/antigravity`).
   - Define a `library.Target` (skills symlink directory, optional agents directory/format, optional instructions file) and add it to `DefaultTargets()` if enabled by default.
2. **`internal/client/agents.go`**:
   - Add the agent to `SupportedAgents` (and `DefaultEnabledAgents` if appropriate), plus `AgentInstalledHere` / home directory helpers.
3. **`internal/mcpcfg/mcpcfg.go` and `cmd/hearth/mcp.go`**:
   - Support reading/writing the agent's MCP config file while preserving existing third-party servers, and include any project-local skills directory (such as `.agent/skills`) in `hearth mcp` search roots.
4. **`cmd/hearth/onboard.go`**:
   - Wire `mcpRegistered`, display labels, and `install-skill` targeting.
5. **Tests and docs**:
   - Add unit tests for skill rendering, MCP registration (including preservation of existing entries), and project skill search; update the matrix below.

## 2. Security rules (account safety)

- **Never auto-collect or sync subscription OAuth login files** (`~/.codex/auth.json`, `~/.claude/.credentials.json`, or equivalents) across machines. Each machine authenticates its own agent CLI directly; Hearth only syncs skills, agents, non-secret settings, MCP configuration, and explicitly managed credentials.
- **Preserve user-managed entries**: the bundled `hearth` skill carries a marker so hand-authored skills are never overwritten, and MCP installers only manage the `hearth` entry without removing other servers.

## 3. Current capability matrix

| Agent | Default enabled | Root / env override | Skills symlinks | Agents & instructions | Auto `hearth` MCP registration | Project-local skills |
|---|---|---|---|---|---|---|
| Codex | yes | `CODEX_HOME` / `~/.codex` | `~/.codex/skills/<name>` | `agents/*.toml` + `AGENTS.md` | `codex mcp add` | `.codex/skills`, `.agents/skills` |
| Claude Code | yes | `CLAUDE_CONFIG_DIR` / `~/.claude` | `~/.claude/skills/<name>` | `agents/*.md` + `CLAUDE.md` | `claude mcp add --scope user` | `.claude/skills` |
| AGY (Antigravity) | yes | `AGY_HOME` / `ANTIGRAVITY_HOME` / `~/.gemini/antigravity` | `<root>/skills/<name>` | — | `<root>/mcp_config.json` | `.agent/skills` |
| Comate | opt-in | `~/.comate` | `~/.comate/skills/<name>` | — | via `hearth mcp-config` | — |

## 4. Commands

```bash
hearth agents list                        # supported and enabled agents
hearth agents enable|disable <agent>      # codex / claude / agy / comate
hearth agents pull <agent>                # link skills and register hearth MCP for an agent here
hearth lib mcp-install                    # register hearth MCP in all enabled agents
hearth onboard install-skill              # install or refresh the bundled hearth skill
```
